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
	"time"

	"tgloggerd/webapi/internal/scope"
	"tgloggerd/webapi/internal/testdb"
)

// The group messages list without conditions, and its archive total,
// count exactly what the viewer sees: the sum of the visible groups'
// msg_count, never the table's row estimate, for every scope.
func TestGroupMessagesBrowseTotal(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample", "search").DB
	ctx := context.Background()
	admin := scope.For(scope.Viewer{ID: 2, Role: scope.Admin, HideGroups: []int64{-1001000000001}})
	member := scope.For(scope.Viewer{ID: 5, Role: scope.Member,
		GrantedGroups: []int64{-1001000000002, -1001000000003}})
	for name, sc := range map[string]scope.Scope{
		"superadmin":          scope.For(scope.Viewer{ID: 1, Role: scope.Superadmin}),
		"hidden-groups admin": admin, "member": member,
	} {
		cond, args := sc.GroupFilter("m.chat_id")
		var want int64
		if err := db.QueryRow("SELECT COUNT(*) FROM telegram_group_messages m WHERE "+cond,
			args...).Scan(&want); err != nil {
			t.Fatal(err)
		}
		if want == 0 {
			t.Fatalf("%s: no visible messages in the fixtures", name)
		}
		res, err := Search(ctx, db, sc, GroupMessages, SearchRequest{Limit: 2})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.Total != want || !res.TotalExact {
			t.Errorf("%s: total %d (exact %v), want %d exact", name, res.Total, res.TotalExact, want)
		}
		n, ok, err := ArchiveTotal(ctx, db, sc, GroupMessages)
		if err != nil {
			t.Fatalf("%s: archive total: %v", name, err)
		}
		if sc.SeesAllGroups() != ok || ok && n != want {
			t.Errorf("%s: archive total %d (%v), want %d for a viewer who sees all", name, n, ok, want)
		}
	}
}

// The dashboard's group messages card counts what the list counts, by
// the same query (so one cached answer serves both), and never reads
// the whole messages table: only today's count reads messages, by
// date.
func TestDashboardMessagesTotal(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample", "search").DB
	admin := scope.For(scope.Viewer{ID: 2, Role: scope.Admin, HideGroups: []int64{-1001000000001}})
	for name, sc := range map[string]scope.Scope{
		"superadmin":          scope.For(scope.Viewer{ID: 1, Role: scope.Superadmin}),
		"hidden-groups admin": admin,
	} {
		c := NewCountCache(time.Minute)
		var qs []string
		c.query = func(ctx context.Context, db *sql.DB, q string, args ...any) (int64, error) {
			qs = append(qs, q)
			return queryInt(ctx, db, q, args...)
		}
		ctx := WithCountCache(context.Background(), c)
		kpis, err := LoadKPIs(ctx, db, sc, time.Now().Unix(), time.UTC)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cond, args := sc.GroupFilter("m.chat_id")
		var want int64
		if err := db.QueryRow("SELECT COUNT(*) FROM telegram_group_messages m WHERE "+cond,
			args...).Scan(&want); err != nil {
			t.Fatal(err)
		}
		var got *KPI
		for i := range kpis {
			if kpis[i].Key == "group_messages" {
				got = &kpis[i]
			}
		}
		if got == nil || got.Total != want {
			t.Errorf("%s: group messages card %+v, want total %d", name, got, want)
		}
		for _, q := range qs {
			if strings.Contains(q, "telegram_group_messages") && !strings.Contains(q, "date >= ?") {
				t.Errorf("%s: a total reads the messages table: %s", name, q)
			}
		}
		// The list's total is the card's cached answer.
		n := len(qs)
		res, err := Search(ctx, db, sc, GroupMessages, SearchRequest{Limit: 2})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.Total != want || len(qs) != n {
			t.Errorf("%s: list total %d after %d more counts, want %d from the cache",
				name, res.Total, len(qs)-n, want)
		}
	}
}
