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
// (decisions/2026-12-22-mcp-reply-stats.md): the reply_count and
// reaction_count a message row carries when "fields" names them.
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
// The rows went through the gate; a reply counted for one is held to
// its chat and, for a token that hides deleted messages, to be live.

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
