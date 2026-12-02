// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package logdb

import (
	"context"
	"testing"

	"tgloggerd/webapi/internal/testdb"
)

// A group's known members are counted from the (chat_id,
// sender_user_id) index, whatever the optimizer would pick by itself
// (a skip scan over every sender of the archive, or the (chat_id,
// date) index and a deduplicating temporary table), and the count is
// the distinct senders plus the admins.
func TestKnownMembersPlan(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample").DB
	// 1500 users, then 3000 messages in GNU/Weeb from 1000 of them and
	// 1000 in Rust from all, a minute apart.
	if _, err := db.Exec("INSERT INTO telegram_users (id, first_name, type) " +
		"WITH RECURSIVE d (x) AS (SELECT 0 UNION ALL SELECT x + 1 FROM d WHERE x < 99), " +
		"n (i) AS (SELECT a.x * 100 + b.x + 1 FROM d a, d b) " +
		"SELECT 9400000000 + i, CONCAT('u', i), 'regular' FROM n WHERE i <= 1500"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO telegram_group_messages (chat_id, message_id, " +
		"sender_user_id, date, content_type, text) " +
		"WITH RECURSIVE d (x) AS (SELECT 0 UNION ALL SELECT x + 1 FROM d WHERE x < 99), " +
		"n (i) AS (SELECT a.x * 100 + b.x + 1 FROM d a, d b) " +
		"SELECT IF(i <= 3000, -1001000000001, -1001000000003), (900000 + i) << 20, " +
		"9400000001 + IF(i <= 3000, i % 1000, i % 1500), 1794000000 + i * 60, 'text', 'filler' " +
		"FROM n WHERE i <= 4000"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ANALYZE TABLE telegram_group_messages, telegram_group_admins, " +
		"telegram_users"); err != nil {
		t.Fatal(err)
	}
	for _, g := range []int64{-1001000000001, -1001000000003} {
		plan := planOf(t, db, knownMembersSQL, g, g)
		t.Logf("known members of %d: %v", g, plan)
		if k, _ := keyOf(plan, "telegram_group_messages"); k != "idx_group_messages_chat_sender" {
			t.Errorf("known members of %d read the messages by %q: %v", g, k, plan)
		}
		var want int64
		if err := db.QueryRow("SELECT COUNT(*) FROM (SELECT sender_user_id FROM telegram_group_messages "+
			"IGNORE INDEX (idx_group_messages_chat_sender) WHERE chat_id = ? AND sender_user_id IS NOT NULL "+
			"UNION SELECT user_id FROM telegram_group_admins WHERE group_id = ?) k", g, g).Scan(&want); err != nil {
			t.Fatal(err)
		}
		n, err := Chat{Group: true, ID: g}.KnownMembers(context.Background(), db)
		if err != nil || n != want || n < 1000 {
			t.Errorf("known members of %d: %d (%v), want %d", g, n, err, want)
		}
	}
}
