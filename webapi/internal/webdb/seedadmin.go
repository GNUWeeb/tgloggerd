// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package webdb

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Seeded is what SeedAdmin did.
type Seeded struct {
	ID       uint64
	Username string // as stored
	Created  bool
	// The account's role and state before a reset.
	OldRole   string
	WasActive bool
}

// SeedAdmin creates the account named username as an active
// superadmin with the password hash given, or resets the account of
// that name (compared as the column's collation compares) to one, for
// `webapi seed-admin` (web/docs/accounts.md). A reset sets the
// password, re-enables the account, makes it a superadmin, drops what
// only an admin or a member has (federations administered or filed
// in, hidden groups, hide_private, join_chat, abilities; a member's
// grants go with its filings) and bumps session_epoch, ending every
// session of the account. It is one transaction, audited by no
// account and from no address, as account_create or account_update
// with the account as the target and a detail ending "seed-admin".
// MCP tokens are left alone.
func SeedAdmin(ctx context.Context, db *sql.DB, username, passwordHash string) (Seeded, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Seeded{}, err
	}
	defer tx.Rollback()

	var (
		res                       Seeded
		hidePrivate, joinChat     bool
		adminOf, feds, hidden, ab sql.NullString
	)
	err = tx.QueryRowContext(ctx,
		"SELECT id, username, role, is_active, hide_private, join_chat, "+
			"(SELECT GROUP_CONCAT(federation_id ORDER BY federation_id) "+
			"FROM web_federation_admins a WHERE a.web_user_id = u.id), "+
			"(SELECT GROUP_CONCAT(federation_id ORDER BY federation_id) "+
			"FROM web_federation_members m WHERE m.web_user_id = u.id), "+
			"(SELECT GROUP_CONCAT(group_id ORDER BY group_id) "+
			"FROM web_admin_hidden_groups h WHERE h.web_user_id = u.id), "+
			"(SELECT GROUP_CONCAT(ability ORDER BY ability) "+
			"FROM web_member_abilities b WHERE b.web_user_id = u.id) "+
			"FROM web_users u WHERE username = ? FOR UPDATE", username).
		Scan(&res.ID, &res.Username, &res.OldRole, &res.WasActive, &hidePrivate, &joinChat,
			&adminOf, &feds, &hidden, &ab)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Seeded{}, err
	}

	// The unqualified session_epoch is the stored row's;
	// n.session_epoch would be the new row's default.
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO web_users (username, password_hash, role, is_active) "+
			"VALUES (?, ?, 'superadmin', 1) AS n ON DUPLICATE KEY UPDATE "+
			"password_hash = n.password_hash, role = 'superadmin', is_active = 1, "+
			"must_change_password = 0, hide_private = 0, join_chat = 0, "+
			"session_epoch = session_epoch + 1", username, passwordHash); err != nil {
		return Seeded{}, err
	}

	var action, detail string
	if !exists {
		if err := tx.QueryRowContext(ctx,
			"SELECT id, username FROM web_users WHERE username = ?", username).
			Scan(&res.ID, &res.Username); err != nil {
			return Seeded{}, err
		}
		res.Created = true
		action, detail = "account_create", res.Username+" role=superadmin seed-admin"
	} else {
		var parts []string
		if res.OldRole != "superadmin" {
			parts = append(parts, "role "+res.OldRole+"->superadmin")
		}
		if !res.WasActive {
			parts = append(parts, "enabled")
		}
		for _, l := range []struct {
			what string
			v    sql.NullString
		}{{"admin_of", adminOf}, {"federations", feds}, {"hide_groups", hidden}} {
			if l.v.Valid {
				parts = append(parts, l.what+" "+l.v.String+"->none")
			}
		}
		if hidePrivate {
			parts = append(parts, "hide_private off")
		}
		if joinChat {
			parts = append(parts, "join_chat off")
		}
		if ab.Valid {
			parts = append(parts, "abilities "+ab.String+"->none")
		}
		parts = append(parts, "password", "seed-admin")
		for _, table := range []string{"web_federation_admins", "web_federation_members",
			"web_admin_hidden_groups", "web_member_abilities"} {
			if _, err := tx.ExecContext(ctx,
				"DELETE FROM "+table+" WHERE web_user_id = ?", res.ID); err != nil {
				return Seeded{}, err
			}
		}
		action, detail = "account_update", strings.Join(parts, "; ")
	}

	if _, err := tx.ExecContext(ctx,
		"INSERT INTO web_audit (web_user_id, target_user_id, action, ip, detail) "+
			"VALUES (NULL, ?, ?, NULL, ?)", res.ID, action, auditDetail(detail)); err != nil {
		return Seeded{}, err
	}
	return res, tx.Commit()
}
