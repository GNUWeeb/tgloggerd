// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// The policy of an MCP token through the token administration
// (decisions/2026-12-21-mcp-token-policy.md,
// 2026-12-22-mcp-require-group.md), in adminEnv: set when minting or by
// PATCH, checked before anything is written, shown in the tokens list,
// audited when it changes, and what /mcp then enforces.
func TestMcpTokenPolicyAPI(t *testing.T) {
	t.Parallel()
	e := newAdminEnv(t)
	if _, err := e.app.Exec("INSERT INTO web_member_abilities (web_user_id, ability) " +
		"VALUES (5, 'mcp_tokens')"); err != nil {
		t.Fatal(err)
	}
	type policy struct {
		Tools             []string `json:"tools"`
		NoFileURLs        bool     `json:"no_file_urls"`
		HideDeleted       bool     `json:"hide_deleted"`
		RequireGroupID    bool     `json:"require_group_id"`
		LinkUnstoredFiles bool     `json:"link_unstored_files"`
		HidePhoneNumbers  bool     `json:"hide_phone_numbers"`
	}
	type props struct {
		Tokens []struct {
			ID     uint64 `json:"id"`
			Policy policy `json:"policy"`
		} `json:"tokens"`
		ToolOptions []string `json:"tool_options"`
	}
	list := func(role string) props {
		t.Helper()
		st, pg := e.page(role, "/mcp-admin/tokens")
		if st != 200 {
			t.Fatalf("%s tokens page %d %v", role, st, pg)
		}
		var p props
		raw, _ := json.Marshal(pg["props"])
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	listed := func(role string, id uint64) string {
		t.Helper()
		for _, tk := range list(role).Tokens {
			if tk.ID == id {
				b, _ := json.Marshal(tk.Policy)
				return string(b)
			}
		}
		t.Fatalf("%s does not list token %d", role, id)
		return ""
	}
	stored := func(id uint64) string {
		t.Helper()
		return e.appOne("SELECT CONCAT_WS('|', COALESCE(allowed_tools, 'NULL'), no_file_urls, hide_deleted, "+
			"require_group_id, link_unstored_files, hide_phone_numbers) FROM web_mcp_tokens WHERE id = ?", id)
	}
	patch := func(status int, role string, id uint64, body map[string]any) map[string]any {
		t.Helper()
		return e.want(status, role, "PATCH", fmt.Sprintf("/api/mcp/tokens/%d", id), body)
	}
	const search, groups = "telegram_search_messages", "telegram_list_groups"

	// The options are every tool, in the order of tools/list.
	if got := list("member").ToolOptions; !slices.Equal(got, allMCPTools) {
		t.Errorf("tool_options %v", got)
	}

	// Minted without a policy: the defaults, shown as such, no audit
	// row for it.
	plain := uint64(e.want(201, "superadmin", "POST", "/api/mcp/tokens",
		map[string]any{"name": "plain"})["id"].(float64))
	if got := stored(plain); got != "NULL|0|0|0|0|0" {
		t.Errorf("stored %q", got)
	}
	if got := listed("superadmin", plain); got != `{"tools":[],"no_file_urls":false,"hide_deleted":false,`+
		`"require_group_id":false,"link_unstored_files":false,"hide_phone_numbers":false}` {
		t.Errorf("listed %s", got)
	}

	// A member mints its own with a policy: each tool once, in the
	// order of tools/list.
	b := e.want(201, "member", "POST", "/api/mcp/tokens", map[string]any{"name": "reader",
		"policy": map[string]any{"tools": []any{search, groups, search}, "no_file_urls": true,
			"hide_deleted": true, "require_group_id": true, "link_unstored_files": true, "hide_phone_numbers": true}})
	id := uint64(b["id"].(float64))
	tok := b["token"].(string)
	if got := stored(id); got != `["telegram_list_groups", "telegram_search_messages"]|1|1|1|1|1` {
		t.Errorf("stored %q", got)
	}
	want := `{"tools":["telegram_list_groups","telegram_search_messages"],"no_file_urls":true,"hide_deleted":true,` +
		`"require_group_id":true,"link_unstored_files":true,"hide_phone_numbers":true}`
	if got := listed("member", id); got != want {
		t.Errorf("listed %s", got)
	}
	if got := listed("superadmin", id); got != want {
		t.Errorf("listed to a superadmin %s", got)
	}

	// /mcp enforces it: tools/list has the two tools, another is an
	// unknown one, and a search has to name its chat.
	mcpPost := func(body string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("/mcp %d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if a := mcpPost(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); strings.Count(a, `"name":`) != 2 ||
		!strings.Contains(a, `"name":"telegram_list_groups"`) || !strings.Contains(a, `"name":"telegram_search_messages"`) {
		t.Errorf("tools/list %s", a)
	}
	if a := mcpPost(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"telegram_get_user",` +
		`"arguments":{"user_id":9299000001}}}`); a != `{"error":{"code":-32602,"message":"Unknown tool: `+
		`telegram_get_user"},"id":2,"jsonrpc":"2.0"}` {
		t.Errorf("get_user %s", a)
	}
	searchAll := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"telegram_search_messages"}}`
	if a := mcpPost(searchAll); a != `{"id":3,"jsonrpc":"2.0","result":{"content":[{"text":`+
		`"this token must name one chat: pass group_id","type":"text"}],"isError":true}}` {
		t.Errorf("a search that names no chat %s", a)
	}

	// A tool /mcp does not have is refused, and nothing is written:
	// not the token, not a name given with it.
	before := e.appOne("SELECT COUNT(*) FROM web_mcp_tokens")
	st, bd, _ := e.call("superadmin", "POST", "/api/mcp/tokens", map[string]any{"name": "x",
		"policy": map[string]any{"tools": []any{search, "telegram_send_message"}}})
	if st != 400 || bd["error"] != "bad_request" || !strings.Contains(fmt.Sprint(bd["message"]), "telegram_send_message") {
		t.Errorf("unknown tool: %d %v", st, bd)
	}
	if e.appOne("SELECT COUNT(*) FROM web_mcp_tokens") != before {
		t.Error("a token was minted with an unknown tool")
	}
	patch(400, "member", id, map[string]any{"name": "renamed", "policy": map[string]any{"tools": []any{"nope"}}})
	if got := e.appOne("SELECT name FROM web_mcp_tokens WHERE id = ?", id); got != "reader" {
		t.Errorf("renamed to %q by a refused PATCH", got)
	}
	if got := stored(id); got != `["telegram_list_groups", "telegram_search_messages"]|1|1|1|1|1` {
		t.Errorf("a refused PATCH stored %q", got)
	}

	// PATCH replaces the policy as a whole, without a name; the same
	// policy again changes nothing.
	patch(204, "member", id, map[string]any{"policy": map[string]any{"tools": []any{search},
		"hide_deleted": true}})
	if got := stored(id); got != `["telegram_search_messages"]|0|1|0|0|0` {
		t.Errorf("patched %q", got)
	}
	patch(204, "member", id, map[string]any{"policy": map[string]any{"tools": []any{search},
		"hide_deleted": true}})
	if a := mcpPost(searchAll); !strings.Contains(a, `"isError":false`) {
		t.Errorf("a search that names no chat, the setting dropped: %s", a)
	}
	// An admin may set the policy of a member's token it manages.
	patch(204, "admin", id, map[string]any{"policy": map[string]any{}, "name": "reader2"})
	if got := stored(id); got != "NULL|0|0|0|0|0" {
		t.Errorf("emptied %q", got)
	}
	if got := e.appOne("SELECT name FROM web_mcp_tokens WHERE id = ?", id); got != "reader2" {
		t.Errorf("name %q", got)
	}
	// One switch alone is a change.
	for range 2 {
		patch(204, "admin", id, map[string]any{"policy": map[string]any{"require_group_id": true}})
	}
	if got := stored(id); got != "NULL|0|0|1|0|0" {
		t.Errorf("require_group_id alone %q", got)
	}
	// Without name, scope or policy a name is still wanted.
	patch(400, "member", id, map[string]any{})
	// Every tool ticked does not fit the audit row: the tool names are
	// cut, the switches are not.
	all := make([]any, len(allMCPTools))
	for i, n := range allMCPTools {
		all[i] = n
	}
	every := uint64(e.want(201, "superadmin", "POST", "/api/mcp/tokens", map[string]any{"name": "all",
		"policy": map[string]any{"tools": all, "no_file_urls": true, "hide_deleted": true,
			"require_group_id": true, "link_unstored_files": true, "hide_phone_numbers": true}})["id"].(float64))

	var audits []string
	for _, a := range e.audits() {
		if strings.Contains(a, "mcp_token_policy") {
			audits = append(audits, a)
		}
	}
	wantAudits := []string{
		fmt.Sprintf("5 mcp_token_policy token %d: no file URLs; hide deleted; require group_id; link unstored files; hide phone numbers; "+
			"tools telegram_list_groups, telegram_search_messages", id),
		fmt.Sprintf("5 mcp_token_policy token %d: hide deleted; tools telegram_search_messages", id),
		fmt.Sprintf("3 mcp_token_policy token %d: every tool", id),
		fmt.Sprintf("3 mcp_token_policy token %d: require group_id; every tool", id),
		fmt.Sprintf("1 mcp_token_policy token %d: no file URLs; hide deleted; require group_id; link unstored files; hide phone numbers; tools "+
			"telegram_count_user_messages, telegram_get_group, ", every),
	}
	if last := len(wantAudits) - 1; len(audits) == len(wantAudits) && strings.HasPrefix(audits[last], wantAudits[last]) {
		audits[last] = wantAudits[last]
	}
	if strings.Join(audits, "\n") != strings.Join(wantAudits, "\n") {
		t.Errorf("audit\n%s\nwant\n%s", strings.Join(audits, "\n"), strings.Join(wantAudits, "\n"))
	}
	// No token in any audit row.
	for _, a := range e.audits() {
		if strings.Contains(a, tok[len("tgmcp_"):]) {
			t.Errorf("an audit row holds the token: %s", a)
		}
	}
}
