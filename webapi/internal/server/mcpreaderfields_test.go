// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import "testing"

// The fields an MCP reader of a chat's history needs
// (decisions/2026-12-22-mcp-reader-fields.md): sender_is_bot on a
// message row when fields names it.

// senderBots is each row's sender_is_bot by its stored message id, and
// whether a row carried the key at all.
func senderBots(t *testing.T, r map[string]any) (map[int64]bool, int) {
	t.Helper()
	ms, ok := sc(r)["messages"].([]any)
	if !ok {
		ms, ok = sc(r)["found"].([]any)
	}
	if !ok {
		t.Fatalf("no messages: %v", r)
	}
	out, with := map[int64]bool{}, 0
	for _, m := range ms {
		row := m.(map[string]any)
		id := int64(row["message_id"].(float64)) >> 20
		if b, ok := row["sender_is_bot"]; ok {
			with++
			out[id] = b.(bool)
		}
	}
	return out, with
}

// sender_is_bot is in a row only when fields names it, on every tool
// that returns message rows: true for the bot's messages, false for a
// person's and for a channel post, which has no sender; compact drops
// the false ones.
func TestMCPSenderIsBot(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	g1 := map[string]any{"group_id": mcpG1, "limit": 200}
	with := func(extra map[string]any) map[string]any {
		a := map[string]any{"group_id": mcpG1, "limit": 200}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}

	// Not asked: no row carries it, whatever else fields names.
	for _, args := range []map[string]any{g1, with(map[string]any{"fields": []any{"date", "text"}})} {
		for _, tool := range []string{"telegram_search_messages", "telegram_list_recent_messages"} {
			if _, n := senderBots(t, e.call(tool, args)); n != 0 {
				t.Errorf("%s %v: %d rows with sender_is_bot", tool, args, n)
			}
		}
	}

	fields := map[string]any{"fields": []any{"sender_user_id", "sender_is_bot"}}
	for _, tool := range []string{"telegram_search_messages", "telegram_list_recent_messages"} {
		got, n := senderBots(t, e.call(tool, with(fields)))
		if n != 13 {
			t.Errorf("%s: %d rows with sender_is_bot, want G1's 13", tool, n)
		}
		for id, bot := range got {
			if want := id == 104 || id == 111; bot != want {
				t.Errorf("%s: message %d sender_is_bot %v", tool, id, bot)
			}
		}
	}
	got, n := senderBots(t, e.call("telegram_get_messages", map[string]any{"group_id": mcpG1,
		"message_ids": []any{104 << 20, 109 << 20}, "fields": []any{"sender_is_bot"}}))
	if n != 2 || !got[104] || got[109] {
		t.Errorf("get_messages: %v", got)
	}
	got, n = senderBots(t, e.call("telegram_search_messages", with(map[string]any{
		"fields": []any{"sender_is_bot"}, "compact": true})))
	if n != 2 || !got[104] || !got[111] {
		t.Errorf("compact: %d rows %v, want only the bot's two", n, got)
	}
}
