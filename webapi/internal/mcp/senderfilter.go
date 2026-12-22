// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"tgloggerd/webapi/internal/logdb"
)

// The filters of telegram_list_group_senders beside its dates: which of
// the chat's messages the leaderboard counts
// (decisions/2026-12-22-mcp-sender-filters.md).

// contentKinds are the kinds of message the archive stores. The filter
// tree's content_type field names only the first ten, the kinds there
// were when its error message was fixed.
var contentKinds = strings.Split(logdb.MessageTypes, ",")

// senderFilter is a leaderboard call's filters. The zero one, of a call
// without them, adds nothing to the statements or to the answer.
type senderFilter struct {
	sql   string // conditions on m, each beginning " AND "
	binds []any
	// having keeps a sender (the group's uid) out of the board. It is
	// a condition on the groups rather than on the messages: a
	// sender's account is then looked up once and not per message.
	having string
	// echo is what the answer repeats of the filters that are set.
	echo map[string]any
}

func (f *senderFilter) set() bool { return len(f.echo) > 0 }

// stamp repeats the filters in the answer. Bounded by message ids, it is
// not of "all time", which an answer without dates says.
func (f *senderFilter) stamp(out map[string]any) {
	maps.Copy(out, f.echo)
	if has(f.echo, "after_message_id") || has(f.echo, "before_message_id") {
		delete(out, "range")
	}
}

// hint is the optimizer hint of a filtered statement, ending with a
// space, "" when no filter is set. A statement that reads the rows for a
// filter, or for the deletion the gate hides, is kept from the (chat_id,
// sender) index: in its order, one sender after another, the rows lie
// scattered over the whole table, while the chat's other indexes give
// them about in the order they are stored.
func (f *senderFilter) hint(g gate) string {
	if !f.set() || f.sql == "" && g.live == "" {
		return ""
	}
	return "/*+ NO_INDEX(m " + g.src.chatIndex("chat_sender") + ") */ "
}

// countStmt counts the senders the filtered leaderboard has: the
// groups of its inner statement, with the same conditions and binds.
// Where only bots are left out and no date is given, the index is named
// for the reason telegram_get_group names it.
func (f *senderFilter) countStmt(g gate, dr *dateRange) string {
	hint := f.hint(g)
	if hint == "" && dr.sql == "" {
		hint = "/*+ INDEX(m " + g.src.chatIndex("chat_sender") + ") */ "
	}
	return "SELECT /*+ MAX_EXECUTION_TIME(5000) */ COUNT(1) AS n FROM (" +
		"SELECT " + hint + g.src.sender + " AS uid " +
		"FROM " + g.src.table + " m " +
		"WHERE m.chat_id = ? " +
		"  AND " + g.src.sender + " IS NOT NULL" +
		g.sql + dr.sql + f.sql +
		" GROUP BY " + g.src.sender + f.having + ") s"
}

func (f *senderFilter) add(name string, echo any, cond string, binds ...any) {
	f.sql += cond
	f.binds = append(f.binds, binds...)
	if f.echo == nil {
		f.echo = map[string]any{}
	}
	f.echo[name] = echo
}

// parseSenderFilter reads the filters. A token that does not see
// deleted messages has their condition in the gate already (gate.live),
// which include_deleted cannot lift.
func parseSenderFilter(ctx context.Context, args map[string]any) (senderFilter, error) {
	var f senderFilter
	after, err := optionalInt(args, "after_message_id")
	if err != nil {
		return f, err
	}
	before, err := optionalInt(args, "before_message_id")
	if err != nil {
		return f, err
	}
	if after != nil && before != nil && *after >= *before {
		return f, toolErr("after_message_id must be below before_message_id")
	}
	if after != nil {
		f.add("after_message_id", *after, " AND m.message_id > ?", strconv.FormatInt(*after, 10))
	}
	if before != nil {
		f.add("before_message_id", *before, " AND m.message_id < ?", strconv.FormatInt(*before, 10))
	}
	kind, err := optionalString(args, "content_type")
	if err != nil {
		return f, err
	}
	if kind != "" {
		if !slices.Contains(contentKinds, kind) {
			return f, toolErr(`"` + kind + `" is not a content_type; expected one of: ` +
				logdb.MessageTypes)
		}
		f.add("content_type", kind, " AND m.content_type = ?", kind)
	}
	match, err := optionalString(args, "match")
	if err != nil {
		return f, err
	}
	if match != "" {
		if err := checkMatch(match); err != nil {
			return f, err
		}
		f.add("match", match, " AND MATCH(m.text) AGAINST(? IN BOOLEAN MODE)", match)
	}
	if deleted, err := optionalBool(args, "include_deleted", true); err != nil {
		return f, err
	} else if !deleted {
		cond := " AND m.deleted_at IS NULL"
		if liveCond(ctx) != "" {
			cond = ""
		}
		f.add("include_deleted", false, cond)
	}
	if noBots, err := optionalBool(args, "exclude_bots", false); err != nil {
		return f, err
	} else if noBots {
		f.add("exclude_bots", true, "")
		f.having = " HAVING NOT EXISTS(SELECT 1 FROM telegram_users bu " +
			"WHERE bu.id = uid AND bu.type = 'bot')"
	}
	return f, nil
}
