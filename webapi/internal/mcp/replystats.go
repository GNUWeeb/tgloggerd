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
// (decisions/2026-12-22-mcp-reply-stats.md): telegram_top_messages,
// telegram_reply_pairs, and the reply_count and reaction_count a
// message row carries when "fields" names them.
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
// Both go through the gate, and a second message joined to the gated
// one (the reply, or the message replied to) is held to the same chat
// and, for a token that hides deleted messages, to be live (respelled
// for its alias by onAlias).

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

// ---- telegram_reply_pairs ----

func (t *telegram) replyPairs(ctx context.Context, args map[string]any) (any, error) {
	gid, err := requireInt(args, "group_id")
	if err != nil {
		return nil, err
	}
	var uid int64
	oneUser := false
	if v, ok := args["user_id"]; ok && v != nil {
		if uid, oneUser = intValue(v); !oneUser {
			return nil, toolErr("user_id must be an integer")
		}
	}
	self := false
	if v, ok := args["include_self"]; ok && v != nil {
		if self, ok = v.(bool); !ok {
			return nil, toolErr("include_self must be a boolean")
		}
	}
	limit := clampLimit(args)
	dr, err := parseDateRange(args, 0)
	if err != nil {
		return nil, err
	}
	g, err := t.msgGate(ctx, args)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"group_id": gid, "limit": limit}
	dr.stamp(out)
	pairs := []any{}
	if !g.nothing {
		// m is the reply, which the gate and the range are about, t the
		// message replied to. Paired first, named second: the joins run
		// over at most limit pairs.
		from, to := g.src.sender, onAlias(g.src.sender, "t")
		where := g.sql + dr.sql +
			" AND t.chat_id = ?" + onAlias(g.live, "t") +
			" AND " + from + " IS NOT NULL AND " + to + " IS NOT NULL"
		binds := append([]any{}, g.binds...)
		binds = append(binds, dr.binds...)
		binds = append(binds, g.binds[0])
		if !self {
			where += " AND " + from + " <> " + to
		}
		if oneUser {
			where += " AND (" + from + " = ? OR " + to + " = ?)"
			binds = append(binds, uid, uid)
		}
		inner := "SELECT " + from + " AS from_id, " + to + " AS to_id, COUNT(1) AS n " +
			"FROM " + g.src.table + " m " +
			"JOIN " + g.src.table + " t ON t.id = m.reply_to_id " +
			"WHERE 1=1" + where +
			" GROUP BY from_id, to_id " +
			"ORDER BY n DESC, from_id, to_id LIMIT " + strconv.Itoa(limit)
		stmt := "SELECT /*+ MAX_EXECUTION_TIME(5000) */ p.n, " +
			pairUserCols("from", "p.from_id", "fu") + ", " + pairUserCols("to", "p.to_id", "tu") + " " +
			"FROM (" + inner + ") p " +
			"LEFT JOIN telegram_users fu ON fu.id = p.from_id " +
			"LEFT JOIN telegram_users tu ON tu.id = p.to_id " +
			"ORDER BY p.n DESC, p.from_id, p.to_id"
		rows, err := execTool(ctx, t.db, stmt, binds, queryFailed)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			pairs = append(pairs, map[string]any{
				"from":    pairUser(r, "from"),
				"to":      pairUser(r, "to"),
				"replies": r.i64("n"),
			})
		}
	}
	out["pairs"] = pairs
	out["count"] = len(pairs)
	return out, nil
}

// pairUserCols are the columns of one side of a pair, named with the
// side's prefix: the user id in idCol and the users row joined as
// alias, with the name as ownName gives it.
func pairUserCols(side, idCol, alias string) string {
	return idCol + " AS " + side + "_user_id, " +
		ownName(alias, "first_name") + " AS " + side + "_first_name, " +
		ownName(alias, "last_name") + " AS " + side + "_last_name, " +
		alias + ".type AS " + side + "_type, " +
		usernameSubq(idCol) + " AS " + side + "_username"
}

func pairUser(r row, side string) map[string]any {
	return map[string]any{
		"user_id":    r.i64(side + "_user_id"),
		"first_name": r.str(side + "_first_name"),
		"last_name":  r.str(side + "_last_name"),
		"username":   r.str(side + "_username"),
		"is_bot":     r.str(side+"_type") == "bot",
	}
}

func (t *telegram) replyPairsTool() Tool {
	return Tool{
		Name:  "telegram_reply_pairs",
		Title: "Who replies to whom in a group",
		Description: "Who replies to whom in one readable group: pairs of users " +
			"with how many of `from`'s messages reply to a message of `to`, " +
			"most first. Use this for \"who talks to whom\" or, with user_id, " +
			"\"who does this person answer, and who answers them\". A and B " +
			"answering each other are two pairs, one per direction.\n\n" +
			"start_date and end_date are about when the REPLY was sent; with " +
			"neither, it counts all time.\n\n" +
			"Only replies made with Telegram's reply function count, within " +
			"the group. Replies by or to a channel post or an anonymous admin " +
			"are left out, as no user sent it.\n\n" +
			"Only groups returned by telegram_list_groups can be queried; " +
			"any other yields an empty list.",
		InputSchema: objectSchema(map[string]any{
			"group_id": propGroupID(),
			"start_date": map[string]any{"description": "Only replies sent on or after this " +
				"date. YYYY-MM-DD or a unix timestamp. Omit for all time."},
			"end_date": map[string]any{"description": "Only replies sent on or before this " +
				"date; a plain YYYY-MM-DD includes that whole day (UTC). Omit for all time."},
			"user_id": map[string]any{
				"type": "integer",
				"description": "Only pairs this user is in, on either side. Resolve a " +
					"username with telegram_get_users first.",
			},
			"include_self": map[string]any{
				"type":        "boolean",
				"description": "Default false. Set true to include replies to one's own messages.",
			},
			"limit": propLimit("How many pairs. 1-200, default 50."),
		}, "group_id"),
		Handler: t.replyPairs,
	}
}
