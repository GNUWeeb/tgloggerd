// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package logdb

import (
	"context"
	"testing"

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
