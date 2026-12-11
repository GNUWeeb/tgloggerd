// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package logdb

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/scope"
	"tgloggerd/webapi/internal/testdb"
)

// treeOf is the plan of q, as EXPLAIN FORMAT=TREE shows it.
func treeOf(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var plan string
	if err := db.QueryRow("EXPLAIN FORMAT=TREE "+q, args...).Scan(&plan); err != nil {
		t.Fatalf("EXPLAIN %s: %v", q, err)
	}
	return plan
}

// sortArchive fills db with 20000 messages in GNU/Weeb, three to a
// second, so that a sort by date has ties for the id to break, and
// 20000 files of 100 sizes.
func sortArchive(t *testing.T, db *sql.DB) {
	t.Helper()
	const n = "WITH RECURSIVE d (x) AS (SELECT 0 UNION ALL SELECT x + 1 FROM d WHERE x < 99), " +
		"n (i) AS (SELECT a.x * 200 + b.x * 2 + c.x + 1 FROM d a, d b, d c WHERE c.x < 2) "
	for _, q := range []string{
		"INSERT INTO telegram_group_messages (id, chat_id, message_id, sender_user_id, date, " +
			"content_type, text) " + n +
			"SELECT 8000000 + i, -1001000000001, (900000 + i) << 20, 9299000001 + (i % 8), " +
			"1794000000 + i DIV 3, 'text', 'filler' FROM n",
		"INSERT INTO telegram_files (id, tg_file_id, file_type, file_size, created_at) " + n +
			"SELECT 8000000 + i, CONCAT('sort-', i), 'photo', 1000 + i % 100, " +
			"'2025-01-01' + INTERVAL i MINUTE FROM n",
		"ANALYZE TABLE telegram_group_messages, telegram_files",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// pageIDs runs b's page and answers its rows' ids.
func pageIDs(t *testing.T, db *sql.DB, b *built) []string {
	t.Helper()
	rs, err := db.Query(b.pageSQL, b.pageArgs()...)
	if err != nil {
		t.Fatalf("%s: %v", b.pageSQL, err)
	}
	rows, err := scanRows(rs)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.Str("id")
	}
	return ids
}

// queryIDs answers the first column of q's rows.
func queryIDs(t *testing.T, db *sql.DB, q string) []string {
	t.Helper()
	rs, err := db.Query(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rs.Close()
	var ids []string
	for rs.Next() {
		var id string
		if err := rs.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

// readsInOrder is whether plan reads e's table through index in the
// order asked for: no scan of the table, and no sort of its rows that
// a LIMIT cuts short (a sort of every row to find the page's). Sorting
// only a page's rows, after reading them by id, is cheap and allowed.
func readsInOrder(plan string, e *Entity, index string) bool {
	alias, _, _ := strings.Cut(e.idCol, ".")
	if !strings.Contains(plan, " on "+alias+" using "+index) ||
		strings.Contains(plan, "Table scan on "+alias+" ") {
		return false
	}
	for _, l := range strings.Split(plan, "\n") {
		if strings.Contains(l, "-> Sort") && strings.Contains(l, " "+alias+".") &&
			strings.Contains(l, "limit input") {
			return false
		}
	}
	return true
}

// A sort reads its index in either direction: the id breaking ties
// follows the sort's direction, as the index holds it, so an ascending
// page stops at its last row instead of sorting every row first, and
// ties come out in the sort's direction too.
func TestSortDirectionPlans(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample").DB
	sortArchive(t, db)
	for _, c := range []struct {
		name  string
		e     *Entity
		req   SearchRequest
		index string
		want  string
	}{
		{"messages by date", GroupMessages, SearchRequest{Limit: 50, Order: "asc"},
			"idx_group_messages_date",
			"SELECT id FROM telegram_group_messages ORDER BY date, id LIMIT 50"},
		{"messages by date, desc", GroupMessages, SearchRequest{Limit: 50},
			"idx_group_messages_date",
			"SELECT id FROM telegram_group_messages ORDER BY date DESC, id DESC LIMIT 50"},
		{"files by size", Files, SearchRequest{Limit: 24, Sort: "size", Order: "asc"},
			"idx_files_file_size",
			"SELECT id FROM telegram_files ORDER BY file_size, id LIMIT 24"},
		{"files by created_at", Files,
			SearchRequest{Limit: 24, Sort: "created_at", Order: "asc"},
			"idx_files_created_at",
			"SELECT id FROM telegram_files ORDER BY created_at, id LIMIT 24"},
	} {
		b, err := c.e.build(scope.Everything(), c.req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		plan := treeOf(t, db, b.pageSQL, b.pageArgs()...)
		t.Logf("%s: %s", c.name, plan)
		if !readsInOrder(plan, c.e, c.index) {
			t.Errorf("%s: not read in %s's order:\n%s", c.name, c.index, plan)
		}
		got, want := pageIDs(t, db, b), queryIDs(t, db, c.want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: page %v, want %v", c.name, got, want)
		}
	}
}

// A deep page of a message list skips its offset in the bare table,
// by the date index alone, and joins only its own rows; the joined
// statement would join every skipped row, and past a share of the
// table the optimizer scans and sorts all of it instead. The rows are
// those of the plain query, near the start and deep, either way.
func TestDeepPagePlans(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample").DB
	sortArchive(t, db)
	for _, c := range []struct {
		offset int
		order  string
	}{{0, "desc"}, {1000, "desc"}, {19000, "desc"}, {19000, "asc"}} {
		name := fmt.Sprintf("offset %d %s", c.offset, c.order)
		b, err := GroupMessages.build(scope.Everything(),
			SearchRequest{Limit: 50, Offset: c.offset, Order: c.order})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		plan := treeOf(t, db, b.pageSQL, b.pageArgs()...)
		t.Logf("%s: %s", name, plan)
		if !readsInOrder(plan, GroupMessages, "idx_group_messages_date") {
			t.Errorf("%s: the offset is not skipped in the date index:\n%s", name, plan)
		}
		got := pageIDs(t, db, b)
		want := queryIDs(t, db, fmt.Sprintf("SELECT id FROM telegram_group_messages "+
			"ORDER BY date %[1]s, id %[1]s LIMIT 50 OFFSET %[2]d", c.order, c.offset))
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: page %v, want %v", name, got, want)
		}
	}
}
