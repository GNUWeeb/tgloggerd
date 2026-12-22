// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"strconv"
	"strings"
)

// REPLIES AND REACTIONS AS STATISTICS
// (decisions/2026-12-22-mcp-reply-stats.md): telegram_top_messages, and
// the reply_count and reaction_count a message row carries when
// "fields" names them.
//
// Replies are counted from the archive: the stored messages of the
// same chat whose reply_to_id is the message's row, never the stored
// reply_count column, which is Telegram's own number and missing on
// most messages. A message only posted in a forum topic is stored
// without a reply target, so it is no reply to the topic's first
// message.
//
// Reactions are the sum of the stored totals, as Telegram last
// delivered them to the logging account (docs/design/message-types.md
// section 4.7). They understate, and the tools say so.
//
// Both go through the gate, and a reply counted for a message is held
// to its chat and, for a token that hides deleted messages, to be live
// (respelled for its alias by onAlias).

// The row keys, emitted only when "fields" names them, as botField.
const (
	replyCountField    = "reply_count"
	reactionCountField = "reaction_count"
)

// onAlias is an expression over the message table aliased m (a
// source's column, liveCond) over another alias of it.
func onAlias(expr, alias string) string {
	return strings.ReplaceAll(expr, "m.", alias+".")
}

// reactionSum is the reactions stored for m, summed: NULL when the
// archive never received any for it, 0 when all were withdrawn.
const reactionSum = "IF(m.reactions IS NULL, NULL, COALESCE((SELECT SUM(rx.n) " +
	"FROM JSON_TABLE(m.reactions, '$[*]' COLUMNS (" +
	"n BIGINT PATH '$.count' DEFAULT '0' ON EMPTY DEFAULT '0' ON ERROR)) rx), 0))"

// addCounts looks up the counts "fields" names for a page of message
// rows, in one statement, and puts them in the rows for messageRow. A
// page that does not ask runs no statement.
func (t *telegram) addCounts(ctx context.Context, src *msgSource, rows []row, o *rowOpts) error {
	replies, reactions := o.names(replyCountField), o.names(reactionCountField)
	if len(rows) == 0 || !replies && !reactions {
		return nil
	}
	cols := "m.id"
	if replies {
		cols += ", (SELECT COUNT(1) FROM " + src.table + " r " +
			"WHERE r.reply_to_id = m.id AND r.chat_id = m.chat_id" +
			onAlias(liveCond(ctx), "r") + ") AS " + replyCountField
	}
	if reactions {
		cols += ", " + reactionSum + " AS " + reactionCountField
	}
	binds := make([]any, len(rows))
	for i, r := range rows {
		binds[i] = strconv.FormatInt(r.i64("id_internal"), 10)
	}
	counts, err := execTool(ctx, t.db, "SELECT /*+ MAX_EXECUTION_TIME(5000) */ "+cols+
		" FROM "+src.table+" m WHERE m.id IN ("+placeholders(len(rows), ",")+")",
		binds, queryFailed)
	if err != nil {
		return err
	}
	byID := make(map[int64]row, len(counts))
	for _, c := range counts {
		byID[c.i64("id")] = c
	}
	for _, r := range rows {
		c := byID[r.i64("id_internal")]
		r[replyCountField], r[reactionCountField] = c[replyCountField], c[reactionCountField]
	}
	return nil
}

// ---- telegram_top_messages ----

func (t *telegram) topMessages(ctx context.Context, args map[string]any) (any, error) {
	gid, err := requireInt(args, "group_id")
	if err != nil {
		return nil, err
	}
	by, _ := stringArg(args, "by")
	key := map[string]string{"replies": replyCountField, "reactions": reactionCountField}[by]
	if key == "" {
		return nil, toolErr(`by is required and must be "replies" or "reactions"`)
	}
	limit := clampIntArg(args, "limit", 10, 1, 50)
	dr, err := parseDateRange(args, 0)
	if err != nil {
		return nil, err
	}
	o, err := parseRowOpts(args)
	if err != nil {
		return nil, err
	}
	g, err := t.msgGate(ctx, args)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"group_id": gid, "by": by, "limit": limit}
	dr.stamp(out)
	messages := []any{}
	if !g.nothing {
		if messages, err = t.ranked(ctx, g, dr, key, limit, &o, out); err != nil {
			return nil, err
		}
	}
	out["messages"] = messages
	out["count"] = len(messages)
	return out, nil
}

// ranked is the message rows of g's one chat, sent in dr, with the most
// of key (replyCountField or reactionCountField), at least one, newer
// first among equals; each carries key whatever o says. The ids are
// ranked first and the display joins run over them alone, as in
// runMessageQuery.
func (t *telegram) ranked(ctx context.Context, g gate, dr dateRange, key string, limit int,
	o *rowOpts, envelope map[string]any) ([]any, error) {
	var stmt string
	binds := append([]any{}, g.binds...)
	binds = append(binds, dr.binds...)
	if key == replyCountField {
		// r is the reply, m the message replied to. MySQL drives the
		// join from whichever is fewer: the chat's replies, or, with a
		// short date range, its messages of the range, each looked up
		// in the reply_to_id index.
		stmt = "SELECT /*+ MAX_EXECUTION_TIME(5000) */ m.id, m.message_id, COUNT(1) AS n " +
			"FROM " + g.src.table + " r " +
			"JOIN " + g.src.table + " m ON m.id = r.reply_to_id " +
			"WHERE r.chat_id = ?" + onAlias(g.live, "r") + g.sql + dr.sql +
			" GROUP BY m.id"
		binds = append([]any{g.binds[0]}, binds...)
	} else {
		stmt = "SELECT /*+ MAX_EXECUTION_TIME(5000) */ m.id, m.message_id, " + reactionSum + " AS n " +
			"FROM " + g.src.table + " m " +
			"WHERE m.reactions IS NOT NULL" + g.sql + dr.sql +
			" HAVING n > 0"
	}
	stmt += " ORDER BY n DESC, m.date DESC, m.message_id DESC LIMIT " + strconv.Itoa(limit)
	top, err := execTool(ctx, t.db, stmt, binds, queryFailed)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(top))
	for i, r := range top {
		ids[i] = r.i64("id")
	}
	rows, err := t.decorateIDs(ctx, g.src, ids, o, envelope)
	if err != nil {
		return nil, err
	}
	// Back into the ranking's order; every row has its message_id.
	byID := make(map[int64]map[string]any, len(rows))
	for _, m := range rows {
		j := m.(map[string]any)
		byID[j["message_id"].(int64)] = j
	}
	out := []any{}
	for _, r := range top {
		if j := byID[r.i64("message_id")]; j != nil {
			j[key] = r.i64("n")
			out = append(out, j)
		}
	}
	return out, nil
}

func (t *telegram) topMessagesTool() Tool {
	props := map[string]any{
		"group_id": propGroupID(),
		"by": map[string]any{
			"type": "string",
			"enum": strList("replies", "reactions"),
			"description": "What to rank by: how many replies a message got, or " +
				"how many reactions.",
		},
		"start_date": map[string]any{"description": "Only messages sent on or after this " +
			"date. YYYY-MM-DD or a unix timestamp. Omit for all time."},
		"end_date": map[string]any{"description": "Only messages sent on or before this " +
			"date; a plain YYYY-MM-DD includes that whole day (UTC). Omit for all time."},
		"limit": propLimit("1-50, default 10."),
	}
	addRowShapeProps(props)
	return Tool{
		Name:  "telegram_top_messages",
		Title: "Most replied-to or most reacted messages",
		Description: "The messages of one readable group that got the most replies " +
			"or the most reactions, highest first. Use this for \"what got the " +
			"biggest response\" or \"the most liked message this month\".\n\n" +
			"Each message is a normal message row plus its reply_count (by: " +
			"\"replies\") or reaction_count (by: \"reactions\"). Messages with " +
			"none are left out; equal counts are newest first.\n\n" +
			"start_date and end_date are about when the message was SENT, not " +
			"when it was answered or reacted to; with neither, it ranks all " +
			"time.\n\n" +
			"Replies are counted from the archive: the stored replies in the " +
			"same group. Reactions are the totals Telegram last delivered to " +
			"the archive, which is not told of every later one, so reaction " +
			"counts are often too low: say so when you quote them.\n\n" +
			"Only groups returned by telegram_list_groups can be queried; " +
			"any other yields an empty list.",
		InputSchema: objectSchema(props, "group_id", "by"),
		Handler:     t.topMessages,
	}
}
