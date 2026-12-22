// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The filters of telegram_list_group_senders (internal/mcp/
// senderfilter.go) on the /mcp fixtures: each alone and all together,
// in the board and in total_senders; what they refuse; and a call
// without them, which answers as before.

const sendersTool = "telegram_list_group_senders"

// answerText is a tool answer as the text a client reads.
func answerText(t *testing.T, r map[string]any) string {
	t.Helper()
	c, _ := r["content"].([]any)
	if len(c) != 1 {
		t.Fatalf("content: %v", r)
	}
	return c[0].(map[string]any)["text"].(string)
}

// board is a leaderboard answer as "<user id>:<messages>" sorted by
// user, "total <n>" last, after a check that the counts descend.
func board(t *testing.T, r map[string]any) string {
	t.Helper()
	p := sc(r)
	if p == nil {
		t.Fatalf("refused: %v", r)
	}
	var out []string
	last := -1.0
	for _, s := range p["senders"].([]any) {
		j := s.(map[string]any)
		n := j["messages_in_group"].(float64)
		if last >= 0 && n > last {
			t.Errorf("not in order: %v", p["senders"])
		}
		last = n
		out = append(out, fmt.Sprintf("%d:%v", int64(j["user_id"].(float64))-9300000000, n))
	}
	slices.Sort(out)
	if p["count"] != float64(len(out)) {
		t.Errorf("count %v of %d senders", p["count"], len(out))
	}
	return strings.Join(append(out, fmt.Sprint("total ", p["total_senders"])), " ")
}

func TestMCPSenderFilters(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	id := func(n int64) int64 { return n << 20 }
	for _, c := range []struct {
		filter map[string]any
		want   string
	}{
		{nil, "1:5 2:4 3:2 5:1 total 4"},
		{map[string]any{"after_message_id": id(105)}, "1:3 2:2 3:1 5:1 total 4"},
		{map[string]any{"before_message_id": id(105)}, "1:2 2:1 3:1 total 3"},
		{map[string]any{"after_message_id": id(101), "before_message_id": id(104)}, "1:1 2:1 total 2"},
		{map[string]any{"after_message_id": id(113)}, "total 0"},
		{map[string]any{"content_type": "document"}, "1:1 total 1"},
		{map[string]any{"content_type": "service"}, "2:1 total 1"},
		{map[string]any{"content_type": "rich"}, "total 0"},
		{map[string]any{"match": "kernel"}, "1:3 2:2 3:2 total 3"},
		{map[string]any{"match": "+kernel +panic"}, "1:2 2:1 total 2"},
		{map[string]any{"match": `"patch is merged"`}, "1:1 total 1"},
		{map[string]any{"match": "sched*"}, "1:2 total 1"},
		{map[string]any{"exclude_bots": true}, "1:5 2:4 5:1 total 3"},
		{map[string]any{"include_deleted": false}, "1:5 2:3 3:2 5:1 total 4"},
		{map[string]any{"include_deleted": false, "exclude_bots": true}, "1:5 2:3 5:1 total 3"},
		// With the dates: Tono's 102, 105 (deleted) and 108.
		{map[string]any{"start_date": 1794700200, "end_date": 1794700800, "exclude_bots": true},
			"1:2 2:3 5:1 total 3"},
		{map[string]any{"start_date": 1794700200, "end_date": 1794700800, "exclude_bots": true,
			"include_deleted": false, "before_message_id": id(108)}, "1:2 2:1 5:1 total 3"},
		// Together: of 102, 104 (the bot's) and 110, each left out by
		// one filter alone but 102.
		{map[string]any{"after_message_id": id(101), "before_message_id": id(113), "content_type": "text",
			"match": "kernel", "exclude_bots": true, "include_deleted": false,
			"start_date": 1794700100, "end_date": 1794700900}, "2:1 total 1"},
		// The page applies after the filters.
		{map[string]any{"exclude_bots": true, "limit": 1, "offset": 2}, "5:1 total 3"},
	} {
		args := map[string]any{"group_id": mcpG1, "include_total": true}
		for k, v := range c.filter {
			args[k] = v
		}
		r := e.call(sendersTool, args)
		if got := board(t, r); got != c.want {
			t.Errorf("%v: %s, want %s", c.filter, got, c.want)
		}
		// The filters that are set are in the answer, no other.
		p := sc(r)
		for _, k := range []string{"after_message_id", "before_message_id", "content_type", "match",
			"exclude_bots", "include_deleted"} {
			want := c.filter[k]
			if n, ok := want.(int64); ok {
				want = float64(n)
			}
			if p[k] != want {
				t.Errorf("%v: the answer's %s is %v", c.filter, k, p[k])
			}
		}
		_, dated := c.filter["start_date"]
		_, after := c.filter["after_message_id"]
		_, before := c.filter["before_message_id"]
		if got := p["range"] == "all time"; got != (!dated && !after && !before) {
			t.Errorf("%v: range %v", c.filter, p["range"])
		}
		// Without include_total the same board.
		delete(args, "include_total")
		if got, want := board(t, e.call(sendersTool, args)), c.want[:strings.Index(c.want, "total")]; got != want+"total <nil>" {
			t.Errorf("%v without include_total: %s", c.filter, got)
		}
	}

	// The defaults spelled out, and nulls, are a call without filters.
	plain := answerText(t, e.call(sendersTool, map[string]any{"group_id": mcpG1, "include_total": true}))
	if got := answerText(t, e.call(sendersTool, map[string]any{"group_id": mcpG1, "include_total": true,
		"after_message_id": nil, "before_message_id": nil, "content_type": nil, "match": nil,
		"exclude_bots": false, "include_deleted": true})); got != plain {
		t.Errorf("the defaults: %s\nwant %s", got, plain)
	}

	// A group the token does not read stays empty.
	if got := board(t, e.call(sendersTool, map[string]any{"group_id": mcpG3, "include_total": true,
		"match": "kernel", "exclude_bots": true, "include_deleted": false})); got != "total 0" {
		t.Errorf("unreadable: %s", got)
	}
}

func TestMCPSenderFilterRefusals(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	for _, c := range []struct {
		name string
		v    any
		want string
	}{
		{"after_message_id", "106954752", "after_message_id must be an integer"},
		{"after_message_id", 1.5, "after_message_id must be an integer"},
		{"before_message_id", true, "before_message_id must be an integer"},
		{"content_type", "banana", `"banana" is not a content_type; expected one of: text,photo,`},
		{"content_type", "text,photo", `"text,photo" is not a content_type`},
		{"content_type", []any{"photo"}, "content_type must be a non-empty string"},
		{"match", "", "match must be a non-empty string"},
		{"match", 7, "match must be a non-empty string"},
		{"match", strings.Repeat("k", 513), "match is too long (max 512)"},
		{"match", "ab*", `wildcard "ab*" is too short for "match"`},
		{"match", "a b c d e f g h i j k", `a "match" value takes at most 10 terms`},
		{"match", "+", "query failed: the match value is not valid full-text search syntax"},
		{"exclude_bots", "yes", "exclude_bots must be true or false"},
		{"include_deleted", 0, "include_deleted must be true or false"},
	} {
		r := e.call(sendersTool, map[string]any{"group_id": mcpG1, c.name: c.v})
		if text := answerText(t, r); r["isError"] != true || !strings.HasPrefix(text, c.want) {
			t.Errorf("%s %v: %v %s\nwant %s", c.name, c.v, r["isError"], text, c.want)
		}
	}
	for _, before := range []int64{101, 100} {
		r := e.call(sendersTool, map[string]any{"group_id": mcpG1, "after_message_id": 101,
			"before_message_id": before})
		if text := answerText(t, r); r["isError"] != true ||
			text != "after_message_id must be below before_message_id" {
			t.Errorf("after 101, before %d: %s", before, text)
		}
	}
}

// A token that hides deleted messages has them left out whatever
// include_deleted says.
func TestMCPSenderFiltersHideDeleted(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.setPolicy(nil, false, true)
	ask := func(more map[string]any) map[string]any {
		args := map[string]any{"group_id": mcpG1, "include_total": true}
		for k, v := range more {
			args[k] = v
		}
		return e.call(sendersTool, args)
	}
	plain := ask(nil)
	if got := board(t, plain); got != "1:5 2:3 3:2 5:1 total 4" {
		t.Errorf("without filters: %s", got)
	}
	if got, want := answerText(t, ask(map[string]any{"include_deleted": true})), answerText(t, plain); got != want {
		t.Errorf("include_deleted: true: %s\nwant %s", got, want)
	}
	if got := board(t, ask(map[string]any{"include_deleted": false, "exclude_bots": true})); got != "1:5 2:3 5:1 total 3" {
		t.Errorf("include_deleted: false: %s", got)
	}
	if got := board(t, ask(map[string]any{"match": "oops", "include_deleted": true})); got != "total 0" {
		t.Errorf("the deleted message's text: %s", got)
	}
}

// The filters over a private chat in scope, whose sender is an
// expression rather than a column once the logging account is known.
func TestMCPSenderFiltersPrivate(t *testing.T) {
	t.Parallel()
	e := newMCPEnvSelf(t, mcpSelf)
	e.privateChat()
	e.lgExec("UPDATE telegram_private_messages SET deleted_at = '2026-11-15 12:00:00' WHERE id = 9002")
	for _, c := range []struct {
		filter map[string]any
		want   string
	}{
		{nil, "1:1 2:1 total 2"},
		{map[string]any{"after_message_id": 1 << 20}, "1:1 total 1"},
		{map[string]any{"before_message_id": 2 << 20}, "2:1 total 1"},
		{map[string]any{"content_type": "text", "match": "scheduler"}, "1:1 2:1 total 2"},
		{map[string]any{"match": "today"}, "1:1 total 1"},
		{map[string]any{"include_deleted": false}, "2:1 total 1"},
		{map[string]any{"exclude_bots": true}, "1:1 2:1 total 2"},
	} {
		args := map[string]any{"group_id": mcpTono, "include_total": true}
		for k, v := range c.filter {
			args[k] = v
		}
		if got := board(t, e.call(sendersTool, args)); got != c.want {
			t.Errorf("%v: %s, want %s", c.filter, got, c.want)
		}
	}
	e.lgExec("UPDATE telegram_users SET type = 'bot' WHERE id = ?", mcpTono)
	if got := board(t, e.call(sendersTool, map[string]any{"group_id": mcpTono, "include_total": true,
		"exclude_bots": true})); got != "1:1 total 1" {
		t.Errorf("a chat with a bot: %s", got)
	}
}
