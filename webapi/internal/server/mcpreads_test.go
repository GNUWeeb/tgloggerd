// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tgloggerd/webapi/internal/auth"
)

// The MCP read record (decisions/2026-12-21-mcp-read-log.md), on the
// /mcp fixtures: one row per tools/call, with the token, its owner,
// the client, the tool, the chats named and the rows returned; nothing
// for tools/list, initialize or a notification; an error as an error;
// never a filter value or the token.

// readsEnv is an mcpEnv whose calls are recorded.
func readsEnv(t *testing.T) (*mcpEnv, *MCPReadLog) {
	t.Helper()
	var rl *MCPReadLog
	e := newMCPEnv(t, MCPConfig{}, func(d *Deps) {
		rl = NewMCPReadLog(slog.New(slog.NewTextHandler(io.Discard, nil)), d.App, 90)
		d.MCPReads = rl
	})
	return e, rl
}

// post sends one JSON-RPC body with the live token, from addr.
func (e *mcpEnv) post(body string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+mcpLive)
	req.RemoteAddr = "192.0.2.7:40000"
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// readRows is every record, oldest first, as text.
func readRows(t *testing.T, e *mcpEnv, rl *MCPReadLog) []string {
	t.Helper()
	if err := rl.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, err := e.web.Query("SELECT CONCAT_WS('|', token_id, COALESCE(owner_id, 'none'), client, tool, " +
		"chat_ids, items, outcome) FROM web_mcp_reads ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestMCPReadRecord(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	call := func(id int, tool string, args any) map[string]any {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args}})
		rec := e.post(string(b))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tool, rec.Code, rec.Body)
		}
		var r map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	// Neither tools/list, initialize, ping nor a notification is a
	// read; a tools/call without an id is a notification too.
	for _, b := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"telegram_list_groups"}}`,
	} {
		e.post(b)
	}
	if got := readRows(t, e, rl); len(got) != 0 {
		t.Fatalf("records without a tools/call: %q", got)
	}

	// One search: one record, naming the token (1, owned by account
	// 1), the client, the tool and the group, with the rows it
	// returned. The filter's literal is in no record.
	const literal = "zqxliteral"
	r := call(10, "telegram_search_messages", map[string]any{"group_id": mcpG1,
		"filter": map[string]any{"field": "text", "op": "match", "value": "kernel"}})
	sc, _ := r["result"].(map[string]any)["structuredContent"].(map[string]any)
	n, _ := sc["count"].(float64)
	if n == 0 {
		t.Fatalf("the search found nothing: %v", r)
	}
	got := readRows(t, e, rl)
	want := fmt.Sprintf("1|1|192.0.2.7|telegram_search_messages|[-1002000000001]|%d|ok", int(n))
	if len(got) != 1 || got[0] != want {
		t.Fatalf("records %q, want [%q]", got, want)
	}

	// A batch names each group once; the counts are of what came back.
	call(11, "telegram_get_group", map[string]any{"group_ids": []any{mcpG1, mcpG3, mcpG1}})
	// A fixable filter is an isError result: a tool error, no rows.
	call(12, "telegram_search_messages", map[string]any{"group_id": mcpG3,
		"filter": map[string]any{"field": "no_such_field", "op": "=", "value": literal}})
	// An unknown tool and a missing name are JSON-RPC errors.
	call(13, "telegram_no_such_tool", map[string]any{"group_id": mcpG1})
	e.post(`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{}}`)
	// A single object counts as one item.
	call(15, "telegram_get_group", map[string]any{"group_id": mcpG1})
	// A search with the literal as its filter value.
	call(16, "telegram_search_messages", map[string]any{
		"filter": map[string]any{"field": "text", "op": "match", "value": literal}})

	got = readRows(t, e, rl)[1:]
	for i, w := range []string{
		"1|1|192.0.2.7|telegram_get_group|[-1002000000001, -1002000000003]|1|ok",
		"1|1|192.0.2.7|telegram_search_messages|[-1002000000003]|0|tool_error",
		"1|1|192.0.2.7|telegram_no_such_tool|[-1002000000001]|0|rpc_error",
		"1|1|192.0.2.7||[]|0|rpc_error",
		"1|1|192.0.2.7|telegram_get_group|[-1002000000001]|1|ok",
		"1|1|192.0.2.7|telegram_search_messages|[]|0|ok",
	} {
		if i >= len(got) || got[i] != w {
			t.Fatalf("records %q\nwant [%d] %q", got, i, w)
		}
	}

	// No column of any record holds the filter's value or the token.
	var all string
	if err := e.web.QueryRow("SELECT GROUP_CONCAT(CONCAT_WS('|', id, called_at, token_id, " +
		"COALESCE(owner_id, ''), client, tool, chat_ids, items, outcome, duration_ms) SEPARATOR '\n') " +
		"FROM web_mcp_reads").Scan(&all); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{literal, "kernel", mcpLive, mcpLive[len("tgmcp_"):]} {
		if strings.Contains(all, secret) {
			t.Errorf("a record holds %q:\n%s", secret, all)
		}
	}
}

// A refused request is no read: no token, a revoked one, a bad Origin.
func TestMCPReadRecordRefused(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"telegram_list_groups"}}`
	for _, c := range []mcpCase{
		{Method: http.MethodPost, Body: body},
		{Method: http.MethodPost, Body: body, Headers: map[string]string{"Authorization": "Bearer " + mcpRevoked}},
	} {
		if rec := e.do(c); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	if got := readRows(t, e, rl); len(got) != 0 {
		t.Fatalf("records of refused requests: %q", got)
	}
}

// Without a writer nothing is recorded and the answers are the same.
func TestMCPReadRecordOff(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.call("telegram_list_groups", map[string]any{})
	var n int
	if err := e.web.QueryRow("SELECT COUNT(*) FROM web_mcp_reads").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d records, %v", n, err)
	}
}

// getAs sends GET path as account uid of role ("" for no session) and
// decodes the answer.
func (e *mcpEnv) getAs(uid uint64, role, path string) (int, map[string]any, string) {
	e.t.Helper()
	signer := auth.NewSigner(testKey)
	ck := &auth.Cookies{Signer: signer, Timeout: 3600, Secure: true}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if role != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookie,
			Value: signer.EncodeSession(ck.NewSession(uid, role, role, 0))})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Body.String()
}

// The record through the API: a token's records, newest first and
// paged, for whoever manages the token by the tokens list's rule.
// Token 1 is given to researcher (5), a member filed in Default, which
// gw_admin (3) administers; mod_kernel (6) is another member there.
func TestMCPReadRecordAPI(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	e.memberToken(mcpG2)
	e.webExec("INSERT INTO web_member_abilities (web_user_id, ability) VALUES (6, 'mcp_tokens')")
	for i, b := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"telegram_list_groups"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"telegram_get_group",` +
			`"arguments":{"group_id":-1002000000002}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"telegram_get_user"}}`,
	} {
		if rec := e.post(b); rec.Code != http.StatusOK {
			t.Fatalf("call %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	if err := rl.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	type read struct {
		ID       uint64  `json:"id"`
		CalledAt string  `json:"called_at"`
		OwnerID  *uint64 `json:"owner_id"`
		Client   string  `json:"client"`
		Tool     string  `json:"tool"`
		ChatIDs  []int64 `json:"chat_ids"`
		Hidden   int     `json:"hidden_chats"`
		Items    *int    `json:"items"`
		Outcome  *string `json:"outcome"`
		Error    *bool   `json:"error"`
		Duration *int64  `json:"duration_ms"`
	}
	type page struct {
		TokenID uint64  `json:"token_id"`
		Reads   []read  `json:"reads"`
		Next    *uint64 `json:"next_before"`
	}
	get := func(uid uint64, role, q string) page {
		t.Helper()
		st, _, body := e.getAs(uid, role, "/api/mcp/tokens/1/reads"+q)
		if st != http.StatusOK {
			t.Fatalf("%s%s: %d %s", role, q, st, body)
		}
		if strings.Contains(body, mcpLive[len("tgmcp_"):]) {
			t.Fatalf("the answer holds the token: %s", body)
		}
		var p page
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	describe := func(rs []read) string {
		var out []string
		for _, r := range rs {
			owner := "none"
			if r.OwnerID != nil {
				owner = fmt.Sprint(*r.OwnerID)
			}
			got := "hidden"
			if r.Items != nil && r.Outcome != nil && r.Error != nil && r.Duration != nil {
				got = fmt.Sprintf("%d %s %v", *r.Items, *r.Outcome, *r.Error)
			}
			out = append(out, fmt.Sprintf("%s %s %s %v+%d %s", owner, r.Client, r.Tool,
				r.ChatIDs, r.Hidden, got))
		}
		return strings.Join(out, "; ")
	}

	// The owner, the admin managing it and a superadmin see it all.
	const want = "5 192.0.2.7 telegram_get_user []+0 0 tool_error true; " +
		"5 192.0.2.7 telegram_get_group [-1002000000002]+0 1 ok false; " +
		"5 192.0.2.7 telegram_list_groups []+0 1 ok false"
	for _, v := range []struct {
		uid  uint64
		role string
	}{{5, "member"}, {3, "admin"}, {1, "superadmin"}} {
		p := get(v.uid, v.role, "")
		if p.TokenID != 1 || describe(p.Reads) != want || p.Next != nil {
			t.Errorf("%s: %d %s next %v\nwant %s", v.role, p.TokenID, describe(p.Reads), p.Next, want)
		}
		for _, r := range p.Reads {
			if _, err := time.Parse(time.RFC3339, r.CalledAt); err != nil {
				t.Errorf("called_at %q: %v", r.CalledAt, err)
			}
		}
	}

	// An admin managing the token that may not see a chat it named
	// (sec_lead, 4, with Rust Belajar hidden) gets the record without
	// that chat and without what the call got; the rest as they are.
	e.webExec("INSERT INTO web_admin_hidden_groups (web_user_id, group_id) VALUES (4, ?)", mcpG2)
	if got := describe(get(4, "admin", "").Reads); got != strings.Replace(want,
		"[-1002000000002]+0 1 ok false", "[]+1 hidden", 1) {
		t.Errorf("an admin with the group hidden: %s", got)
	}
	if got := describe(get(3, "admin", "").Reads); got != want {
		t.Errorf("an admin seeing the group: %s", got)
	}

	// Paged by record id.
	p1 := get(5, "member", "?limit=2")
	if len(p1.Reads) != 2 || p1.Next == nil || *p1.Next != p1.Reads[1].ID {
		t.Fatalf("first page %s next %v", describe(p1.Reads), p1.Next)
	}
	p2 := get(5, "member", fmt.Sprintf("?limit=2&before=%d", *p1.Next))
	if describe(p2.Reads) != "5 192.0.2.7 telegram_list_groups []+0 1 ok false" || p2.Next != nil {
		t.Fatalf("second page %s next %v", describe(p2.Reads), p2.Next)
	}

	// Anyone else: 404 as for an unknown token; bad parameters 400; no
	// session 401.
	for _, c := range []struct {
		uid    uint64
		role   string
		path   string
		status int
	}{
		{6, "member", "/api/mcp/tokens/1/reads", 404}, // holds mcp_tokens, does not manage it
		{7, "member", "/api/mcp/tokens/1/reads", 401}, // disabled
		{1, "superadmin", "/api/mcp/tokens/999/reads", 404},
		{1, "superadmin", "/api/mcp/tokens/x/reads", 404},
		{5, "member", "/api/mcp/tokens/1/reads?limit=0", 400},
		{5, "member", "/api/mcp/tokens/1/reads?limit=201", 400},
		{5, "member", "/api/mcp/tokens/1/reads?before=0", 400},
		{5, "member", "/api/mcp/tokens/1/reads?before=x", 400},
		{0, "", "/api/mcp/tokens/1/reads", 401},
	} {
		if st, _, body := e.getAs(c.uid, c.role, c.path); st != c.status {
			t.Errorf("%s %s: %d %s, want %d", c.role, c.path, st, body, c.status)
		}
	}

	// Without mcp_tokens the member's tokens are 404 to it too.
	e.webExec("DELETE FROM web_member_abilities WHERE web_user_id = 5")
	if st, _, _ := e.getAs(5, "member", "/api/mcp/tokens/1/reads"); st != 404 {
		t.Errorf("a member without mcp_tokens: %d", st)
	}
}
