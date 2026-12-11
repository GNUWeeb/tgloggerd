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

// A reply's message id is emitted only for a reply within the row's own
// chat; a reply to another chat says only that it is one, so its id is
// never read as a message of this chat.
func TestMCPReplies(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	r := e.call("telegram_get_messages", map[string]any{"group_id": mcpG1,
		"message_ids": []any{102 << 20, 112 << 20}, "fields": []any{"reply_to_message_id"}})
	c, _ := r["content"].([]any)
	if len(c) == 0 {
		t.Fatalf("no content: %v", r)
	}
	var b struct {
		Found []map[string]any `json:"found"`
	}
	text := c[0].(map[string]any)["text"].(string)
	if err := json.Unmarshal([]byte(text), &b); err != nil {
		t.Fatal(err)
	}
	got := map[float64]map[string]any{}
	for _, m := range b.Found {
		got[m["message_id"].(float64)] = m
	}
	same, cross := got[102<<20], got[112<<20]
	if same == nil || same["reply_to_message_id"] != float64(101<<20) || same["reply_is_cross_chat"] != nil {
		t.Errorf("same-chat reply: %v", same)
	}
	if cross == nil || cross["reply_is_cross_chat"] != true || cross["reply_to_message_id"] != nil {
		t.Errorf("cross-chat reply: %v", cross)
	}
	if strings.Contains(text, "315621376") {
		t.Errorf("the other chat's message id is answered: %s", text)
	}
}
