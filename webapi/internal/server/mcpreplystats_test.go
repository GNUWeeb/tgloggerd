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
// reaction_count of a message row when fields names them,
// telegram_top_messages and telegram_reply_pairs.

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

// pairs is a reply_pairs answer as "from>to:replies" in its order, the
// users by the last digits of their ids.
func pairs(r map[string]any) string {
	var out []string
	list, _ := sc(r)["pairs"].([]any)
	for _, p := range list {
		j := p.(map[string]any)
		id := func(side string) int64 {
			return int64(j[side].(map[string]any)["user_id"].(float64)) - 9300000000
		}
		out = append(out, fmt.Sprintf("%d>%d:%v", id("from"), id("to"), j["replies"]))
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

// telegram_top_messages ranks a group's messages by the archived
// replies or the stored reactions, at least one, newer first among
// equals, in a range of when they were sent.
func TestMCPTopMessages(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	e.replyStats()
	const tool = "telegram_top_messages"
	replies := map[string]any{"group_id": mcpG1, "by": "replies"}
	reactions := map[string]any{"group_id": mcpG1, "by": "reactions"}
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"replies", replies, "101:4 103:2 109:1 105:1 102:1"},
		{"reactions", reactions, "105:9 103:7 110:5 101:5"},
		{"limit", with(replies, "limit", 2), "101:4 103:2"},
		{"limit clamped", with(replies, "limit", 0), "101:4"},
		{"start_date", with(replies, "start_date", 1794700300), "103:2 109:1 105:1"},
		{"end_date", with(reactions, "end_date", 1794700300), "103:7 101:5"},
		{"both", with(replies, "start_date", 1794700200, "end_date", 1794700500), "103:2 105:1 102:1"},
		{"a whole end day", with(reactions, "end_date", "2026-11-14"), "105:9 103:7 101:5"},
		{"null dates", with(replies, "start_date", nil, "end_date", nil), "101:4 103:2 109:1 105:1 102:1"},
		{"another group", with(reactions, "group_id", mcpG2), "201:50"},
		{"no replies", with(replies, "group_id", mcpG2), ""},
	} {
		r := sc(e.call(tool, c.args))
		key := map[any]string{"replies": "reply_count", "reactions": "reaction_count"}[c.args["by"]]
		if got := counts(r["messages"], key); got != c.want {
			t.Errorf("%s: %s, want %s\n%v", c.name, got, c.want, r)
		}
		if r["by"] != c.args["by"] || fmt.Sprint(r["count"]) != fmt.Sprint(len(strings.Fields(c.want))) {
			t.Errorf("%s: envelope %v", c.name, r)
		}
	}

	// The envelope: the range used, or "all time", and the limit.
	r := sc(e.call(tool, replies))
	if r["group_id"] != float64(mcpG1) || r["range"] != "all time" || r["limit"] != float64(10) ||
		r["start_date"] != nil || r["group_title"] != nil {
		t.Errorf("envelope %v", r)
	}
	r = sc(e.call(tool, with(replies, "start_date", "2026-11-14", "end_date", "2026-11-14", "limit", 500)))
	if r["range"] != nil || r["start_date"] != float64(1794614400) || r["end_date"] != float64(1794700799) ||
		r["limit"] != float64(50) {
		t.Errorf("envelope with a range %v", r)
	}

	// The rows are telegram_get_messages', plus the count ranked by.
	full := sc(e.call("telegram_get_messages", map[string]any{"group_id": mcpG1,
		"message_ids": []any{103 << 20}}))["found"].([]any)[0].(map[string]any)
	row := sc(e.call(tool, replies))["messages"].([]any)[1].(map[string]any)
	if fmt.Sprint(row) != fmt.Sprint(with(full, "reply_count", 2)) {
		t.Errorf("row %v\nwant %v and reply_count", row, full)
	}
	// And take the same shape arguments; the count is always there,
	// the other one only when named.
	shaped := with(reactions, "limit", 1, "fields", []any{"text"}, "truncate_text", 4)
	if got := fmt.Sprint(sc(e.call(tool, shaped))["messages"]); got !=
		"[map[message_id:1.1010048e+08 reaction_count:9 text:oops text_truncated:true]]" {
		t.Errorf("shaped: %s", got)
	}
	r = sc(e.call(tool, with(reactions, "fields", []any{"reply_count"})))
	if got := counts(r["messages"], "reply_count"); got != "105:1 103:2 110:0 101:4" {
		t.Errorf("reply_count by reactions: %s", got)
	}
	if got := counts(r["messages"], "reaction_count"); got != "105:9 103:7 110:5 101:5" {
		t.Errorf("reaction_count with other fields: %s", got)
	}
	r = sc(e.call(tool, with(replies, "compact", true, "include_media", false)))
	row = r["messages"].([]any)[1].(map[string]any)
	if r["group_title"] != "Kernel Hackers ID" || row["group_id"] != nil || row["media"] != nil ||
		row["is_deleted"] != nil || row["reply_count"] != float64(2) {
		t.Errorf("compact: %v", r)
	}

	// The read record counts the messages.
	recs := readRows(t, e, rl)
	if !strings.HasSuffix(recs[0], "|"+tool+"|[-1002000000001]|5|ok") {
		t.Errorf("record %q", recs[0])
	}
}

// telegram_reply_pairs counts who answers whom, one pair per
// direction, by when the reply was sent.
func TestMCPReplyPairs(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	e.replyStats()
	const tool = "telegram_reply_pairs"
	g1 := map[string]any{"group_id": mcpG1}
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"all", g1, "2>1:3 1>2:2 3>1:1"},
		{"self", with(g1, "include_self", true), "2>1:3 1>2:2 1>1:1 3>1:1"},
		{"not self", with(g1, "include_self", false, "user_id", nil), "2>1:3 1>2:2 3>1:1"},
		{"a user on both sides", with(g1, "user_id", 9300000002), "2>1:3 1>2:2"},
		{"a bot", with(g1, "user_id", 9300000003), "3>1:1"},
		{"a user and self", with(g1, "user_id", 9300000001, "include_self", true), "2>1:3 1>2:2 1>1:1 3>1:1"},
		{"a user without pairs", with(g1, "user_id", 9300000005), ""},
		{"limit", with(g1, "limit", 1), "2>1:3"},
		{"start_date", with(g1, "start_date", 1794700500), "1>2:2 2>1:2"},
		{"end_date", with(g1, "end_date", 1794700500), "2>1:2 3>1:1"},
		{"both", with(g1, "start_date", 1794700300, "end_date", 1794701000), "2>1:2 3>1:1"},
		{"a whole end day", with(g1, "end_date", "2026-11-14"), "2>1:2 3>1:1"},
		{"another group", map[string]any{"group_id": mcpG2, "include_self": true}, ""},
	} {
		r := e.call(tool, c.args)
		if got := pairs(r); got != c.want {
			t.Errorf("%s: %s, want %s\n%v", c.name, got, c.want, r)
		}
		if fmt.Sprint(sc(r)["count"]) != fmt.Sprint(len(strings.Fields(c.want))) {
			t.Errorf("%s: count %v", c.name, sc(r)["count"])
		}
	}

	r := sc(e.call(tool, g1))
	if r["group_id"] != float64(mcpG1) || r["range"] != "all time" || r["limit"] != float64(50) {
		t.Errorf("envelope %v", r)
	}
	if got := fmt.Sprint(r["pairs"].([]any)[2]); got != "map[from:map[first_name:CI Bot is_bot:true "+
		"last_name: user_id:9.300000003e+09 username:gw_ci_bot] replies:1 "+
		"to:map[first_name:Rina is_bot:false last_name:Hartono user_id:9.300000001e+09 username:rina_h]]" {
		t.Errorf("a pair %s", got)
	}
	r = sc(e.call(tool, with(g1, "start_date", "2026-11-14", "end_date", 1794700500, "limit", 999)))
	if r["range"] != nil || r["start_date"] != float64(1794614400) || r["end_date"] != float64(1794700500) ||
		r["limit"] != float64(200) {
		t.Errorf("envelope with a range %v", r)
	}
	// A name that may be an address-book label is left out, as in the
	// leaderboard.
	e.lgExec("UPDATE telegram_users SET own_name_known = 0 WHERE id = 9300000001")
	r = sc(e.call(tool, g1))
	if to := r["pairs"].([]any)[2].(map[string]any)["to"].(map[string]any); to["first_name"] != "" ||
		to["last_name"] != "" || to["username"] != "rina_h" {
		t.Errorf("a label as the name: %v", to)
	}

	recs := readRows(t, e, rl)
	if !strings.HasSuffix(recs[0], "|"+tool+"|[-1002000000001]|3|ok") {
		t.Errorf("record %q", recs[0])
	}
}

// Wrong or missing arguments of the two tools are errors that say what
// to pass.
func TestMCPReplyStatsRefusals(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	const top, prs = "telegram_top_messages", "telegram_reply_pairs"
	ok := map[string]any{"group_id": mcpG1, "by": "replies"}
	noGroup := "group_id is required and must be an integer"
	noBy := `by is required and must be "replies" or "reactions"`
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{top, map[string]any{"by": "replies"}, noGroup},
		{top, with(ok, "group_id", "-1002000000001"), noGroup},
		{top, map[string]any{"group_id": mcpG1}, noBy},
		{top, with(ok, "by", "views"), noBy},
		{top, with(ok, "by", 1), noBy},
		{top, with(ok, "start_date", 1794700300, "end_date", 1794700200), "start_date is after end_date"},
		{top, with(ok, "fields", "text"), `"fields" must be an array of strings`},
		{prs, map[string]any{}, noGroup},
		{prs, with(ok, "group_id", -1.5), noGroup},
		{prs, with(ok, "user_id", "tono"), "user_id must be an integer"},
		{prs, with(ok, "include_self", "yes"), "include_self must be a boolean"},
		{prs, with(ok, "start_date", 1794700300, "end_date", 1794700200), "start_date is after end_date"},
	} {
		if got := errorText(e.call(c.tool, c.args)); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.tool, c.args, got, c.want)
		}
	}
	for _, tool := range []string{top, prs} {
		if got := errorText(e.call(tool, with(ok, "end_date", "banana"))); !strings.Contains(got, "banana") {
			t.Errorf("%s: a bad date: %q", tool, got)
		}
	}
}

// A token that hides deleted messages: neither a deleted message nor a
// deleted reply is ranked, counted or paired.
func TestMCPReplyStatsHideDeleted(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.replyStats()
	e.setPolicy(nil, false, true)
	g1 := map[string]any{"group_id": mcpG1}
	r := sc(e.call("telegram_top_messages", with(g1, "by", "replies")))
	if got := counts(r["messages"], "reply_count"); got != "101:3 103:2 109:1 102:1" {
		t.Errorf("by replies: %s", got)
	}
	r = sc(e.call("telegram_top_messages", with(g1, "by", "reactions", "fields", []any{"reply_count"})))
	if got := counts(r["messages"], "reaction_count"); got != "103:7 110:5 101:5" {
		t.Errorf("by reactions: %s", got)
	}
	if got := counts(r["messages"], "reply_count"); got != "103:2 110:0 101:3" {
		t.Errorf("reply_count by reactions: %s", got)
	}
	if got := pairs(e.call("telegram_reply_pairs", with(g1, "include_self", true))); got != "2>1:2 1>1:1 1>2:1 3>1:1" {
		t.Errorf("pairs: %s", got)
	}
}

// A group the token cannot read answers as one without messages, byte
// for byte but for its id: not exposed, unknown, or outside the scope.
func TestMCPReplyStatsUnreadable(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.replyStats()
	const empty = int64(-1002000000009)
	e.lgExec("INSERT INTO telegram_groups (id, type, title, description, msg_count, created_at, "+
		"updated_at) VALUES (?, 'supergroup', 'Empty', '', 0, '2026-01-01 00:00:00', "+
		"'2026-01-01 00:00:00')", empty)
	e.lgExec("INSERT INTO telegram_public_groups (group_id, note, added_by, created_at) "+
		"VALUES (?, '', 1, '2026-01-03 00:00:00')", empty)
	answer := func(tool string, g int64, args map[string]any) string {
		t.Helper()
		a := e.rpc(1, "tools/call", map[string]any{"name": tool, "arguments": with(args, "group_id", g)})
		return strings.ReplaceAll(a, fmt.Sprint(g), "ID")
	}
	check := func(when string, g int64) {
		t.Helper()
		for _, c := range []struct {
			tool string
			args map[string]any
		}{
			{"telegram_top_messages", map[string]any{"by": "replies"}},
			{"telegram_top_messages", map[string]any{"by": "reactions", "compact": true}},
			{"telegram_reply_pairs", map[string]any{"include_self": true, "start_date": 0}},
		} {
			got, want := answer(c.tool, g, c.args), answer(c.tool, empty, c.args)
			if got != want || !strings.Contains(got, `"count":0`) || !strings.Contains(got, `"isError":false`) {
				t.Errorf("%s: %s %v answers %s\nan empty group %s", when, c.tool, c.args, got, want)
			}
		}
	}
	check("not exposed", mcpG3)
	check("unknown", -1002999999999)
	e.setScope("group", empty, "group", mcpG2)
	check("outside the scope", mcpG1)
}

// A private chat in the token's scope, named by its id, is ranked and
// paired as a group is, the logging account's messages under its own
// id; one outside the scope answers as empty.
func TestMCPReplyStatsPrivate(t *testing.T) {
	t.Parallel()
	setup := func(self int64) *mcpEnv {
		e := newMCPEnvSelf(t, self)
		e.privateChat()
		e.lgExec("UPDATE telegram_private_messages SET reply_to_chat_id = chat_id, " +
			"reply_to_msg_id = 1 << 20, reply_to_id = 9001 WHERE id = 9002")
		e.lgExec(`UPDATE telegram_private_messages SET reactions = '[{"emoji": "a", "count": 1}]' ` +
			"WHERE id = 9002")
		return e
	}
	e := setup(mcpSelf)
	chat := map[string]any{"group_id": mcpTono}
	probe := func(e *mcpEnv, when, replies, reactions, prs string) {
		t.Helper()
		r := sc(e.call("telegram_top_messages", with(chat, "by", "replies")))
		if got := counts(r["messages"], "reply_count"); got != replies {
			t.Errorf("%s: by replies %q, want %q", when, got, replies)
		}
		r = sc(e.call("telegram_top_messages", with(chat, "by", "reactions")))
		if got := counts(r["messages"], "reaction_count"); got != reactions {
			t.Errorf("%s: by reactions %q, want %q", when, got, reactions)
		}
		if got := pairs(e.call("telegram_reply_pairs", chat)); got != prs {
			t.Errorf("%s: pairs %q, want %q", when, got, prs)
		}
	}
	probe(e, "in scope", "1:1", "2:1", "1>2:1")
	r := sc(e.call("telegram_search_messages", with(chat, "fields", []any{"reply_count", "reaction_count"})))
	if got := counts(r["messages"], "reply_count") + " " + counts(r["messages"], "reaction_count"); got != "2:0 1:1 2:1 1:-" {
		t.Errorf("row fields: %s", got)
	}
	if got := pairs(e.call("telegram_reply_pairs", with(chat, "user_id", mcpSelf))); got != "1>2:1" {
		t.Errorf("the logging account's pairs: %s", got)
	}
	e.lgExec("UPDATE telegram_private_messages SET deleted_at = '2026-11-15 12:00:00' WHERE id = 9002")
	e.setPolicy(nil, false, true)
	probe(e, "hide deleted", "", "", "")
	e.setPolicy(nil, false, false)
	e.setScope("group", mcpG1)
	probe(e, "outside the scope", "", "", "")

	// Before the daemon has said which account it is, its messages have
	// no sender, so no pair.
	probe(setup(0), "account unknown", "1:1", "2:1", "")
}

// A token with an allowlist sees and calls the two tools only when it
// names them.
func TestMCPReplyStatsPolicy(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.setPolicy([]string{"telegram_top_messages"}, false, false)
	if got := fmt.Sprint(e.listedTools()); got != "[telegram_top_messages]" {
		t.Errorf("tools/list %s", got)
	}
	if n := e.count("telegram_top_messages", map[string]any{"group_id": mcpG1, "by": "replies"}); n != float64(0) {
		t.Errorf("the allowed one: %v", n)
	}
	call := func(tool string) string {
		return e.rpc(1, "tools/call", map[string]any{"name": tool, "arguments": map[string]any{"group_id": mcpG1}})
	}
	if got, want := call("telegram_reply_pairs"),
		strings.Replace(call("telegram_no_such_tool"), "telegram_no_such_tool", "telegram_reply_pairs", 1); got != want ||
		!strings.Contains(got, "Unknown tool: telegram_reply_pairs") {
		t.Errorf("the other: %s, want %s", got, want)
	}
}
