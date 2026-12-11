// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"os"
	"slices"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/auth"
)

// Web migration 000004 upgrades today's accounts in place: admin
// becomes superadmin and viewer member, with their passwords and
// session epochs kept, so they sign in and stay signed in.
func TestMigrationUpgradesRoles(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000003")
	hash, _ := auth.HashPassword("before-the-upgrade")
	if _, err := db.Exec("INSERT INTO web_users (username, password_hash, role, "+
		"session_epoch) VALUES ('boss', ?, 'admin', 3), ('peek', ?, 'viewer', 1)",
		hash, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO web_audit (web_user_id, action) VALUES (1, 'login_ok')"); err != nil {
		t.Fatal(err)
	}
	migrateAppDB(t, db, "000004")

	rows, err := db.Query("SELECT username, role, password_hash, session_epoch, " +
		"is_active, must_change_password, display_name, email IS NULL, " +
		"created_by IS NULL FROM web_users ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string][2]any{"boss": {"superadmin", uint32(3)}, "peek": {"member", uint32(1)}}
	n := 0
	for rows.Next() {
		var (
			name, role, h, display     string
			epoch                      uint32
			active, must, noMail, noBy bool
		)
		if err := rows.Scan(&name, &role, &h, &epoch, &active, &must, &display,
			&noMail, &noBy); err != nil {
			t.Fatal(err)
		}
		w := want[name]
		if role != w[0] || epoch != w[1] || h != hash || !active || must || display != "" ||
			!noMail || !noBy {
			t.Errorf("%s after the upgrade: %s %d %v %v %q", name, role, epoch, active, must, display)
		}
		n++
	}
	if n != 2 {
		t.Fatalf("%d accounts after the upgrade", n)
	}
	var target any
	if err := db.QueryRow("SELECT target_user_id FROM web_audit").Scan(&target); err != nil || target != nil {
		t.Fatalf("audit row after the upgrade: %v %v", target, err)
	}

	// Both sign in with their old passwords, with the new roles, once
	// the later migrations are in as well.
	migrateAppDB(t, db, "")
	h := newHandler(db, 5)
	for name, role := range map[string]string{"boss": "superadmin", "peek": "member"} {
		c := &client{t: t, h: h, cookies: map[string]string{}}
		a := c.login(name, "before-the-upgrade")
		if a.status != 200 || a.body["user"].(map[string]any)["role"] != role {
			t.Fatalf("%s signs in: %d %v", name, a.status, a.body)
		}
	}
}

// Web migration 000005 only adds tables: the accounts stay as they
// were, signed-in sessions with them, and its down migration leaves
// the schema of 000004.
func TestMigrationAddsSettings(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000004")
	hash, _ := auth.HashPassword("before-the-upgrade")
	if _, err := db.Exec("INSERT INTO web_users (username, password_hash, role, "+
		"session_epoch) VALUES ('boss', ?, 'superadmin', 2)", hash); err != nil {
		t.Fatal(err)
	}
	tables := func() int {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables " +
			"WHERE table_schema = DATABASE() AND table_name IN ('web_user_settings', " +
			"'web_pinned_groups', 'web_saved_searches', 'web_sessions')").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	migrateAppDB(t, db, "000005")
	if n := tables(); n != 4 {
		t.Fatalf("%d of the 4 tables after the upgrade", n)
	}
	var epoch uint32
	if err := db.QueryRow("SELECT session_epoch FROM web_users WHERE username = 'boss'").
		Scan(&epoch); err != nil || epoch != 2 {
		t.Fatalf("account after the upgrade: epoch %d, %v", epoch, err)
	}

	down, err := os.ReadFile("../../../web/migrations/000005_create_account_settings.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	if n := tables(); n != 0 {
		t.Fatalf("%d tables left after the down migration", n)
	}
}

// Web migration 000006 adds the federations and keeps today's rights:
// every admin administers the Default federation (id 0) and every
// member, disabled ones too, is filed in it, so an admin still manages
// every member. Superadmins get no rows (they administer everything).
// Its down migration drops the tables again.
func TestMigrationAddsFederations(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000005")
	hash, _ := auth.HashPassword("before-the-upgrade")
	if _, err := db.Exec("INSERT INTO web_users (id, username, password_hash, role, is_active) "+
		"VALUES (1, 'boss', ?, 'superadmin', 1), (2, 'lead', ?, 'admin', 1), "+
		"(3, 'old_lead', ?, 'admin', 0), (4, 'peek', ?, 'member', 1), "+
		"(5, 'gone', ?, 'member', 0)", hash, hash, hash, hash, hash); err != nil {
		t.Fatal(err)
	}
	migrateAppDB(t, db, "000006")

	var (
		id      uint64
		name    string
		by, at  any
		nGroups int
	)
	if err := db.QueryRow("SELECT id, name, created_by, created_at FROM web_federations").
		Scan(&id, &name, &by, &at); err != nil || id != 0 || name != "Default" || by != nil || at != nil {
		t.Fatalf("Default after the upgrade: %d %q %v %v, %v", id, name, by, at, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM web_federation_groups").Scan(&nGroups); err != nil ||
		nGroups != 0 {
		t.Fatalf("%d stored groups after the upgrade, %v", nGroups, err)
	}
	usersIn := func(table string) []uint64 {
		rows, err := db.Query("SELECT web_user_id FROM " + table +
			" WHERE federation_id = 0 ORDER BY web_user_id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []uint64
		for rows.Next() {
			var u uint64
			if err := rows.Scan(&u); err != nil {
				t.Fatal(err)
			}
			out = append(out, u)
		}
		return out
	}
	if got := usersIn("web_federation_admins"); !slices.Equal(got, []uint64{2, 3}) {
		t.Errorf("admins of Default after the upgrade: %v", got)
	}
	if got := usersIn("web_federation_members"); !slices.Equal(got, []uint64{4, 5}) {
		t.Errorf("members of Default after the upgrade: %v", got)
	}

	// The admin still manages both members once the service reads the
	// federations.
	migrateAppDB(t, db, "")
	h := newHandler(db, 5)
	lead := newSession(t, h, "lead", "before-the-upgrade")
	if got := lead.call("GET", "/api/accounts", nil); got.status != 200 ||
		!slices.Equal(ids(got), []string{"gone", "peek"}) {
		t.Fatalf("lead's accounts after the upgrade: %d %v", got.status, got.body)
	}

	// The later migrations go down first, as golang-migrate takes them:
	// member grants refer to the federations' tables.
	downAppDB(t, db, "000006")
	down, err := os.ReadFile("../../../web/migrations/000006_create_federations.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	var left int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables " +
		"WHERE table_schema = DATABASE() AND table_name LIKE 'web_federation%'").Scan(&left); err != nil ||
		left != 0 {
		t.Fatalf("%d tables left after the down migration, %v", left, err)
	}
}

// Web migration 000007 keeps the addresses recorded so far, unverified,
// adds the link and device tables, and its down migration removes them
// again with the addresses still in place.
func TestMigrationAddsEmailVerification(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000006")
	if _, err := db.Exec("INSERT INTO web_users (username, password_hash, role, email) " +
		"VALUES ('boss', 'x', 'superadmin', 'boss@example.org'), ('peek', 'x', 'member', NULL)"); err != nil {
		t.Fatal(err)
	}
	tables := func() int {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables " +
			"WHERE table_schema = DATABASE() AND table_name IN ('web_email_links', " +
			"'web_known_devices')").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	migrateAppDB(t, db, "000007")
	if n := tables(); n != 2 {
		t.Fatalf("%d of the 2 tables after the upgrade", n)
	}
	var verified int
	if err := db.QueryRow("SELECT COUNT(*) FROM web_users WHERE email_verified_at IS NOT NULL").
		Scan(&verified); err != nil || verified != 0 {
		t.Fatalf("%d verified addresses after the upgrade, %v", verified, err)
	}

	down, err := os.ReadFile("../../../web/migrations/000007_add_account_email.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	if n := tables(); n != 0 {
		t.Fatalf("%d tables left after the down migration", n)
	}
	var email string
	if err := db.QueryRow("SELECT email FROM web_users WHERE username = 'boss'").Scan(&email); err != nil ||
		email != "boss@example.org" {
		t.Fatalf("address after the down migration: %q %v", email, err)
	}
}

// Web migration 000008 only adds web_resource_relations, empty: every
// resource starts with no owner (the superadmins'), and the accounts
// stay as they were. One owner per resource, any number of other
// relations. Its down migration drops the table again.
func TestMigrationAddsResourceRelations(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000006")
	hash, _ := auth.HashPassword("before-the-upgrade")
	if _, err := db.Exec("INSERT INTO web_users (id, username, password_hash, role, "+
		"session_epoch) VALUES (1, 'boss', ?, 'superadmin', 2), (2, 'peek', ?, 'member', 1)",
		hash, hash); err != nil {
		t.Fatal(err)
	}
	migrateAppDB(t, db, "000008")
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM web_resource_relations").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d relations after the upgrade, %v", n, err)
	}
	var epoch uint32
	if err := db.QueryRow("SELECT session_epoch FROM web_users WHERE username = 'boss'").
		Scan(&epoch); err != nil || epoch != 2 {
		t.Fatalf("account after the upgrade: epoch %d, %v", epoch, err)
	}
	ins := func(rel string, uid int) error {
		_, err := db.Exec("INSERT INTO web_resource_relations (resource_type, resource_id, "+
			"relation, user_id) VALUES ('mcp_group', -1001, ?, ?)", rel, uid)
		return err
	}
	if err := ins("owner", 1); err != nil {
		t.Fatal(err)
	}
	if err := ins("owner", 2); err == nil {
		t.Error("a second owner")
	}
	if err := ins("viewer", 1); err != nil {
		t.Error(err)
	}
	if err := ins("viewer", 2); err != nil {
		t.Error(err)
	}
	if err := ins("owner", 99); err == nil {
		t.Error("an owner that is no account")
	}
	if _, err := db.Exec("DELETE FROM web_users WHERE id = 1"); err == nil {
		t.Error("deleted an account that owns a resource")
	}

	down, err := os.ReadFile("../../../web/migrations/000008_create_resource_relations.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables " +
		"WHERE table_schema = DATABASE() AND table_name = 'web_resource_relations'").Scan(&n); err != nil ||
		n != 0 {
		t.Fatalf("%d tables left after the down migration, %v", n, err)
	}
}

// Web migration 000012 adds the member grants, empty: no member sees a
// group until it is granted one. A grant hangs off the member's filing
// in its federation, so leaving the federation, deleting the
// federation or the account drops it. Its down migration drops the
// tables again.
func TestMigrationAddsMemberGrants(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000011")
	hash, _ := auth.HashPassword("before-the-upgrade")
	if _, err := db.Exec("INSERT INTO web_users (id, username, password_hash, role) "+
		"VALUES (1, 'boss', ?, 'superadmin'), (2, 'peek', ?, 'member'), (3, 'look', ?, 'member')",
		hash, hash, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO web_federations (id, name) VALUES (1, 'Kernel'); " +
		"INSERT INTO web_federation_members (federation_id, web_user_id) VALUES (0, 2), (1, 2), (0, 3)"); err != nil {
		t.Fatal(err)
	}
	migrateAppDB(t, db, "000012")
	count := func(table string) int {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count("web_member_grant_groups") + count("web_member_abilities"); n != 0 {
		t.Fatalf("%d grants after the upgrade", n)
	}
	grant := func(uid, fed int, group int64) error {
		_, err := db.Exec("INSERT INTO web_member_grant_groups (web_user_id, federation_id, group_id) "+
			"VALUES (?, ?, ?)", uid, fed, group)
		return err
	}
	for _, g := range []struct {
		uid, fed int
		group    int64
	}{{2, 0, -1001}, {2, 1, -1002}, {3, 0, -1001}} {
		if err := grant(g.uid, g.fed, g.group); err != nil {
			t.Fatal(err)
		}
	}
	if err := grant(3, 1, -1002); err == nil {
		t.Error("a grant in a federation the member is not filed in")
	}
	if _, err := db.Exec("INSERT INTO web_member_abilities (web_user_id, ability) " +
		"VALUES (2, 'forward'), (2, 'fetch_files')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO web_member_abilities (web_user_id, ability) " +
		"VALUES (2, 'join_chat')"); err == nil {
		t.Error("an ability members cannot have")
	}
	// Leaving Default drops its grant; deleting the federation drops
	// the other; deleting the account drops its abilities.
	if _, err := db.Exec("DELETE FROM web_federation_members WHERE federation_id = 0 AND web_user_id = 2"); err != nil {
		t.Fatal(err)
	}
	if n := count("web_member_grant_groups"); n != 2 {
		t.Errorf("%d grants after leaving Default, want 2", n)
	}
	if _, err := db.Exec("DELETE FROM web_federations WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if n := count("web_member_grant_groups"); n != 1 {
		t.Errorf("%d grants after deleting the federation, want 1", n)
	}
	if _, err := db.Exec("DELETE FROM web_users WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if n := count("web_member_abilities"); n != 0 {
		t.Errorf("%d abilities after deleting the account", n)
	}

	down, err := os.ReadFile("../../../web/migrations/000012_create_member_grants.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	var left int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables " +
		"WHERE table_schema = DATABASE() AND table_name LIKE 'web_member%'").Scan(&left); err != nil ||
		left != 0 {
		t.Fatalf("%d tables left after the down migration, %v", left, err)
	}
}

// Web migration 000015 gives every MCP token to the account named
// superadmin, auditing each change; its down migration puts the
// owners back, and a second up does the same as the first.
func TestMigrationTransfersMCPTokens(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000013")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run := func(file string) {
		t.Helper()
		q, err := os.ReadFile("../../../web/migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(q))
	}
	// 1 an admin, 2 the superadmin, 3 a member, 4 another superadmin.
	exec("INSERT INTO web_users (id, username, password_hash, role) VALUES " +
		"(1, 'boss', '', 'admin'), (2, 'superadmin', '', 'superadmin'), " +
		"(3, 'peek', '', 'member'), (4, 'ops', '', 'superadmin')")
	// Tokens 1 and 2 owned by their minters, 3 by superadmin already,
	// 4 without an owner row, as the Drogon pages leave one.
	exec("INSERT INTO web_mcp_tokens (id, web_user_id, name, token_sha256) VALUES " +
		"(1, 1, 'a', UNHEX(SHA2('a', 256))), (2, 3, 'b', UNHEX(SHA2('b', 256))), " +
		"(3, 2, 'c', UNHEX(SHA2('c', 256))), (4, 4, 'd', UNHEX(SHA2('d', 256)))")
	exec("INSERT INTO web_resource_relations (resource_type, resource_id, relation, user_id) " +
		"VALUES ('mcp_token', 1, 'owner', 1), ('mcp_token', 2, 'owner', 3), " +
		"('mcp_token', 3, 'owner', 2), ('mcp_group', -100, 'owner', 1)")
	owners := func() string {
		t.Helper()
		rows, err := db.Query("SELECT CONCAT(resource_type, ' ', resource_id, '=', user_id) " +
			"FROM web_resource_relations ORDER BY resource_type, resource_id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	audit := func() string {
		t.Helper()
		rows, err := db.Query("SELECT CONCAT_WS(' ', IFNULL(web_user_id, '-'), target_user_id, " +
			"action, detail) FROM web_audit ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return strings.Join(out, "; ")
	}
	const (
		before  = "mcp_group -100=1, mcp_token 1=1, mcp_token 2=3, mcp_token 3=2"
		after   = "mcp_group -100=1, mcp_token 1=2, mcp_token 2=2, mcp_token 3=2, mcp_token 4=2"
		audited = "- 2 owner_transfer mcp_token 1 from 1 to 2 superadmin-transfer; " +
			"- 2 owner_transfer mcp_token 2 from 3 to 2 superadmin-transfer; " +
			"- 2 owner_set mcp_token 4 superadmin-transfer"
	)
	if got := owners(); got != before {
		t.Fatalf("before: %s", got)
	}
	for round := 1; round <= 2; round++ {
		run("000015_transfer_mcp_tokens_to_superadmin.up.sql")
		if got := owners(); got != after {
			t.Errorf("up %d: %s", round, got)
		}
		if got := audit(); got != audited {
			t.Errorf("up %d audit: %s", round, got)
		}
		var minters string
		if err := db.QueryRow("SELECT GROUP_CONCAT(web_user_id ORDER BY id) FROM web_mcp_tokens").
			Scan(&minters); err != nil || minters != "1,3,2,4" {
			t.Errorf("up %d changed the minters: %s %v", round, minters, err)
		}
		// Again: everything is superadmin's, so nothing changes.
		run("000015_transfer_mcp_tokens_to_superadmin.up.sql")
		if got, a := owners(), audit(); got != after || a != audited {
			t.Errorf("up %d repeated: %s; %s", round, got, a)
		}
		run("000015_transfer_mcp_tokens_to_superadmin.down.sql")
		if got := owners(); got != before {
			t.Errorf("down %d: %s", round, got)
		}
		if got := audit(); got != "" {
			t.Errorf("down %d left audit rows: %s", round, got)
		}
	}

	// Without an account named superadmin with that role, nothing
	// changes.
	exec("UPDATE web_users SET role = 'admin' WHERE id = 2")
	run("000015_transfer_mcp_tokens_to_superadmin.up.sql")
	if got, a := owners(), audit(); got != before || a != "" {
		t.Errorf("without a superadmin: %s; %s", got, a)
	}
	exec("UPDATE web_users SET role = 'superadmin', username = 'root' WHERE id = 2")
	run("000015_transfer_mcp_tokens_to_superadmin.up.sql")
	if got, a := owners(), audit(); got != before || a != "" {
		t.Errorf("without the name superadmin: %s; %s", got, a)
	}
}

// Web migration 000016 lets a member hold mcp_tokens; its down
// migration takes the ability away again.
func TestMigrationAddsMCPTokensAbility(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000016")
	if _, err := db.Exec("INSERT INTO web_users (id, username, password_hash, role) VALUES " +
		"(2, 'peek', '', 'member')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO web_member_abilities (web_user_id, ability) " +
		"VALUES (2, 'forward'), (2, 'mcp_tokens')"); err != nil {
		t.Fatal(err)
	}
	downAppDB(t, db, "000015")
	var got string
	if err := db.QueryRow("SELECT GROUP_CONCAT(ability) FROM web_member_abilities").Scan(&got); err != nil ||
		got != "forward" {
		t.Errorf("after the down migration: %q %v", got, err)
	}
	if _, err := db.Exec("INSERT INTO web_member_abilities (web_user_id, ability) " +
		"VALUES (2, 'mcp_tokens')"); err == nil {
		t.Error("mcp_tokens stored after the down migration")
	}
}

// Web migration 000018 adds the configurations' federations, empty:
// every configuration stays in Default until one is filed elsewhere.
// A row needs its federation and goes with it. Its down migration
// drops the table again, and up applies once more after it.
func TestMigrationAddsResourceFederations(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000014")
	if _, err := db.Exec("INSERT INTO web_federations (id, name) VALUES (1, 'Kernel')"); err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("../../../web/migrations/000018_create_resource_federations.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := os.ReadFile("../../../web/migrations/000018_create_resource_federations.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		if _, err := db.Exec(string(up)); err != nil {
			t.Fatalf("up %d: %v", round, err)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM web_resource_federations").Scan(&n); err != nil || n != 0 {
			t.Fatalf("%d rows after up, %v", n, err)
		}
		ins := func(id int64, fed uint64) error {
			_, err := db.Exec("INSERT INTO web_resource_federations (resource_type, resource_id, "+
				"federation_id) VALUES ('t2d_webhook', ?, ?)", id, fed)
			return err
		}
		if err := ins(1, 1); err != nil {
			t.Fatal(err)
		}
		if err := ins(1, 1); err == nil {
			t.Error("two federations for one configuration")
		}
		if err := ins(2, 9); err == nil {
			t.Error("a federation that does not exist")
		}
		if round == 0 {
			if _, err := db.Exec("DELETE FROM web_federations WHERE id = 1"); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM web_resource_federations").Scan(&n); err != nil || n != 0 {
				t.Errorf("%d rows after deleting the federation, %v", n, err)
			}
			if _, err := db.Exec("INSERT INTO web_federations (id, name) VALUES (1, 'Kernel')"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec(string(down)); err != nil {
			t.Fatalf("down %d: %v", round, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables " +
			"WHERE table_schema = DATABASE() AND table_name = 'web_resource_federations'").Scan(&n); err != nil ||
			n != 0 {
			t.Fatalf("%d tables left after the down migration, %v", n, err)
		}
	}
}

// Web migration 000020 starts the federation ids past every id given
// before: the live ones, those token scope entries still name, and
// those federation_create audit rows recorded; whichever is highest.
// Its down migration drops the table again.
func TestMigrationFederationSeq(t *testing.T) {
	t.Parallel()
	db := emptyAppDB(t)
	migrateAppDB(t, db, "000019")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	next := func() uint64 {
		t.Helper()
		var n uint64
		if err := db.QueryRow("SELECT next_id FROM web_federation_seq").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec("INSERT INTO web_users (id, username, password_hash, role) VALUES (1, 'boss', 'x', 'superadmin')")
	exec("INSERT INTO web_mcp_tokens (id, web_user_id, name, token_sha256) VALUES " +
		"(1, 1, 't', UNHEX(SHA2('t', 256)))")
	// Only Default: the first federation gets 1.
	migrateAppDB(t, db, "000020")
	if n := next(); n != 1 {
		t.Errorf("Default only: next_id %d", n)
	}
	for _, c := range []struct {
		what, q string
		want    uint64
	}{
		{"a live federation", "INSERT INTO web_federations (id, name) VALUES (4, 'Live')", 5},
		{"a scope entry", "INSERT INTO web_mcp_token_scopes (token_id, kind, target_id) " +
			"VALUES (1, 'federation', 7), (1, 'group', -1001000000099)", 8},
		{"an audit row", "INSERT INTO web_audit (web_user_id, action, detail) VALUES " +
			"(1, 'federation_create', 'federation 12 Gone; groups -1001000000001'), " +
			"(1, 'federation_create', 'something else 99'), " +
			"(1, 'federation_update', 'federation 50 name Gone -> Other')", 13},
	} {
		downAppDB(t, db, "000019")
		exec(c.q)
		migrateAppDB(t, db, "000020")
		if n := next(); n != c.want {
			t.Errorf("after %s: next_id %d, want %d", c.what, n, c.want)
		}
	}
	downAppDB(t, db, "000019")
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.TABLES WHERE " +
		"TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'web_federation_seq'").Scan(&n); err != nil || n != 0 {
		t.Errorf("down: %d tables, %v", n, err)
	}
}
