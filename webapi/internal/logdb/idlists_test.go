// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package logdb

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/scope"
	"tgloggerd/webapi/internal/testdb"
)

// explainWarns is the plan of q (as planOf) and the warning numbers
// its EXPLAIN raised.
func explainWarns(t *testing.T, db *sql.DB, q string, args ...any) ([][3]string, []int) {
	t.Helper()
	ctx := context.Background()
	c, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rows, err := c.QueryContext(ctx, "EXPLAIN FORMAT=TRADITIONAL "+q, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %.200s: %v", q, err)
	}
	cols, _ := rows.Columns()
	var plan [][3]string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		var r [3]string
		for i, col := range cols {
			switch col {
			case "table":
				r[0] = vals[i].String
			case "key":
				r[1] = vals[i].String
			case "select_type":
				r[2] = vals[i].String
			}
		}
		plan = append(plan, r)
	}
	rows.Close()
	ws, err := c.QueryContext(ctx, "SHOW WARNINGS")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	var codes []int
	for ws.Next() {
		var level, msg string
		var code int
		if err := ws.Scan(&level, &code, &msg); err != nil {
			t.Fatal(err)
		}
		codes = append(codes, code)
	}
	return plan, codes
}

// engineIDList is n ids from the engine, as engineIDs sets them.
func engineIDList(n int, from int64) []int64 {
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = from + int64(i)*7
	}
	return ids
}

// Long engine id lists do not overflow the range optimizer's memory
// (warning 3170, which drops every range of the table): when they
// confine every row, the count and the page read the rows by primary
// key; ORed with another condition, the optimizer gets more memory.
func TestEngineIDListPlans(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample").DB
	admin := scope.For(scope.Viewer{ID: 2, Role: scope.Admin, HideGroups: []int64{-1001000000001}})
	text := func(ids []int64, conn string) Cond {
		return Cond{C: "text", O: "matches", V: "x", HasV: true, N: conn, engine: true, engineIDs: ids}
	}
	for _, c := range []struct {
		name  string
		sc    scope.Scope
		req   SearchRequest
		bound bool
	}{
		// The list page's search text for an admin with hidden groups,
		// relevance and date sort.
		{"admin relevance", admin, SearchRequest{Internal: true, Limit: 50,
			Conds: []Cond{text(engineIDList(10000, 1), "AND"),
				{C: "is_forwarded", O: "=", V: "0", HasV: true}},
			rank: engineIDList(10000, 1)}, true},
		{"admin by date", admin, SearchRequest{Internal: true, Limit: 50, Sort: "date",
			Conds: []Cond{text(engineIDList(10000, 1), "AND"),
				{C: "is_forwarded", O: "=", V: "0", HasV: true}}}, true},
		// Ids alone, and two ORed lists.
		{"ids alone", scope.Everything(), SearchRequest{Limit: 50, Sort: "date",
			Conds: []Cond{text(engineIDList(3300, 1), "")}}, true},
		{"two lists", scope.Everything(), SearchRequest{Limit: 50, Sort: "date",
			Conds: []Cond{text(engineIDList(2500, 1), "OR"), text(engineIDList(2500, 2), "")}}, true},
		// A list ORed with a chat: not every row is in a list.
		{"list or chat", scope.Everything(), SearchRequest{Limit: 50, Sort: "date",
			Conds: []Cond{text(engineIDList(10000, 1), "OR"),
				{C: "chat_id", O: "=", V: "-1001000000002", HasV: true}}}, false},
	} {
		b, err := GroupMessages.build(c.sc, c.req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for what, q := range map[string]string{"count": b.countSQL, "page": b.pageSQL} {
			args := b.countArgs()
			if what == "page" {
				args = b.pageArgs()
			}
			plan, warns := explainWarns(t, db, q, args...)
			for _, w := range warns {
				if w == 3170 {
					t.Errorf("%s %s: the range optimizer ran out of memory: %v", c.name, what, plan)
				}
			}
			k, _ := keyOf(plan, "m")
			if c.bound && k != "PRIMARY" {
				t.Errorf("%s %s reads m by %q: %v", c.name, what, k, plan)
			}
			if !c.bound && !strings.Contains(q, "SET_VAR(range_optimizer_max_mem_size") {
				t.Errorf("%s %s: %.120s", c.name, what, q)
			}
		}
	}
}
