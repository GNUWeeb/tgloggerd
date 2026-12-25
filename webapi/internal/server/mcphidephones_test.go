// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// With hide_phone_numbers (decisions/2026-12-23-mcp-hide-phones.md) no
// answer of any tool holds a phone number or a key for one, nothing
// else of an answer changes, and none can be searched for.
func TestMCPPolicyHidePhones(t *testing.T) {
	t.Parallel()
	e, _ := readsEnv(t)
	const phone = "6281200000001" // Rina's, in the fixture
	answers := func() map[string]string {
		out := map[string]string{}
		for i, c := range policyCalls() {
			out[fmt.Sprintf("%s#%d", c.tool, i)] = e.rpc(i+1, "tools/call",
				map[string]any{"name": c.tool, "arguments": c.args})
		}
		return out
	}
	// The structured answer without the phone keys, wherever they are.
	var strip func(v any) any
	strip = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			delete(x, "phone_number")
			delete(x, "phone_numbers")
			for k, c := range x {
				x[k] = strip(c)
			}
		case []any:
			for i, c := range x {
				x[i] = strip(c)
			}
		}
		return v
	}
	structured := func(a string) any {
		var r struct {
			Result struct {
				IsError           bool `json:"isError"`
				StructuredContent any  `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(a), &r); err != nil {
			t.Fatal(err)
		}
		if r.Result.IsError || r.Result.StructuredContent == nil {
			t.Fatalf("no answer: %s", a)
		}
		return r.Result.StructuredContent
	}

	list := e.rpc(1, "tools/list", nil)
	before := answers()
	with := 0
	for _, a := range before {
		if strings.Contains(a, phone) {
			with++
		}
	}
	if with != 3 {
		t.Fatalf("%d answers with the number without the setting, want the 3 user tools'", with)
	}

	byPhone := func(op string, value any) map[string]any {
		return map[string]any{"filter": map[string]any{"or": []any{
			map[string]any{"field": "phone_number", "op": op, "value": value},
			map[string]any{"field": "user_id", "op": "=", "value": 1}}}}
	}
	if r := sc(e.call("telegram_get_users", byPhone("=", phone))); r["count"] != float64(1) {
		t.Fatalf("not found by number without the setting: %v", r)
	}

	e.webExec("UPDATE web_mcp_tokens SET hide_phone_numbers = 1 WHERE id = 1")
	for name, a := range answers() {
		if strings.Contains(a, phone) || strings.Contains(a, "phone_number") {
			t.Errorf("%s: a phone number: %s", name, a)
		}
		if got, was := js(structured(a)), js(strip(structured(before[name]))); got != was {
			t.Errorf("%s: more than phone numbers changed:\n got %s\n was %s", name, got, was)
		}
	}
	if got := e.rpc(1, "tools/list", nil); got != list {
		t.Error("tools/list changed")
	}

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"telegram_get_users", byPhone("=", phone), `unknown field "phone_number"`},
		{"telegram_get_users", byPhone("starts_with", "62"), `unknown field "phone_number"`},
		{"telegram_get_users", map[string]any{},
			"a filter is required: give at least one of user_id, username or a name"},
		{"telegram_get_user_history", map[string]any{"user_id": 9300000001,
			"kinds": []any{"names", "phone_numbers"}},
			`unknown kind "phone_numbers"; expected any of: names, usernames, bios, photos`},
	} {
		if got := errorText(e.call(c.tool, c.args)); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.tool, c.args, got, c.want)
		}
	}
	// The kinds that are left still pick what they name.
	r := sc(e.call("telegram_get_user_history", map[string]any{"user_id": 9300000001,
		"kinds": []any{"photos"}}))
	if len(r) != 2 || len(r["photos"].([]any)) != 2 {
		t.Errorf("photos alone: %v", r)
	}
}
