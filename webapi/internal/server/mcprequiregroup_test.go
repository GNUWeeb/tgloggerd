// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

// The chat an MCP call names (decisions/2026-12-22-mcp-require-
// group.md), on the /mcp fixtures, where mcpG1 and mcpG2 are exposed.

// errorText is the message of an isError answer, "" for any other.
func errorText(r map[string]any) string {
	if r["isError"] != true {
		return ""
	}
	c, _ := r["content"].([]any)
	if len(c) != 1 {
		return ""
	}
	s, _ := c[0].(map[string]any)["text"].(string)
	return s
}

// withArg is args with k set to v.
func withArg(args map[string]any, k string, v any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, args)
	out[k] = v
	return out
}

// groupIDTools is the tools that take group_id, from tools/list, and
// whether each requires it.
func (e *mcpEnv) groupIDTools() map[string]bool {
	e.t.Helper()
	var r struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]any `json:"properties"`
					Required   []string       `json:"required"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(e.rpc(1, "tools/list", nil)), &r); err != nil {
		e.t.Fatal(err)
	}
	out := map[string]bool{}
	for _, t := range r.Result.Tools {
		if _, ok := t.InputSchema.Properties["group_id"]; !ok {
			continue
		}
		out[t.Name] = false
		for _, k := range t.InputSchema.Required {
			out[t.Name] = out[t.Name] || k == "group_id"
		}
	}
	return out
}

// A group_id that is not an integer is an error on every tool that
// takes one, never a call that names no chat and so reads every group;
// null is no group_id.
func TestMCPGroupIDType(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	tools := e.groupIDTools()
	for _, n := range []string{"telegram_search_messages", "telegram_list_recent_messages",
		"telegram_get_group", "telegram_get_messages", "telegram_popular_words"} {
		if _, ok := tools[n]; !ok {
			t.Errorf("%s takes no group_id", n)
		}
	}
	const wrongType = "group_id must be an integer, such as -1009999999999"
	const required = "group_id is required and must be an integer"
	bad := []any{"-1002000000001", "", "Kernel Hackers ID", json.RawMessage("-1002000000001.0"),
		json.RawMessage("-1e12"), 1.5, true, false, []any{mcpG1}, map[string]any{"id": mcpG1}}
	// Every other argument is right.
	args := map[string]map[string]any{}
	for _, c := range policyCalls() {
		args[c.tool] = c.args
	}
	for tool, needs := range tools {
		for _, v := range bad {
			got := errorText(e.call(tool, withArg(args[tool], "group_id", v)))
			if got == "" {
				t.Errorf("%s with group_id %v (%T) is not refused", tool, v, v)
				continue
			}
			// The tools that cannot do without a chat keep their
			// words, whatever they check first.
			if needs || tool == "telegram_get_group" {
				if args[tool] != nil && got != required {
					t.Errorf("%s with group_id %v: %q", tool, v, got)
				}
			} else if got != wrongType {
				t.Errorf("%s with group_id %v: %q", tool, v, got)
			}
		}
	}

	// telegram_get_group reads group_ids when given, but does not let
	// a wrong group_id pass next to it; a wrong group_ids is still
	// refused in its own words.
	batch := map[string]any{"group_ids": []any{mcpG1, mcpG2}}
	for _, v := range bad {
		if got := errorText(e.call("telegram_get_group", withArg(batch, "group_id", v))); got != wrongType {
			t.Errorf("get_group with group_ids and group_id %v: %q", v, got)
		}
	}
	if got := errorText(e.call("telegram_get_group", map[string]any{"group_id": "x",
		"group_ids": []any{"x"}})); got != "group_ids must contain integers" {
		t.Errorf("get_group with both wrong: %q", got)
	}

	// null is no group_id: the answer is the one without the key,
	// every group's, and the tools that require one say so.
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"telegram_search_messages", map[string]any{"limit": 200, "include_total": true}},
		{"telegram_search_messages", map[string]any{"limit": 200, "compact": true}},
		{"telegram_list_recent_messages", map[string]any{"limit": 200}},
		{"telegram_get_group", batch},
	} {
		call := func(a map[string]any) string {
			return e.rpc(1, "tools/call", map[string]any{"name": c.tool, "arguments": a})
		}
		want := call(c.args)
		if got := call(withArg(c.args, "group_id", nil)); got != want {
			t.Errorf("%s with group_id null: %s\nwant %s", c.tool, got, want)
		}
	}
	if g := groupIDs(e.call("telegram_search_messages", map[string]any{"limit": 200,
		"group_id": nil})); len(g) != 2 {
		t.Errorf("a search with group_id null covers %v, want both groups", g)
	}
	if got := errorText(e.call("telegram_get_messages", map[string]any{"group_id": nil,
		"message_ids": []any{101 << 20}})); got != required {
		t.Errorf("get_messages with group_id null: %q", got)
	}
}

// requireGroup turns the live token's require_group_id on or off.
func (e *mcpEnv) requireGroup(on bool) {
	e.t.Helper()
	e.webExec("UPDATE web_mcp_tokens SET require_group_id = ? WHERE id = 1", on)
}

const mustNameChat = "this token must name one chat: pass group_id"

// With require_group_id a message tool called without a group_id is an
// error, whatever its filter names; everything else answers as it does
// for the same token without the setting: a call that names a chat, the
// tools that take no group_id, and an unreadable group as an empty one.
func TestMCPPolicyRequireGroup(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	e.privateChat()
	e.setScope("private", mcpTono, "group", mcpG1, "group", mcpG2)
	call := func(tool string, args map[string]any) string {
		t.Helper()
		return e.rpc(1, "tools/call", map[string]any{"name": tool, "arguments": args})
	}

	inG1 := map[string]any{"field": "group_id", "op": "=", "value": mcpG1}
	refused := []struct {
		tool string
		args map[string]any
	}{
		{"telegram_search_messages", map[string]any{}},
		{"telegram_search_messages", map[string]any{"group_id": nil, "limit": 5}},
		{"telegram_search_messages", map[string]any{"limit": 0, "include_total": true}},
		// A group in the filter is not the call's chat.
		{"telegram_search_messages", map[string]any{"filter": inG1}},
		{"telegram_search_messages", map[string]any{"filter": map[string]any{"or": []any{inG1,
			map[string]any{"field": "text", "op": "match", "value": "kernel"}}}}},
		{"telegram_list_recent_messages", map[string]any{}},
		{"telegram_list_recent_messages", map[string]any{"group_id": nil, "compact": true}},
	}
	same := []struct {
		tool string
		args map[string]any
	}{
		{"telegram_search_messages", map[string]any{"group_id": mcpG1, "include_total": true}},
		{"telegram_search_messages", map[string]any{"group_id": mcpTono}},
		{"telegram_search_messages", map[string]any{"group_id": mcpG3}},
		{"telegram_search_messages", map[string]any{"group_id": "-1002000000001"}},
		{"telegram_list_recent_messages", map[string]any{"group_id": mcpG2}},
		{"telegram_list_recent_messages", map[string]any{"group_id": mcpTono}},
		{"telegram_list_recent_messages", map[string]any{"group_id": mcpG3}},
		// Each group is named, and no message is read.
		{"telegram_get_group", map[string]any{"group_ids": []any{mcpG1, mcpG2, mcpG3}}},
		// Required by the tool itself, in its own words.
		{"telegram_get_messages", map[string]any{"message_ids": []any{101 << 20}}},
	}
	for _, c := range policyCalls() {
		if _, named := c.args["group_id"]; named || c.tool != "telegram_search_messages" &&
			c.tool != "telegram_list_recent_messages" {
			same = append(same, struct {
				tool string
				args map[string]any
			}{c.tool, c.args})
		}
	}

	// Without the setting a call that names no chat reads the scope.
	for _, c := range refused {
		if a := call(c.tool, c.args); !strings.Contains(a, `"isError":false`) {
			t.Errorf("%s %v without the policy: %s", c.tool, c.args, a)
		}
	}
	if g := groupIDs(e.call("telegram_search_messages", map[string]any{"limit": 200})); len(g) != 2 {
		t.Errorf("a search without the policy covers %v, want both groups", g)
	}
	before := make([]string, len(same))
	for i, c := range same {
		before[i] = call(c.tool, c.args)
	}
	seen := len(readRows(t, e, rl))

	e.requireGroup(true)
	for _, c := range refused {
		r := e.call(c.tool, c.args)
		if got := errorText(r); got != mustNameChat {
			t.Errorf("%s %v: %q %v", c.tool, c.args, got, r)
		}
	}
	// The read record keeps each as a call that failed and named no
	// chat.
	rows := readRows(t, e, rl)[seen:]
	if len(rows) != len(refused) {
		t.Errorf("%d records, want %d", len(rows), len(refused))
	}
	for i, r := range rows {
		if want := "|" + refused[i].tool + "|[]|0|tool_error"; !strings.HasSuffix(r, want) {
			t.Errorf("record %q, want one ending in %q", r, want)
		}
	}
	for i, c := range same {
		if got := call(c.tool, c.args); got != before[i] {
			t.Errorf("%s %v changed: %s\nwant %s", c.tool, c.args, got, before[i])
		}
	}
	// A wrong type is that error, not a missing group_id.
	if got := errorText(e.call("telegram_search_messages", map[string]any{"group_id": "-1002000000001"})); got !=
		"group_id must be an integer, such as -1009999999999" {
		t.Errorf("a string group_id: %q", got)
	}

	// Next to the other settings: a tool outside the allowlist is an
	// unknown one, before the chat is looked at, and a call that names
	// its chat sees no deleted message.
	e.setPolicy([]string{"telegram_search_messages"}, true, true)
	if a := call("telegram_list_recent_messages", map[string]any{}); !strings.Contains(a,
		`"message":"Unknown tool: telegram_list_recent_messages"`) {
		t.Errorf("a tool outside the allowlist: %s", a)
	}
	if got := errorText(e.call("telegram_search_messages", map[string]any{})); got != mustNameChat {
		t.Errorf("with the other settings: %q", got)
	}
	if n := e.count("telegram_search_messages", map[string]any{"group_id": mcpG1}); n != float64(12) {
		t.Errorf("G1 has %v messages, want its 12 live ones", n)
	}

	// Off again, the whole scope.
	e.setPolicy(nil, false, false)
	e.requireGroup(false)
	if g := groupIDs(e.call("telegram_search_messages", map[string]any{"limit": 200})); len(g) != 2 {
		t.Errorf("turned off again, a search covers %v, want both groups", g)
	}
}
