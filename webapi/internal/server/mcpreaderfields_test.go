// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The two fields an MCP reader of a chat's history needs
// (decisions/2026-12-22-mcp-reader-fields.md): sender_is_bot on a
// message row when fields names it, and each group's
// last_message_date in telegram_list_groups when asked; and the
// stable reading contract of web/docs/mcp.md, "Reading a chat's
// history", end to end.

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

// readerTools is the tools of the contract's policy, in the order of
// tools/list.
var readerTools = []string{"telegram_list_group_senders", "telegram_list_groups",
	"telegram_message_activity", "telegram_search_messages"}

// readerToken sets the live token up as section "Reading a chat's
// history" of web/docs/mcp.md asks: owned by a member with only
// mcp_tokens, scoped to one federation that holds G1, limited to the
// tools the section names, with no file URLs, deleted messages
// hidden and a group_id required; G1 is readable over MCP and not
// public on the web.
func (e *mcpEnv) readerToken() {
	e.t.Helper()
	e.lgExec("UPDATE telegram_public_groups SET web_public = 0 WHERE group_id = ?", mcpG1)
	e.memberToken()
	e.webExec("INSERT INTO web_federations (id, name) VALUES (50, 'Reader')")
	e.webExec("INSERT INTO web_federation_groups (federation_id, group_id) VALUES (50, ?)", mcpG1)
	e.webExec("INSERT IGNORE INTO web_federation_members (federation_id, web_user_id) VALUES (50, 5)")
	e.webExec("INSERT INTO web_member_grant_groups (federation_id, web_user_id, group_id) "+
		"VALUES (50, 5, ?)", mcpG1)
	e.setScope("federation", 50)
	e.setPolicy(readerTools, true, true)
	e.requireGroup(true)
}

// readerCall posts one tools/call as the reader sends it: the bearer
// header, a JSON body, no initialize before it. It answers the
// result, or the JSON-RPC error.
func (e *mcpEnv) readerCall(tool string, args map[string]any) (map[string]any, map[string]any) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	rec := e.do(mcpCase{Method: http.MethodPost, Body: string(body), Headers: map[string]string{
		"Authorization": "Bearer " + mcpLive, "Content-Type": "application/json"}})
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		e.t.Fatalf("%s: %d %q %s", tool, rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	var r struct {
		Result map[string]any `json:"result"`
		Error  map[string]any `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		e.t.Fatal(err)
	}
	return r.Result, r.Error
}

// readerPage is the page of history the contract describes, for group
// g, with the given further conditions: by message id.
func readerPage(g int64, extra ...any) map[string]any {
	conds := append([]any{
		map[string]any{"field": "deleted", "op": "=", "value": false},
	}, extra...)
	return map[string]any{
		"group_id": g,
		"filter":   map[string]any{"and": conds},
		"order_by": "message_id", "order": "desc", "limit": 50, "truncate_text": 2000,
		"fields": []any{"message_id", "date", "sender_user_id", "sender_name", "sender_username",
			"sender_is_bot", "text", "reply_to_message_id", "media"},
	}
}

// readerWindow is the contract's page of a window of dates, by date;
// with a message_id bound it is also how the contract paged before it
// ordered by message id, which keeps working.
func readerWindow(g int64, extra ...any) map[string]any {
	a := readerPage(g, append([]any{
		map[string]any{"field": "date", "op": ">=", "value": 1794700000},
		map[string]any{"field": "date", "op": "<", "value": 1794701250},
	}, extra...)...)
	a["order_by"] = "date"
	return a
}

// The contract of "Reading a chat's history", with the token it
// names: each call alone, the answer's shape, media without a URL,
// the freshness value, a group out of reach as an empty one, and the
// errors.
func TestMCPReaderContract(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.readerToken()

	// The group list, with the freshness value and no photo URL.
	res, rpcErr := e.readerCall("telegram_list_groups", map[string]any{"include_last_message_date": true})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	gs := sc(res)["groups"].([]any)
	if len(gs) != 1 {
		t.Fatalf("groups %v", gs)
	}
	g := gs[0].(map[string]any)
	if g["group_id"] != float64(mcpG1) || g["last_message_date"] != float64(1794701300) ||
		g["type"] != "supergroup" || g["photo_file_id"] == nil {
		t.Errorf("group %v", g)
	}
	if k := urlKeys("groups", res); len(k) != 0 {
		t.Errorf("URLs %v", k)
	}

	// One page: messages below 112, newest first, by message id, and
	// the same by date in a window, the contract's earlier form.
	below := map[string]any{"field": "message_id", "op": "<", "value": 112 << 20}
	e.readerPageRows(readerPage(mcpG1, below), "message_id")
	e.readerPageRows(readerWindow(mcpG1, below), "date")

	// Back through the chat, by the oldest id seen, by the cursor, and
	// by the cursor of a window.
	for name, args := range map[string]map[string]any{"id": readerPage(mcpG1),
		"cursor": readerPage(mcpG1), "window": readerWindow(mcpG1)} {
		args["limit"] = 5
		var got []string
		for len(got) < 9 {
			res, rpcErr = e.readerCall("telegram_search_messages", args)
			if rpcErr != nil || res["isError"] != false {
				t.Fatal(name, rpcErr, res)
			}
			got = append(got, messageNos(t, res))
			ms := sc(res)["messages"].([]any)
			if len(ms) < 5 {
				break
			}
			if name == "id" {
				args = readerPage(mcpG1, map[string]any{"field": "message_id", "op": "<",
					"value": ms[4].(map[string]any)["message_id"]})
				args["limit"] = 5
			} else {
				args["cursor"] = sc(res)["next_cursor"]
			}
		}
		want := "[[113 112 111 110 109] [108 107 106 104 103] [102 101]]"
		if name == "window" {
			want = "[[112 111 110 109 108] [107 106 104 103 102] [101]]"
		}
		if fmt.Sprint(got) != want {
			t.Errorf("paging by %s: %v, want %s", name, got, want)
		}
	}

	// One sender's messages with a literal phrase, quoted for match.
	for _, args := range []map[string]any{
		readerPage(mcpG1,
			map[string]any{"field": "sender_user_id", "op": "=", "value": 9300000001},
			map[string]any{"field": "text", "op": "match", "value": `"kernel panic"`}),
		readerWindow(mcpG1,
			map[string]any{"field": "sender_user_id", "op": "=", "value": 9300000001},
			map[string]any{"field": "text", "op": "match", "value": `"kernel panic"`}),
	} {
		res, _ = e.readerCall("telegram_search_messages", args)
		if got := messageNos(t, res); got != "[103 101]" || sc(res)["order_by"] != args["order_by"] {
			t.Errorf("phrase: %s %v", got, res)
		}
	}

	// A piece of the text, in a window.
	res, _ = e.readerCall("telegram_search_messages", readerWindow(mcpG1,
		map[string]any{"field": "text", "op": "contains", "value": "l pan"}))
	if got := messageNos(t, res); got != "[103 102 101]" {
		t.Errorf("text contains: %s", got)
	}

	// What arrived since the newest seen, oldest first, and by date.
	since := readerPage(mcpG1, map[string]any{"field": "message_id", "op": ">", "value": 111 << 20})
	since["order"] = "asc"
	res, _ = e.readerCall("telegram_search_messages", since)
	if got := messageNos(t, res); got != "[112 113]" {
		t.Errorf("message_id >, oldest first: %s", got)
	}
	res, _ = e.readerCall("telegram_search_messages", map[string]any{"group_id": mcpG1,
		"filter": map[string]any{"and": []any{
			map[string]any{"field": "deleted", "op": "=", "value": false},
			map[string]any{"field": "message_id", "op": ">", "value": 111 << 20}}},
		"order_by": "date", "order": "desc", "limit": 50, "fields": []any{"message_id"}})
	if sc(res)["count"] != float64(2) {
		t.Errorf("message_id >: %v", res)
	}

	// The page with the group's freshness in the same answer.
	res, _ = e.readerCall("telegram_search_messages", withArg(readerPage(mcpG1), "include_freshness", true))
	if p := sc(res); p["group_readable"] != true || p["last_message_date"] != float64(1794701300) ||
		p["count"] != float64(12) {
		t.Errorf("freshness: %v", p)
	}
	e.readerCounts()

	// A group out of reach answers as an empty one: not exposed, or
	// exposed and outside the scope.
	for _, g := range []int64{mcpG3, mcpG2} {
		for _, args := range []map[string]any{readerPage(g), readerWindow(g)} {
			res, rpcErr = e.readerCall("telegram_search_messages", args)
			if rpcErr != nil || res["isError"] != false || sc(res)["count"] != float64(0) {
				t.Errorf("group %d: %v %v", g, rpcErr, res)
			}
		}
	}

	// A page that names no chat, or names it by a string, is refused,
	// never every group's.
	for want, v := range map[string]any{
		mustNameChat: nil,
		"group_id must be an integer, such as -1009999999999": fmt.Sprint(mcpG1),
	} {
		res, rpcErr = e.readerCall("telegram_search_messages", withArg(readerPage(mcpG1), "group_id", v))
		if rpcErr != nil || errorText(res) != want {
			t.Errorf("group_id %v: %v %v, want %q", v, rpcErr, res, want)
		}
	}

	// Errors: a filter to fix is an isError result; a tool outside
	// the policy and malformed arguments are JSON-RPC errors.
	bad := readerPage(mcpG1, map[string]any{"field": "text", "op": "not_contains", "value": "kernel"})
	if res, _ = e.readerCall("telegram_search_messages", bad); res["isError"] != true {
		t.Errorf("text not_contains: %v", res)
	}
	bad = readerPage(mcpG1, map[string]any{"field": "text", "op": "contains", "value": "kernel"})
	if res, _ = e.readerCall("telegram_search_messages", bad); res["isError"] != true {
		t.Errorf("text contains without dates: %v", res)
	}
	for _, tool := range []string{"telegram_get_messages", "telegram_get_user"} {
		if _, rpcErr = e.readerCall(tool, map[string]any{}); rpcErr == nil ||
			rpcErr["code"] != float64(-32602) || rpcErr["message"] != "Unknown tool: "+tool {
			t.Errorf("%s: %v", tool, rpcErr)
		}
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` +
		`{"name":"telegram_search_messages","arguments":[]}}`
	rec := e.do(mcpCase{Method: http.MethodPost, Body: body, Headers: map[string]string{
		"Authorization": "Bearer " + mcpLive, "Content-Type": "application/json"}})
	if !strings.Contains(rec.Body.String(), `"code":-32602`) {
		t.Errorf("malformed arguments: %s", rec.Body)
	}
	// A bad token is a 401.
	rec = e.do(mcpCase{Method: http.MethodPost, Body: body, Headers: map[string]string{
		"Authorization": "Bearer " + mcpRevoked, "Content-Type": "application/json"}})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("revoked token: %d", rec.Code)
	}
	// And the group stays closed to a signed-out visitor.
	if st := signedOut(t, e.h, fmt.Sprintf("/api/page/groups/%d/chat", mcpG1)); st != http.StatusUnauthorized {
		t.Errorf("signed out: %d", st)
	}
}

// readerCounts sends the contract's counting calls about G1: who posts
// most and the messages per day, in a range of unix seconds.
func (e *mcpEnv) readerCounts() {
	t := e.t
	t.Helper()
	keys := func(m map[string]any) string { return fmt.Sprint(slices.Sorted(maps.Keys(m))) }
	res, rpcErr := e.readerCall("telegram_list_group_senders", map[string]any{"group_id": mcpG1,
		"start_date": 1794700000, "end_date": 1794701250, "limit": 2, "include_total": true,
		"after_message_id": 101 << 20, "before_message_id": 112 << 20, "include_freshness": true})
	if rpcErr != nil || res["isError"] != false {
		t.Fatal(rpcErr, res)
	}
	b := sc(res)
	if b["group_id"] != float64(mcpG1) || b["start_date"] != float64(1794700000) ||
		b["end_date"] != float64(1794701250) || b["count"] != float64(2) ||
		b["total_senders"].(float64) < 3 || b["group_readable"] != true ||
		b["last_message_date"] != float64(1794701300) {
		t.Errorf("leaderboard %v", b)
	}
	last := 1e9
	for _, s := range b["senders"].([]any) {
		m := s.(map[string]any)
		for _, k := range []string{"user_id", "first_name", "last_name", "username", "is_bot"} {
			if _, ok := m[k]; !ok {
				t.Errorf("sender without %s: %v", k, m)
			}
		}
		if n := m["messages_in_group"].(float64); n > last || n < 1 {
			t.Errorf("leaderboard order: %v", b["senders"])
		} else {
			last = n
		}
	}

	res, rpcErr = e.readerCall("telegram_message_activity", map[string]any{"group_id": mcpG1,
		"bucket": "day", "utc_offset": "+07:00", "start_date": 1794700000, "end_date": 1794701250,
		"include_freshness": true})
	if rpcErr != nil || res["isError"] != false {
		t.Fatal(rpcErr, res)
	}
	a := sc(res)
	if got := keys(a); got != "[bucket buckets count end_date group_id group_readable last_message_date "+
		"messages start_date utc_offset]" || a["count"] != float64(1) || a["messages"] != float64(11) {
		t.Errorf("activity %v", a)
	}
	for _, d := range a["buckets"].([]any) {
		if got := keys(d.(map[string]any)); got != "[messages senders start start_local]" {
			t.Errorf("activity bucket %s", got)
		}
	}
}

// readerPageRows sends args, a page of G1 below message 112, and checks
// the envelope, ordered by orderBy, and every row.
func (e *mcpEnv) readerPageRows(args map[string]any, orderBy string) {
	t := e.t
	t.Helper()
	res, rpcErr := e.readerCall("telegram_search_messages", args)
	if rpcErr != nil || res["isError"] != false {
		t.Fatal(rpcErr, res)
	}
	page := sc(res)
	if page["count"] != float64(10) || page["order_by"] != orderBy || page["order"] != "desc" ||
		page["limit"] != float64(50) || page["next_cursor"] != nil {
		t.Errorf("envelope %v", page)
	}
	allowed := []string{"message_id", "date", "sender_user_id", "sender_name", "sender_username",
		"sender_is_bot", "text", "reply_to_message_id", "media"}
	var ids []int64
	last := int64(1 << 62)
	for _, m := range page["messages"].([]any) {
		row := m.(map[string]any)
		id := int64(row["message_id"].(float64)) >> 20
		ids = append(ids, id)
		for k := range row {
			if !slices.Contains(allowed, k) {
				t.Errorf("message %d: key %q", id, k)
			}
		}
		for _, k := range []string{"date", "sender_user_id", "sender_name", "sender_username",
			"sender_is_bot", "text"} {
			if _, ok := row[k]; !ok {
				t.Errorf("message %d: no %s", id, k)
			}
		}
		d := int64(row["date"].(float64))
		if d > last {
			t.Errorf("message %d out of date order", id)
		}
		last = d
		if want := id == 104 || id == 111; row["sender_is_bot"] != want {
			t.Errorf("message %d sender_is_bot %v", id, row["sender_is_bot"])
		}
		switch id {
		case 102:
			if row["reply_to_message_id"] != float64(101<<20) {
				t.Errorf("reply %v", row)
			}
		case 103:
			want := map[string]any{"file_id": float64(770004), "type": "document",
				"size": float64(204800), "filename": "patch-v2.pdf", "extension": "pdf",
				"stored": true}
			if fmt.Sprint(row["media"]) != fmt.Sprint(want) {
				t.Errorf("media %v, want %v", row["media"], want)
			}
		case 107:
			md := row["media"].(map[string]any)
			if md["type"] != "video" || md["filename"] != "demo.mp4" || md["stored"] != false {
				t.Errorf("video %v", md)
			}
		}
	}
	if fmt.Sprint(ids) != "[111 110 109 108 107 106 104 103 102 101]" {
		t.Errorf("ids %v", ids)
	}
	if k := urlKeys("search", res); len(k) != 0 {
		t.Errorf("URLs %v", k)
	}
	if b, _ := json.Marshal(res); strings.Contains(string(b), "oops wrong group") {
		t.Error("the deleted message is in the page")
	}
}
