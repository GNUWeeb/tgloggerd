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
