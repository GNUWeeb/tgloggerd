// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"fmt"
	"strings"
	"testing"
)

// Replies and reactions as statistics
// (decisions/2026-12-22-mcp-reply-stats.md): the reply_count and
// reaction_count of a message row when fields names them.

// replyStats gives the "mcp" fixture replies and reactions. Of G1's
// messages, by server id: 102, 104, 105 (deleted) and 106 answer 101,
// 106 by 101's own author; 109, a channel post, and 110 answer 103; 111
// answers 109; 112 answers the deleted 105; 113 answers 102. Two
// messages of other groups answer 101 across chats. Telegram's own
// reply_count says otherwise, and is not what is counted.
func (e *mcpEnv) replyStats() {
	e.t.Helper()
	for _, r := range [][2]int{{5002, 5001}, {5004, 5001}, {5005, 5001}, {5006, 5001},
		{5009, 5003}, {5010, 5003}, {5011, 5009}, {5012, 5005}, {5013, 5002},
		{5101, 5001}, {5201, 5001}} {
		e.lgExec("UPDATE telegram_group_messages m JOIN telegram_group_messages t ON t.id = ? "+
			"SET m.reply_to_chat_id = t.chat_id, m.reply_to_msg_id = t.message_id, "+
			"m.reply_to_id = t.id WHERE m.id = ?", r[1], r[0])
	}
	e.lgExec("UPDATE telegram_group_messages SET reply_count = 77 WHERE id IN (5001, 5008)")
	for id, js := range map[int]string{
		5001: `[{"emoji": "a", "count": 3}, {"custom_emoji_id": "5368324170671202286", "count": 2}]`,
		5003: `[{"paid": true, "count": 7}]`,
		5005: `[{"emoji": "b", "count": 9}]`,
		5006: `[]`,
		5010: `[{"emoji": "a", "count": 5}]`,
		5101: `[{"emoji": "a", "count": 50}]`,
		5201: `[{"emoji": "a", "count": 99}]`,
	} {
		e.lgExec("UPDATE telegram_group_messages SET reactions = CAST(? AS JSON) WHERE id = ?", js, id)
	}
}

// counts is each row's key by server message id, "id:value" in the
// rows' order; a row without the key is "id:-".
func counts(rows any, key string) string {
	var out []string
	list, _ := rows.([]any)
	for _, m := range list {
		j := m.(map[string]any)
		v := "-"
		if n, ok := j[key]; ok {
			v = fmt.Sprint(n)
		}
		out = append(out, fmt.Sprintf("%d:%s", int64(j["message_id"].(float64))>>20, v))
	}
	return strings.Join(out, " ")
}

// with is base and the extra arguments, a new map.
func with(base map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

// errorText is the message of an isError result, "" for an answer.
func errorText(r map[string]any) string {
	if r["isError"] != true {
		return ""
	}
	c, _ := r["content"].([]any)
	if len(c) == 0 {
		return "no content"
	}
	return fmt.Sprint(c[0].(map[string]any)["text"])
}

// reply_count and reaction_count are in a row only when fields names
// them, on every tool that returns message rows: the archived replies
// of the same chat, 0 included, and the stored reactions' sum, absent
// where none were ever received. A token that hides deleted messages
// does not count a deleted reply.
func TestMCPRowCounts(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.replyStats()
	all := map[string]any{"group_id": mcpG1, "limit": 200}
	ids := map[string]any{"group_id": mcpG1, "message_ids": []any{101 << 20, 103 << 20, 106 << 20, 107 << 20}}
	tools := []struct {
		tool, list string
		args       map[string]any
	}{
		{"telegram_search_messages", "messages", all},
		{"telegram_list_recent_messages", "messages", all},
		{"telegram_get_messages", "found", ids},
	}

	// Not named, not there, whatever else fields names.
	for _, c := range tools {
		for _, args := range []map[string]any{c.args, with(c.args, "fields", []any{"date", "sender_is_bot"})} {
			r := sc(e.call(c.tool, args))
			for _, key := range []string{"reply_count", "reaction_count"} {
				if got := counts(r[c.list], key); got == "" || strings.Count(got, ":") != strings.Count(got, ":-") {
					t.Errorf("%s %v: %s unasked: %s", c.tool, args, key, got)
				}
			}
		}
	}

	const (
		replies   = "113:0 112:0 111:0 110:0 109:1 108:0 107:0 106:0 105:1 104:0 103:2 102:1 101:4"
		reactions = "113:- 112:- 111:- 110:5 109:- 108:- 107:- 106:0 105:9 104:- 103:7 102:- 101:5"
	)
	for _, compact := range []bool{false, true} {
		for _, c := range tools[:2] {
			r := sc(e.call(c.tool, with(c.args, "compact", compact, "fields", []any{"reply_count", "reaction_count"})))
			if got := counts(r["messages"], "reply_count"); got != replies {
				t.Errorf("%s compact %v: reply_count %s\nwant %s", c.tool, compact, got, replies)
			}
			if got := counts(r["messages"], "reaction_count"); got != reactions {
				t.Errorf("%s compact %v: reaction_count %s\nwant %s", c.tool, compact, got, reactions)
			}
		}
		r := sc(e.call("telegram_get_messages", with(ids, "compact", compact, "fields", []any{"reply_count", "reaction_count"})))
		if got := counts(r["found"], "reply_count"); got != "101:4 103:2 106:0 107:0" {
			t.Errorf("get_messages: reply_count %s", got)
		}
		if got := counts(r["found"], "reaction_count"); got != "101:5 103:7 106:0 107:-" {
			t.Errorf("get_messages: reaction_count %s", got)
		}
	}
	// One of them alone.
	r := sc(e.call("telegram_search_messages", with(all, "fields", []any{"reaction_count"})))
	if got := counts(r["messages"], "reply_count"); strings.Count(got, ":-") != 13 {
		t.Errorf("reply_count with only reaction_count named: %s", got)
	}
	if got := counts(r["messages"], "reaction_count"); got != reactions {
		t.Errorf("reaction_count alone: %s", got)
	}
	// Across groups each row counts its own chat's replies.
	r = sc(e.call("telegram_search_messages", map[string]any{"limit": 200, "fields": []any{"reply_count"}}))
	if got := counts(r["messages"], "reply_count"); !strings.Contains(got, "101:4") || !strings.Contains(got, "201:0") {
		t.Errorf("every group: %s", got)
	}
	// An unknown field's error is the one from before the counts.
	if got := errorText(e.call("telegram_search_messages", with(all, "fields", []any{"replies"}))); !strings.HasPrefix(got,
		`unknown field "replies" in "fields"`) || strings.Contains(got, "reply_count") {
		t.Errorf("unknown field: %s", got)
	}

	e.setPolicy(nil, false, true)
	r = sc(e.call("telegram_search_messages", with(all, "fields", []any{"reply_count", "reaction_count"})))
	if got, want := counts(r["messages"], "reply_count"),
		"113:0 112:0 111:0 110:0 109:1 108:0 107:0 106:0 104:0 103:2 102:1 101:3"; got != want {
		t.Errorf("hide deleted: reply_count %s\nwant %s", got, want)
	}
}
