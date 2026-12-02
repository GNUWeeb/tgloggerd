// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"strings"
	"testing"
)

// telegram_get_group's batch looks each id up once, and a group whose
// statements fail is the call's error, never a missing id: only a
// group that is not readable is missing.
func TestMCPGetGroupBatch(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	text := func(r map[string]any) string {
		t.Helper()
		c, _ := r["content"].([]any)
		if len(c) == 0 {
			t.Fatalf("no content: %v", r)
		}
		return c[0].(map[string]any)["text"].(string)
	}
	r := e.call("telegram_get_group", map[string]any{"group_ids": []any{mcpG1, mcpG1, mcpG3, mcpG1}})
	var b struct {
		Groups  []map[string]any `json:"groups"`
		Missing []int64          `json:"missing_ids"`
	}
	if err := json.Unmarshal([]byte(text(r)), &b); err != nil {
		t.Fatal(err)
	}
	if len(b.Groups) != 1 || int64(b.Groups[0]["group_id"].(float64)) != mcpG1 ||
		len(b.Missing) != 1 || b.Missing[0] != mcpG3 {
		t.Errorf("repeated ids: %s", text(r))
	}

	// One of the group's statements fails: the call fails, saying so.
	if _, err := e.lg.Exec("RENAME TABLE telegram_group_admins TO gone_admins"); err != nil {
		t.Fatal(err)
	}
	r = e.call("telegram_get_group", map[string]any{"group_ids": []any{mcpG1, mcpG3}})
	if r["isError"] != true || strings.Contains(text(r), "missing_ids") {
		t.Errorf("a failed statement: %v", r)
	}
}
