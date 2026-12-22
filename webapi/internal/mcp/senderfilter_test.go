// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/testdb"
)

// The leaderboard's filters (senderfilter.go); their answers are tested
// over /mcp (internal/server, mcpsenderfilter_test.go).

// A call without filters, or with each at its default, adds nothing to
// the statement or the answer, whether the token sees deleted messages
// or not.
func TestSenderFilterNone(t *testing.T) {
	t.Parallel()
	for _, args := range []map[string]any{{}, {"match": nil, "content_type": nil, "after_message_id": nil,
		"before_message_id": nil, "exclude_bots": false, "include_deleted": true}} {
		for _, hide := range []bool{false, true} {
			ctx := WithPolicy(context.Background(), Policy{HideDeleted: hide})
			f, err := parseSenderFilter(ctx, args)
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]any{"range": "all time"}
			f.stamp(out)
			if h := f.hint(gate{src: groupSource, live: liveCond(ctx)}); f.set() || h != "" ||
				f.sql != "" || f.having != "" || f.binds != nil || len(out) != 1 {
				t.Errorf("%v: %+v, hint %q, answer %v", args, f, h, out)
			}
		}
	}
}

// An optimizer hint that names no index is ignored without an error.
func TestChatIndexNames(t *testing.T) {
	t.Parallel()
	d := testdb.New(t, testdb.Logger)
	for _, src := range []*msgSource{groupSource, newPrivateSource(0)} {
		for what, want := range map[string]string{"chat_date": "chat_id,date,", "chat_sender": "chat_id,sender"} {
			var cols sql.NullString
			if err := d.QueryRow("SELECT GROUP_CONCAT(column_name ORDER BY seq_in_index) "+
				"FROM information_schema.statistics WHERE table_schema = DATABASE() "+
				"AND table_name = ? AND index_name = ?", src.table, src.chatIndex(what)).Scan(&cols); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(cols.String, want) {
				t.Errorf("%s of %s is on (%s), want (%s...)", src.chatIndex(what), src.table, cols.String, want)
			}
		}
	}
}
