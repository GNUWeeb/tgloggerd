// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"maps"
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
