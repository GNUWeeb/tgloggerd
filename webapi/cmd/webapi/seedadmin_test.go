// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/auth"
	"tgloggerd/webapi/internal/testdb"
)

func TestReadSeedPassword(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, in string
		tty      bool
		want     string
		refused  string
	}{
		{"file, no newline", "s3cret pw", false, "s3cret pw", ""},
		{"file, one line", "s3cret pw\nsecond line\n", false, "s3cret pw", ""},
		{"file, CRLF", "s3cret pw\r\n", false, "s3cret pw", ""},
		{"spaces kept", "  s3cret  \n", false, "  s3cret  ", ""},
		{"file, empty", "", false, "", "no password on standard input"},
		{"file, short", "1234567\n", false, "", "at least 8 bytes"},
		{"terminal", "s3cret pw\ns3cret pw\n", true, "s3cret pw", ""},
		{"terminal, mismatch", "s3cret pw\ns3cret pW\n", true, "", "do not match"},
		{"terminal, short", "1234567\n1234567\n", true, "", "at least 8 bytes"},
		{"terminal, no confirmation", "s3cret pw\n", true, "", "no password on standard input"},
	} {
		var prompt strings.Builder
		got, err := readSeedPassword(strings.NewReader(c.in), c.tty, &prompt)
		var refused errRefused
		switch {
		case c.refused != "":
			if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("%s: err %v, want refused %q", c.name, err, c.refused)
			}
		case err != nil:
			t.Errorf("%s: %v", c.name, err)
		case got != c.want:
			t.Errorf("%s: read %q, want %q", c.name, got, c.want)
		}
		if strings.Contains(prompt.String(), "s3cret") {
			t.Errorf("%s: the password was echoed: %q", c.name, prompt.String())
		}
		if c.tty != strings.Contains(prompt.String(), "password: ") {
			t.Errorf("%s: prompt %q", c.name, prompt.String())
		}
	}
}

// seeded is an account's state after seed-admin, and the newest audit
// row about it.
type seeded struct {
	username, role, hash     string
	active, mustChange       bool
	hidePrivate, joinChat    bool
	epoch                    uint32
	grants                   int // federation, hidden group and ability rows
	auditBy, auditIP         *string
	auditAction, auditDetail string
}

func readSeeded(t *testing.T, app *testdb.DB, id uint64) seeded {
	t.Helper()
	var s seeded
	if err := app.QueryRow("SELECT username, role, password_hash, is_active, "+
		"must_change_password, hide_private, join_chat, session_epoch, "+
		"(SELECT COUNT(*) FROM web_federation_admins WHERE web_user_id = u.id) + "+
		"(SELECT COUNT(*) FROM web_federation_members WHERE web_user_id = u.id) + "+
		"(SELECT COUNT(*) FROM web_admin_hidden_groups WHERE web_user_id = u.id) + "+
		"(SELECT COUNT(*) FROM web_member_abilities WHERE web_user_id = u.id) "+
		"FROM web_users u WHERE id = ?", id).Scan(&s.username, &s.role, &s.hash, &s.active,
		&s.mustChange, &s.hidePrivate, &s.joinChat, &s.epoch, &s.grants); err != nil {
		t.Fatal(err)
	}
	if err := app.QueryRow("SELECT CAST(web_user_id AS CHAR), ip, action, detail FROM web_audit "+
		"WHERE target_user_id = ? ORDER BY id DESC LIMIT 1", id).Scan(&s.auditBy, &s.auditIP,
		&s.auditAction, &s.auditDetail); err != nil {
		t.Fatal(err)
	}
	return s
}

// checkSeeded checks what every seed-admin leaves: an active
// superadmin with the password, nothing only admins and members have,
// and an audit row by no account from no address.
func checkSeeded(t *testing.T, s seeded, password string) {
	t.Helper()
	if s.role != "superadmin" || !s.active || s.mustChange || s.hidePrivate || s.joinChat || s.grants != 0 {
		t.Errorf("account left as %+v", s)
	}
	if !strings.HasPrefix(s.hash, "$argon2id$v=19$m=65536,t=2,p=1$") || !auth.VerifyPassword(s.hash, password) {
		t.Errorf("password hash %q does not verify", s.hash)
	}
	if s.auditBy != nil || s.auditIP != nil {
		t.Errorf("audited by %v from %v, want neither", s.auditBy, s.auditIP)
	}
}

func TestSeedAdmin(t *testing.T) {
	t.Parallel()
	app := testdb.New(t, testdb.Web, "accounts")
	ctx := context.Background()
	const pw = "n3w s3cret"

	// gw_admin (3) gets every admin-only setting, researcher (5) an
	// ability beside its filing. Abilities are listed in the ENUM's
	// order, as the Drogon command listed them.
	if _, err := app.Exec("UPDATE web_users SET hide_private = 1, join_chat = 1 WHERE id = 3"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Exec("INSERT INTO web_admin_hidden_groups (web_user_id, group_id) " +
		"VALUES (3, -1001000000003), (3, -1001000000001)"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Exec("INSERT INTO web_member_abilities (web_user_id, ability) " +
		"VALUES (5, 'forward'), (5, 'fetch_files')"); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name      string // as typed
		id        uint64
		out       string
		action    string
		detail    string
		epoch     uint32
		mustExist bool
	}{
		{"root2", 8, `Created superadmin account "root2" (id 8).` + "\n",
			"account_create", "root2 role=superadmin seed-admin", 0, false},
		{"Researcher", 5, `Reset account "researcher" (id 5, was member) to an active superadmin; ` +
			"its sessions are ended.\n", "account_update",
			"role member->superadmin; federations 0->none; abilities forward,fetch_files->none; " +
				"password; seed-admin", 1, true},
		{"intern2025", 7, `Reset account "intern2025" (id 7, was member, disabled) to an active ` +
			"superadmin; its sessions are ended.\n", "account_update",
			"role member->superadmin; enabled; federations 0->none; password; seed-admin", 2, true},
		{"gw_admin", 3, `Reset account "gw_admin" (id 3, was admin) to an active superadmin; ` +
			"its sessions are ended.\n", "account_update",
			"role admin->superadmin; admin_of 0->none; hide_groups -1001000000003,-1001000000001->none; " +
				"hide_private off; join_chat off; password; seed-admin", 1, true},
		{"admin", 1, `Reset account "admin" (id 1, was superadmin) to an active superadmin; ` +
			"its sessions are ended.\n", "account_update", "password; seed-admin", 1, true},
	} {
		var out strings.Builder
		if err := seedAdmin(ctx, app.DB, c.name, pw, &out); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if out.String() != c.out {
			t.Errorf("%s: output %q, want %q", c.name, out.String(), c.out)
		}
		if strings.Contains(out.String(), pw) {
			t.Errorf("%s: the password was printed", c.name)
		}
		s := readSeeded(t, app, c.id)
		checkSeeded(t, s, pw)
		if s.username != strings.ToLower(c.name) || s.epoch != c.epoch ||
			s.auditAction != c.action || s.auditDetail != c.detail {
			t.Errorf("%s: %q epoch %d, audit %s %q; want epoch %d, audit %s %q", c.name,
				s.username, s.epoch, s.auditAction, s.auditDetail, c.epoch, c.action, c.detail)
		}
	}

	// MCP tokens and other accounts are left alone; the accounts
	// fixture's seven plus root2.
	var n int
	if err := app.QueryRow("SELECT COUNT(*) FROM web_users").Scan(&n); err != nil || n != 8 {
		t.Errorf("%d accounts (%v), want 8", n, err)
	}
	if err := app.QueryRow("SELECT COUNT(*) FROM web_federation_members").Scan(&n); err != nil || n != 1 {
		t.Errorf("%d member filings left (%v), want mod_kernel's", n, err)
	}
}
