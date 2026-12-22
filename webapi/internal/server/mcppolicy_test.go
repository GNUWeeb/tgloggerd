// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
)

// A token's policy (decisions/2026-12-21-mcp-token-policy.md), on the
// /mcp fixtures: a tool outside its allowlist is an unknown tool, in
// tools/list, in the answer and in the read record; no answer carries a
// URL when it allows none; no message tool shows a deleted message when
// it hides them; and the defaults change nothing.

// setPolicy sets the live token's policy: tools is the allowlist as
// stored (nil for NULL).
func (e *mcpEnv) setPolicy(tools []string, noURLs, hideDeleted bool) {
	e.t.Helper()
	var allowed any
	if tools != nil {
		b, _ := json.Marshal(tools)
		allowed = string(b)
	}
	e.webExec("UPDATE web_mcp_tokens SET allowed_tools = ?, no_file_urls = ?, hide_deleted = ? "+
		"WHERE id = 1", allowed, noURLs, hideDeleted)
}

// rpc posts one JSON-RPC request with the live token and returns the
// answer's bytes.
func (e *mcpEnv) rpc(id int, method string, params any) string {
	e.t.Helper()
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	b, _ := json.Marshal(m)
	rec := e.post(string(b))
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s: %d %s", method, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// listedTools is the names tools/list answers.
func (e *mcpEnv) listedTools() []string {
	e.t.Helper()
	var r struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(e.rpc(1, "tools/list", nil)), &r); err != nil {
		e.t.Fatal(err)
	}
	out := []string{}
	for _, t := range r.Result.Tools {
		out = append(out, t.Name)
	}
	return out
}

var allMCPTools = []string{
	"telegram_count_user_messages", "telegram_get_group", "telegram_get_group_history",
	"telegram_get_message_history", "telegram_get_messages", "telegram_get_user",
	"telegram_get_user_history", "telegram_get_users", "telegram_list_group_admins",
	"telegram_list_group_senders", "telegram_list_groups", "telegram_list_recent_messages",
	"telegram_message_activity", "telegram_popular_words", "telegram_reply_pairs",
	"telegram_search_messages", "telegram_top_messages",
}

// policyCalls is a call of every tool, each answer of which a policy
// may change.
func policyCalls() []struct {
	tool string
	args map[string]any
} {
	return []struct {
		tool string
		args map[string]any
	}{
		{"telegram_list_groups", map[string]any{}},
		{"telegram_get_group", map[string]any{"group_id": mcpG1}},
		{"telegram_get_group_history", map[string]any{"group_id": mcpG1}},
		{"telegram_list_group_admins", map[string]any{"group_id": mcpG1}},
		{"telegram_list_recent_messages", map[string]any{"limit": 200}},
		{"telegram_list_group_senders", map[string]any{"group_id": mcpG1, "include_total": true}},
		{"telegram_count_user_messages", map[string]any{"group_id": mcpG1, "user_id": 9300000002}},
		{"telegram_message_activity", map[string]any{"group_id": mcpG1, "bucket": "day",
			"end_date": 1794702000}},
		{"telegram_popular_words", map[string]any{"group_id": mcpG1, "start_date": 0,
			"include_stopwords": true}},
		{"telegram_top_messages", map[string]any{"group_id": mcpG1, "by": "replies"}},
		{"telegram_reply_pairs", map[string]any{"group_id": mcpG1, "include_self": true}},
		{"telegram_search_messages", map[string]any{"limit": 200, "include_total": true}},
		{"telegram_get_messages", map[string]any{"group_id": mcpG1, "include_history": true,
			"message_ids": []any{101 << 20, 103 << 20, 105 << 20, 110 << 20}}},
		{"telegram_get_message_history", map[string]any{"group_id": mcpG1, "message_id": 103 << 20}},
		{"telegram_get_message_history", map[string]any{"group_id": mcpG1, "message_id": 105 << 20}},
		{"telegram_get_user", map[string]any{"user_id": 9300000001}},
		{"telegram_get_user_history", map[string]any{"user_id": 9300000001}},
		{"telegram_get_users", map[string]any{"filter": map[string]any{"field": "msg_count",
			"op": ">=", "value": 0}}},
	}
}

// A token without a policy, and one whose allowlist is stored empty,
// answers every call and tools/list exactly as before the policy
// existed. (TestMCPDrogonAnswers replays the captured answers with
// the defaults.)
func TestMCPPolicyDefaults(t *testing.T) {
	t.Parallel()
	e, _ := readsEnv(t)
	answers := func() []string {
		out := []string{e.rpc(1, "tools/list", nil)}
		for i, c := range policyCalls() {
			out = append(out, e.rpc(i+2, "tools/call", map[string]any{"name": c.tool, "arguments": c.args}))
		}
		return out
	}
	before := answers()
	if got := e.listedTools(); !slices.Equal(got, allMCPTools) {
		t.Fatalf("tools/list %v", got)
	}
	e.setPolicy([]string{}, false, false)
	for i, a := range answers() {
		if a != before[i] {
			t.Errorf("answer %d changed with an empty allowlist\n got %s\nwant %s", i, a, before[i])
		}
	}
}

// A token limited to named tools sees only those in tools/list and
// gets, for any other, exactly the answer of a tool that does not
// exist, whatever its arguments; the read record keeps it as one.
func TestMCPPolicyTools(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	call := func(id int, name string, args any) string {
		t.Helper()
		return e.rpc(id, "tools/call", map[string]any{"name": name, "arguments": args})
	}
	denied := []string{"telegram_get_user", "telegram_get_users", "telegram_get_message_history",
		"telegram_get_messages"}
	args := map[string]any{"group_id": mcpG1, "user_id": 9300000001, "message_id": 101 << 20,
		"message_ids": []any{101 << 20}, "filter": map[string]any{"field": "user_id", "op": "=",
			"value": 9300000001}}
	// Without a policy each of them answers.
	for _, name := range denied {
		if a := call(7, name, args); strings.Contains(a, `"error"`) || strings.Contains(a, `"isError":true`) {
			t.Fatalf("%s without a policy: %s", name, a)
		}
	}

	e.setPolicy([]string{"telegram_search_messages", "telegram_list_groups"}, false, false)
	if got := e.listedTools(); !slices.Equal(got, []string{"telegram_list_groups", "telegram_search_messages"}) {
		t.Errorf("tools/list %v", got)
	}
	const ghost = "telegram_no_such_tool"
	unknown := call(7, ghost, args)
	if !strings.Contains(unknown, `"Unknown tool: `+ghost+`"`) {
		t.Fatalf("unknown tool: %s", unknown)
	}
	for _, name := range append(denied, "telegram_get_group", "telegram_popular_words") {
		want := strings.Replace(unknown, ghost, name, 1)
		if got := call(7, name, args); got != want {
			t.Errorf("%s: %s\nwant %s", name, got, want)
		}
		// Arguments that are not an object are not looked at either.
		if got, w := call(7, name, 5), strings.Replace(call(7, ghost, 5), ghost, name, 1); got != w {
			t.Errorf("%s with bad arguments: %s\nwant %s", name, got, w)
		}
	}
	// The allowed ones answer.
	if a := call(8, "telegram_search_messages", map[string]any{"group_id": mcpG1}); !strings.Contains(a, `"isError":false`) {
		t.Errorf("search: %s", a)
	}
	if a := call(9, "telegram_list_groups", map[string]any{}); !strings.Contains(a, `"isError":false`) {
		t.Errorf("list_groups: %s", a)
	}

	// The record of a refused tool is that of an unknown one: an
	// rpc_error naming the tool as sent.
	rows := readRows(t, e, rl)
	var refused []string
	for _, r := range rows {
		if strings.HasPrefix(r, "1|1|192.0.2.7|telegram_get_user|") {
			refused = append(refused, r)
		}
	}
	want := "1|1|192.0.2.7|telegram_get_user|[-1002000000001]|0|rpc_error"
	if len(refused) != 3 || refused[1] != want || refused[2] != "1|1|192.0.2.7|telegram_get_user|[]|0|rpc_error" {
		t.Errorf("records of telegram_get_user %q, want an ok one, then %q and one without chats", refused, want)
	}

	// An allowlist naming no tool there is allows nothing; it never
	// falls back to every tool.
	e.setPolicy([]string{"telegram_retired_tool"}, false, false)
	if got := e.listedTools(); len(got) != 0 {
		t.Errorf("tools/list %v, want none", got)
	}
	if got, want := call(10, "telegram_list_groups", map[string]any{}),
		strings.Replace(call(10, ghost, map[string]any{}), ghost, "telegram_list_groups", 1); got != want {
		t.Errorf("list_groups: %s\nwant %s", got, want)
	}
}

// urlKeys is the path of every key of v that names a URL: url, or one
// ending in _url.
func urlKeys(path string, v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if k == "url" || strings.HasSuffix(k, "_url") {
				out = append(out, path+"."+k)
			}
			out = append(out, urlKeys(path+"."+k, e)...)
		}
	case []any:
		for i, e := range x {
			out = append(out, urlKeys(fmt.Sprintf("%s[%d]", path, i), e)...)
		}
	}
	sort.Strings(out)
	return out
}

// With no file URLs no answer of any tool carries a file's URL: not
// media's, not a link preview's image's, not a group's, profile or
// history photo's. The metadata stays, and so does the address of the
// page a link preview shows.
func TestMCPPolicyNoFileURLs(t *testing.T) {
	t.Parallel()
	e, _ := readsEnv(t)
	answers := func() map[string]string {
		out := map[string]string{}
		for i, c := range policyCalls() {
			out[fmt.Sprintf("%s#%d", c.tool, i)] = e.rpc(i+1, "tools/call",
				map[string]any{"name": c.tool, "arguments": c.args})
		}
		return out
	}
	keys := func(as map[string]string) []string {
		var out []string
		for name, a := range as {
			var v any
			if err := json.Unmarshal([]byte(a), &v); err != nil {
				t.Fatal(err)
			}
			out = append(out, urlKeys(name, v)...)
		}
		sort.Strings(out)
		return out
	}

	// Without the policy the URLs are there, of every kind.
	before := keys(answers())
	for _, want := range []string{"media.url", "link_preview.url", "link_preview.display_url",
		"link_preview.image.url", "photo_url", "profile_photo_url", "photos[0].url"} {
		found := false
		for _, k := range before {
			found = found || strings.HasSuffix(k, want)
		}
		if !found {
			t.Errorf("no %s without the policy: %v", want, before)
		}
	}

	e.setPolicy(nil, true, false)
	after := answers()
	pages := 0
	for _, k := range keys(after) {
		if strings.HasSuffix(k, "link_preview.url") || strings.HasSuffix(k, "link_preview.display_url") {
			pages++
			continue
		}
		t.Errorf("a file URL with no_file_urls: %s", k)
	}
	if pages == 0 {
		t.Error("no link preview kept its page's address")
	}
	for name, a := range after {
		if strings.Contains(a, mcpPublic) || strings.Contains(a, "/files/") {
			t.Errorf("%s: a file link: %s", name, a)
		}
	}

	// The metadata stays: the document's, and the whole preview but
	// for its image's URL.
	r := sc(e.call("telegram_search_messages", map[string]any{"group_id": mcpG1,
		"fields": []any{"media", "link_preview"}}))
	var media, preview map[string]any
	for _, m := range r["messages"].([]any) {
		j := m.(map[string]any)
		switch j["message_id"] {
		case float64(103 << 20):
			media = j["media"].(map[string]any)
		case float64(110 << 20):
			preview = j["link_preview"].(map[string]any)
		}
	}
	if got := fmt.Sprint(media); got != "map[extension:pdf file_id:770004 filename:patch-v2.pdf size:204800 stored:true type:document]" {
		t.Errorf("media %s", got)
	}
	if got := fmt.Sprint(preview); got != "map[author:kernel.org display_url:kernel.org "+
		"image:map[file_id:770006 size:81920 stored:true type:photo] instant_view_version:2 "+
		"site_name:kernel.org title:The Linux Kernel Archives type:photo url:https://kernel.org]" {
		t.Errorf("link_preview %s", got)
	}
}

// With hide deleted a deleted message does not exist for any message
// tool: not found by any filter or order, not in the recent messages,
// not fetched by id with or without its history, not counted, its words
// not counted, its group's span without it; in a private chat as in a
// group.
func TestMCPPolicyHideDeleted(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	// The admin's token, with Tono's private chat and both exposed
	// groups in its scope.
	e.privateChat()
	e.setScope("private", mcpTono, "group", mcpG1, "group", int64(-1002000000002))
	// 105 (Tono's) is deleted in the fixture; give it an edit and a
	// link preview, and delete G1's newest message, 113, and the
	// private chat's 2<<20 too.
	e.lgExec("INSERT INTO telegram_group_message_edits (group_message_id, content_type, text, " +
		"edit_date, created_at) VALUES (5005, 'text', 'oops earlier', 0, '2026-11-15 09:00:00')")
	e.lgExec("INSERT INTO telegram_link_previews (group_message_id, url, display_url, site_name, " +
		"title, description, author, type, instant_view_version) VALUES (5005, " +
		"'https://deleted.example', 'deleted.example', 'deleted', 'Deleted', '', '', 'article', 0)")
	e.lgExec("UPDATE telegram_group_messages SET deleted_at = '2026-11-15 12:00:00' WHERE id = 5013")
	e.lgExec("UPDATE telegram_private_messages SET deleted_at = '2026-11-15 12:00:00' WHERE id = 9002")
	deleted := map[float64]bool{105 << 20: true, 113 << 20: true, 2 << 20: true}

	type probe struct {
		name string
		tool string
		args map[string]any
		// check returns what in the answer shows a deleted message,
		// "" for nothing.
		check func(r map[string]any) string
	}
	messagesShow := func(key string) func(r map[string]any) string {
		return func(r map[string]any) string {
			var shown []string
			list, _ := sc(r)[key].([]any)
			for _, m := range list {
				j := m.(map[string]any)
				if id, _ := j["message_id"].(float64); deleted[id] || j["is_deleted"] == true {
					shown = append(shown, fmt.Sprint(j["message_id"]))
				}
			}
			return strings.Join(shown, ",")
		}
	}
	nonEmpty := func(r map[string]any) string {
		if n, _ := sc(r)["count"].(float64); n != 0 {
			return fmt.Sprintf("count %v", n)
		}
		return ""
	}
	deletedTrue := map[string]any{"field": "deleted", "op": "=", "value": true}
	probes := []probe{
		{"search deleted = true", "telegram_search_messages",
			map[string]any{"filter": deletedTrue, "limit": 200}, nonEmpty},
		{"search deleted = true in G1", "telegram_search_messages",
			map[string]any{"group_id": mcpG1, "filter": deletedTrue}, nonEmpty},
		{"search deleted_at is_not_null", "telegram_search_messages", map[string]any{"group_id": mcpG1,
			"filter": map[string]any{"field": "deleted_at", "op": "is_not_null"}}, nonEmpty},
		{"search by deleted_at", "telegram_search_messages",
			map[string]any{"group_id": mcpG1, "order_by": "deleted_at"}, nonEmpty},
		{"search everything", "telegram_search_messages",
			map[string]any{"limit": 200}, messagesShow("messages")},
		{"search the text", "telegram_search_messages", map[string]any{"group_id": mcpG1,
			"filter": map[string]any{"field": "text", "op": "match", "value": "oops"}}, nonEmpty},
		{"search the private chat", "telegram_search_messages",
			map[string]any{"group_id": mcpTono, "filter": deletedTrue}, nonEmpty},
		{"recent", "telegram_list_recent_messages",
			map[string]any{"limit": 200}, messagesShow("messages")},
		{"recent in G1", "telegram_list_recent_messages",
			map[string]any{"group_id": mcpG1, "limit": 200}, messagesShow("messages")},
		{"recent in the private chat", "telegram_list_recent_messages",
			map[string]any{"group_id": mcpTono}, messagesShow("messages")},
		{"get_messages", "telegram_get_messages", map[string]any{"group_id": mcpG1,
			"message_ids": []any{105 << 20, 113 << 20}, "include_history": true}, nonEmpty},
		{"get_messages in the private chat", "telegram_get_messages", map[string]any{"group_id": mcpTono,
			"message_ids": []any{2 << 20}, "include_history": true}, nonEmpty},
		{"history", "telegram_get_message_history",
			map[string]any{"group_id": mcpG1, "message_id": 105 << 20},
			func(r map[string]any) string {
				if r["isError"] != true {
					return fmt.Sprint(sc(r))
				}
				return ""
			}},
		{"history in the private chat", "telegram_get_message_history",
			map[string]any{"group_id": mcpTono, "message_id": 2 << 20},
			func(r map[string]any) string {
				if r["isError"] != true {
					return fmt.Sprint(sc(r))
				}
				return ""
			}},
		{"popular words", "telegram_popular_words", map[string]any{"group_id": mcpG1, "start_date": 0,
			"include_stopwords": true}, func(r map[string]any) string {
			for _, w := range sc(r)["words"].([]any) {
				if w := w.(map[string]any)["word"]; w == "oops" {
					return fmt.Sprint(w)
				}
			}
			return ""
		}},
		{"senders", "telegram_list_group_senders", map[string]any{"group_id": mcpG1, "include_total": true},
			func(r map[string]any) string {
				for _, s := range sc(r)["senders"].([]any) {
					s := s.(map[string]any)
					if s["user_id"] == float64(mcpTono) && s["messages_in_group"] != float64(3) {
						return fmt.Sprint("Tono's ", s["messages_in_group"])
					}
				}
				return ""
			}},
		{"activity", "telegram_message_activity",
			map[string]any{"group_id": mcpG1, "bucket": "weekday", "end_date": 1794702000},
			func(r map[string]any) string {
				if n := sc(r)["messages"]; n != float64(11) {
					return fmt.Sprint(n)
				}
				return ""
			}},
		{"count", "telegram_count_user_messages",
			map[string]any{"group_id": mcpG1, "user_id": mcpTono},
			func(r map[string]any) string {
				if n := sc(r)["message_count"]; n != float64(3) {
					return fmt.Sprint(n)
				}
				return ""
			}},
		{"group span", "telegram_get_group", map[string]any{"group_id": mcpG1},
			func(r map[string]any) string {
				if d := sc(r)["last_message_date"]; d != float64(1794701200) {
					return fmt.Sprint(d)
				}
				return ""
			}},
	}

	// Without the policy every probe shows a deleted message.
	for _, p := range probes {
		if p.check(e.call(p.tool, p.args)) == "" {
			t.Errorf("%s: no deleted message without the policy", p.name)
		}
	}
	e.setPolicy(nil, false, true)
	for _, p := range probes {
		r := e.call(p.tool, p.args)
		if got := p.check(r); got != "" {
			t.Errorf("%s: a deleted message shows: %s\n%v", p.name, got, r)
		}
	}
	// What is not deleted still answers.
	if n := sc(e.call("telegram_search_messages", map[string]any{"group_id": mcpG1}))["count"]; n != float64(11) {
		t.Errorf("G1 has %v live messages, want 11", n)
	}
	h := sc(e.call("telegram_get_message_history", map[string]any{"group_id": mcpG1, "message_id": 103 << 20}))
	if h["previous_version_count"] != float64(2) {
		t.Errorf("history of a live message: %v", h)
	}
}

// The reader of the security requirements: a member's token with only
// mcp_tokens, scoped to one federation whose group is readable over MCP
// and not public on the web, limited to search and list_groups, with
// no file URLs and deleted messages hidden. It reads that group's live
// messages without a URL; the user tools, the edit history and the
// deleted text are out of its reach, and a signed-out visitor is asked
// to sign in for the group.
func TestMCPPolicyReader(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.lgExec("UPDATE telegram_public_groups SET web_public = 0 WHERE group_id = ?", mcpG1)
	e.memberToken()
	e.webExec("INSERT INTO web_federations (id, name) VALUES (50, 'Reader')")
	e.webExec("INSERT INTO web_federation_groups (federation_id, group_id) VALUES (50, ?)", mcpG1)
	e.webExec("INSERT IGNORE INTO web_federation_members (federation_id, web_user_id) VALUES (50, 5)")
	e.webExec("INSERT INTO web_member_grant_groups (federation_id, web_user_id, group_id) "+
		"VALUES (50, 5, ?)", mcpG1)
	e.setScope("federation", 50)
	e.setPolicy([]string{"telegram_search_messages", "telegram_list_groups"}, true, true)

	if got := e.listedGroups(); !slices.Equal(got, []int64{mcpG1}) {
		t.Errorf("list_groups %v", got)
	}
	// The page of history the reader asks for.
	r := e.call("telegram_search_messages", map[string]any{"group_id": mcpG1, "limit": 50,
		"order_by": "date", "order": "desc", "truncate_text": 2000,
		"filter": map[string]any{"and": []any{
			map[string]any{"field": "deleted", "op": "=", "value": false},
			map[string]any{"field": "date", "op": "<", "value": 1794702000},
		}},
		"fields": []any{"message_id", "date", "sender_user_id", "sender_name", "sender_username",
			"text", "reply_to_message_id", "media"}})
	ms := sc(r)["messages"].([]any)
	if len(ms) != 12 {
		t.Errorf("%d messages, want G1's 12 live ones", len(ms))
	}
	if k := urlKeys("search", r); len(k) != 0 {
		t.Errorf("URLs %v", k)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), "oops wrong group") {
		t.Error("the deleted text is in the answer")
	}
	for _, tool := range []string{"telegram_get_user", "telegram_get_users", "telegram_get_user_history",
		"telegram_get_message_history", "telegram_get_messages", "telegram_list_group_senders"} {
		a := e.rpc(3, "tools/call", map[string]any{"name": tool, "arguments": map[string]any{
			"group_id": mcpG1, "user_id": 9300000001, "message_id": 105 << 20}})
		if !strings.Contains(a, `"message":"Unknown tool: `+tool+`"`) {
			t.Errorf("%s: %s", tool, a)
		}
	}
	if n := e.count("telegram_search_messages", map[string]any{"group_id": mcpG1,
		"filter": map[string]any{"field": "deleted", "op": "=", "value": true}}); n != float64(0) {
		t.Errorf("deleted = true found %v", n)
	}
	for _, p := range []string{fmt.Sprintf("/api/page/groups/%d/chat", mcpG1),
		fmt.Sprintf("/api/chats/group/%d/messages", mcpG1)} {
		if st := signedOut(t, e.h, p); st != http.StatusUnauthorized {
			t.Errorf("%s signed out: %d", p, st)
		}
	}
}
