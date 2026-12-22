// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"fmt"
	"testing"
)

// include_freshness (decisions/2026-12-22-mcp-answer-freshness.md), on
// the /mcp fixtures: G1 and G2 are exposed, G3 is not.

// freshTools is the tools that take include_freshness: a call of each,
// and the key of the group's newest date in its answer.
func freshTools() []struct {
	tool, key string
	args      map[string]any
} {
	return []struct {
		tool, key string
		args      map[string]any
	}{
		{"telegram_search_messages", "last_message_date", map[string]any{"limit": 2}},
		{"telegram_list_group_senders", "last_message_date", map[string]any{"include_total": true}},
		{"telegram_count_user_messages", "group_last_message_date", map[string]any{"user_id": 9300000002}},
		{"telegram_message_activity", "last_message_date", map[string]any{"bucket": "day", "end_date": 1794702000}},
		{"telegram_top_messages", "last_message_date", map[string]any{"by": "replies"}},
		{"telegram_reply_pairs", "last_message_date", map[string]any{}},
	}
}

// Each answer gains the two keys and nothing else changes; without the
// argument, or with false, it is as before.
func TestMCPFreshness(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	const empty = int64(-1002000000009)
	e.lgExec("INSERT INTO telegram_groups (id, type, title, description, msg_count, created_at, "+
		"updated_at) VALUES (?, 'supergroup', 'Empty', '', 0, '2026-01-01 00:00:00', "+
		"'2026-01-01 00:00:00')", empty)
	e.lgExec("INSERT INTO telegram_public_groups (group_id, note, added_by, created_at) "+
		"VALUES (?, '', 1, '2026-01-03 00:00:00')", empty)

	// check calls every tool for chat g: want is the newest date, 0 for
	// none.
	check := func(when string, g int64, readable bool, want int64) {
		t.Helper()
		for _, c := range freshTools() {
			args := withArg(c.args, "group_id", g)
			plain := e.call(c.tool, args)
			if got := answerText(t, e.call(c.tool, withArg(args, "include_freshness", false))); got != answerText(t, plain) {
				t.Errorf("%s: %s: false is not as without: %s", when, c.tool, got)
			}
			fresh := sc(e.call(c.tool, withArg(args, "include_freshness", true)))
			if fresh["group_readable"] != readable {
				t.Errorf("%s: %s: group_readable %v", when, c.tool, fresh["group_readable"])
			}
			if d, ok := fresh[c.key]; ok != (want != 0) || ok && d != float64(want) {
				t.Errorf("%s: %s: %s %v, want %d", when, c.tool, c.key, d, want)
			}
			delete(fresh, "group_readable")
			delete(fresh, c.key)
			if p := sc(plain); fmt.Sprint(fresh) != fmt.Sprint(p) || p["group_readable"] != nil || p[c.key] != nil {
				t.Errorf("%s: %s: the rest of the answer differs:\n got %v\nwant %v", when, c.tool, fresh, p)
			}
		}
	}
	check("G1", mcpG1, true, 1794701300)
	check("no message", empty, true, 0)
	// Not exposed, and not a group at all: no way to tell which.
	check("not exposed", mcpG3, false, 0)
	check("unknown", -1002999999999, false, 0)

	// The user's own last date keeps its name beside the group's.
	r := sc(e.call("telegram_count_user_messages", map[string]any{"group_id": mcpG1,
		"user_id": 9300000002, "include_freshness": true}))
	if r["last_message_date"] == nil || r["last_message_date"] == r["group_last_message_date"] {
		t.Errorf("count: the user's date %v, the group's %v", r["last_message_date"], r["group_last_message_date"])
	}

	// The newest message deleted: a token that hides deleted messages
	// gets the newest live one's date.
	e.lgExec("UPDATE telegram_group_messages SET deleted_at = '2026-11-15 12:00:00' WHERE id = 5013")
	check("deleted newest", mcpG1, true, 1794701300)
	e.setPolicy(nil, false, true)
	check("hide deleted", mcpG1, true, 1794701200)
	e.setPolicy(nil, false, false)

	// Outside the scope is not readable either; a private chat in it is.
	e.setScope("group", mcpG2)
	check("outside the scope", mcpG1, false, 0)
	e.privateChat()
	check("private chat", mcpTono, true, 1794700222)
}

// Freshness is about one chat, and the wrong arguments are refused in
// the words each tool has for them.
func TestMCPFreshnessRefusals(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	on := map[string]any{"include_freshness": true}
	for _, c := range freshTools() {
		args := withArg(c.args, "group_id", mcpG1)
		if got := errorText(e.call(c.tool, withArg(args, "include_freshness", "yes"))); got !=
			"include_freshness must be true or false" {
			t.Errorf("%s: a string: %q", c.tool, got)
		}
		missing, wrong := "group_id is required and must be an integer", "group_id is required and must be an integer"
		if c.tool == "telegram_search_messages" {
			missing = "include_freshness is about one chat; pass group_id"
			wrong = "group_id must be an integer, such as -1009999999999"
		}
		if got := errorText(e.call(c.tool, withArg(c.args, "include_freshness", true))); got != missing {
			t.Errorf("%s: no group_id: %q", c.tool, got)
		}
		if got := errorText(e.call(c.tool, withArg(withArg(on, "group_id", "x"), "by", "replies"))); got != wrong {
			t.Errorf("%s: a string group_id: %q", c.tool, got)
		}
	}
	e.requireGroup(true)
	if got := errorText(e.call("telegram_search_messages", on)); got != mustNameChat {
		t.Errorf("require_group_id: %q", got)
	}
	// A call the tool itself refuses stays refused.
	if got := errorText(e.call("telegram_message_activity", withArg(on, "group_id", mcpG1))); got == "" {
		t.Error("activity without a bucket answered")
	}
}
