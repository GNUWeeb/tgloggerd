// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import "testing"

// The two fields an MCP reader of a chat's history needs
// (decisions/2026-12-22-mcp-reader-fields.md): sender_is_bot on a
// message row when fields names it, and each group's
// last_message_date in telegram_list_groups when asked.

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

// last_message_date is in telegram_list_groups only when asked, and
// is the newest stored message's date of each group; for a token that
// hides deleted messages, the newest live one's; absent for a group
// without messages.
func TestMCPListGroupsLastMessageDate(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	// An exposed group with no stored message.
	const empty = int64(-1002000000009)
	e.lgExec("INSERT INTO telegram_groups (id, type, title, description, msg_count, created_at, "+
		"updated_at) VALUES (?, 'supergroup', 'Empty', '', 0, '2026-01-01 00:00:00', "+
		"'2026-01-01 00:00:00')", empty)
	e.lgExec("INSERT INTO telegram_public_groups (group_id, note, added_by, created_at) "+
		"VALUES (?, '', 1, '2026-01-03 00:00:00')", empty)
	newest := func(g int64, live bool) int64 {
		t.Helper()
		q := "SELECT date FROM telegram_group_messages WHERE chat_id = ?"
		if live {
			q += " AND deleted_at IS NULL"
		}
		q += " ORDER BY message_id DESC LIMIT 1"
		var n int64
		if err := e.lg.QueryRow(q, g).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	dates := func(args map[string]any) map[int64]any {
		t.Helper()
		out := map[int64]any{}
		for _, g := range sc(e.call("telegram_list_groups", args))["groups"].([]any) {
			m := g.(map[string]any)
			out[int64(m["group_id"].(float64))] = m["last_message_date"]
		}
		return out
	}
	check := func(when string, live bool) {
		t.Helper()
		got := dates(map[string]any{"include_last_message_date": true})
		for _, g := range []int64{mcpG1, mcpG2} {
			if w := newest(g, live); got[g] != float64(w) {
				t.Errorf("%s: group %d last_message_date %v, want %d", when, g, got[g], w)
			}
		}
		if v, ok := got[empty]; !ok || v != nil {
			t.Errorf("%s: empty group %v %v", when, v, ok)
		}
	}

	for _, args := range []map[string]any{{}, {"include_last_message_date": false}} {
		for g, v := range dates(args) {
			if v != nil {
				t.Errorf("%v: group %d has last_message_date %v unasked", args, g, v)
			}
		}
	}
	check("fixture", false)
	if got := dates(map[string]any{"include_last_message_date": true}); got[mcpG1] != float64(1794701300) {
		t.Errorf("G1 %v", got[mcpG1])
	}

	// The newest message of G1 deleted: still the archive's newest,
	// but not for a token that hides deleted messages.
	e.lgExec("UPDATE telegram_group_messages SET deleted_at = '2026-11-15 12:00:00' WHERE id = 5013")
	check("deleted newest", false)
	e.setPolicy(nil, false, true)
	check("hide deleted", true)
	if got := dates(map[string]any{"include_last_message_date": true}); got[mcpG1] != float64(1794701200) {
		t.Errorf("hide deleted: G1 %v, want the newest live message's date", got[mcpG1])
	}
}
