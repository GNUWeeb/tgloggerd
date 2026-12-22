// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// telegram_message_activity over /mcp: the answer's shape, what it
// refuses, and that it goes through the gate, the policy and the read
// record as the other tools do. Its arithmetic is tested in
// internal/mcp (activity_test.go).

const activityTool = "telegram_message_activity"

func TestMCPActivity(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	ask := func(args map[string]any) string {
		t.Helper()
		r := e.call(activityTool, args)
		if r["isError"] == true {
			t.Fatalf("%v: %v", args, r)
		}
		return answerText(t, r)
	}

	// 13 messages, seven before the UTC midnight and six after it: a
	// channel post, which has no sender, and a deleted one among them.
	// The day before them is there with zeros.
	got := ask(map[string]any{"group_id": mcpG1, "bucket": "day",
		"start_date": "2026-11-13", "end_date": "2026-11-15"})
	want := `{"bucket":"day","buckets":[` +
		`{"messages":0,"senders":0,"start":1794528000,"start_local":"2026-11-13T00:00:00+00:00"},` +
		`{"messages":7,"senders":4,"start":1794614400,"start_local":"2026-11-14T00:00:00+00:00"},` +
		`{"messages":6,"senders":3,"start":1794700800,"start_local":"2026-11-15T00:00:00+00:00"}],` +
		`"count":3,"end_date":1794787199,"group_id":-1002000000001,"messages":13,` +
		`"start_date":1794528000,"utc_offset":"+00:00"}`
	if got != want {
		t.Errorf("by day:\n got %s\nwant %s", got, want)
	}
	// In Jakarta they are all of one day, whose bounds the plain dates
	// follow.
	got = ask(map[string]any{"group_id": mcpG1, "bucket": "day", "utc_offset": "+07:00",
		"start_date": "2026-11-15", "end_date": "2026-11-15"})
	want = `{"bucket":"day","buckets":[` +
		`{"messages":13,"senders":4,"start":1794675600,"start_local":"2026-11-15T00:00:00+07:00"}],` +
		`"count":1,"end_date":1794761999,"group_id":-1002000000001,"messages":13,` +
		`"start_date":1794675600,"utc_offset":"+07:00"}`
	if got != want {
		t.Errorf("by day in Jakarta:\n got %s\nwant %s", got, want)
	}
	// A bucket cut by the range keeps its own start.
	got = ask(map[string]any{"group_id": mcpG1, "bucket": "month", "utc_offset": "-03:30",
		"start_date": 1794700300, "end_date": 1794700500, "sender_user_id": 9300000002})
	want = `{"bucket":"month","buckets":[` +
		`{"messages":1,"senders":1,"start":1793503800,"start_local":"2026-11-01T00:00:00-03:30"}],` +
		`"count":1,"end_date":1794700500,"group_id":-1002000000001,"messages":1,` +
		`"start_date":1794700300,"utc_offset":"-03:30"}`
	if got != want {
		t.Errorf("by month:\n got %s\nwant %s", got, want)
	}
	// Folded: 23 and 0 o'clock, Saturday and Sunday. Nulls are
	// arguments left out.
	folded := sc(e.call(activityTool, map[string]any{"group_id": mcpG1, "bucket": "hour_of_day",
		"end_date": 1794702000, "start_date": nil, "utc_offset": nil, "sender_user_id": nil}))
	if folded["count"] != float64(24) || folded["messages"] != float64(13) ||
		folded["start_date"] != float64(1794700100) {
		t.Errorf("by hour of day: %v", folded)
	}
	for i, b := range folded["buckets"].([]any) {
		want := map[int]string{0: "map[hour:0 messages:6 senders:3]", 23: "map[hour:23 messages:7 senders:4]"}[i]
		if want == "" {
			want = fmt.Sprintf("map[hour:%d messages:0 senders:0]", i)
		}
		if fmt.Sprint(b) != want {
			t.Errorf("hour %d: %v, want %s", i, b, want)
		}
	}
	got = ask(map[string]any{"group_id": mcpG1, "bucket": "weekday", "end_date": 1794702000})
	want = `{"bucket":"weekday","buckets":[` +
		`{"messages":0,"name":"Monday","senders":0,"weekday":1},` +
		`{"messages":0,"name":"Tuesday","senders":0,"weekday":2},` +
		`{"messages":0,"name":"Wednesday","senders":0,"weekday":3},` +
		`{"messages":0,"name":"Thursday","senders":0,"weekday":4},` +
		`{"messages":0,"name":"Friday","senders":0,"weekday":5},` +
		`{"messages":7,"name":"Saturday","senders":4,"weekday":6},` +
		`{"messages":6,"name":"Sunday","senders":3,"weekday":7}],` +
		`"count":7,"end_date":1794702000,"group_id":-1002000000001,"messages":13,` +
		`"start_date":1794700100,"utc_offset":"+00:00"}`
	if got != want {
		t.Errorf("by weekday:\n got %s\nwant %s", got, want)
	}
}

func TestMCPActivityRefusals(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	const buckets = "one of: hour, day, week, month, hour_of_day, weekday"
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"bucket": "day"}, "group_id is required and must be an integer"},
		{map[string]any{"group_id": "-1002000000001", "bucket": "day"},
			"group_id is required and must be an integer"},
		{map[string]any{"group_id": mcpG1}, "bucket is required and must be " + buckets},
		{map[string]any{"group_id": mcpG1, "bucket": 1}, "bucket is required and must be " + buckets},
		{map[string]any{"group_id": mcpG1, "bucket": "year"},
			`"year" is not a bucket; expected ` + buckets},
		{map[string]any{"group_id": mcpG1, "bucket": "day", "utc_offset": "WIB"},
			`utc_offset must be a string like "+07:00", "-03:30" or "Z", from "-12:00" to "+14:00"`},
		{map[string]any{"group_id": mcpG1, "bucket": "day", "sender_user_id": "tono"},
			"sender_user_id must be an integer"},
		{map[string]any{"group_id": mcpG1, "bucket": "day", "start_date": "2026-11-16",
			"end_date": "2026-11-15"}, "start_date is after end_date"},
		// 365 days, then 1001 hours; the first message to a date far
		// from it.
		{map[string]any{"group_id": mcpG1, "bucket": "hour", "start_date": "2026-01-01",
			"end_date": "2026-12-31"}, "the range holds 8760 hours and one answer at most 1000 buckets; " +
			"use a larger bucket or a shorter range (start_date, end_date)"},
		{map[string]any{"group_id": mcpG1, "bucket": "hour", "start_date": 1794700800,
			"end_date": 1794700800 + 1000*3600}, "the range holds 1001 hours and one answer"},
		{map[string]any{"group_id": mcpG1, "bucket": "day", "end_date": "2030-01-01"},
			"the range holds 1145 days and one answer"},
		{map[string]any{"group_id": mcpG1, "bucket": "month", "start_date": "1900-01-01",
			"end_date": "2026-12-31"}, "the range holds 1524 months and one answer"},
	} {
		r := e.call(activityTool, c.args)
		if text := answerText(t, r); r["isError"] != true || !strings.HasPrefix(text, c.want) {
			t.Errorf("%v: %v %s\nwant %s", c.args, r["isError"], text, c.want)
		}
	}
	// 1000 hours are allowed, and a folded bucket any range.
	for _, args := range []map[string]any{
		{"group_id": mcpG1, "bucket": "hour", "start_date": 1794700800, "end_date": 1794700800 + 1000*3600 - 1},
		{"group_id": mcpG1, "bucket": "hour_of_day", "start_date": 0, "end_date": "2100-01-01"},
	} {
		if r := sc(e.call(activityTool, args)); r["count"] == nil {
			t.Errorf("%v is refused", args)
		}
	}
}

// A chat the token does not reach answers with no buckets, whether it
// exists or not, and as a readable group that has no messages when no
// start is given.
func TestMCPActivityUnreadable(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	const ghost, silent = int64(-1002000000099), int64(-1002000000098)
	e.lgExec("INSERT INTO telegram_groups (id, type, title, description, msg_count) " +
		"VALUES (-1002000000098, 'supergroup', 'Silent', '', 0)")
	e.lgExec("INSERT INTO telegram_public_groups (group_id) VALUES (-1002000000098)")
	answer := func(g int64, more map[string]any) string {
		t.Helper()
		args := map[string]any{"group_id": g, "bucket": "day", "end_date": 1794702000}
		for k, v := range more {
			args[k] = v
		}
		r := e.call(activityTool, args)
		return fmt.Sprint(r["isError"], " ") + strings.Replace(answerText(t, r), fmt.Sprint(g), "ID", 1)
	}
	none := `false {"bucket":"day","buckets":[],"count":0,"end_date":1794702000,"group_id":ID,` +
		`"messages":0,"start_date":1794702000,"utc_offset":"+00:00"}`
	for _, g := range []int64{mcpG3, -1002000000004, ghost, silent, mcpTono} {
		if got := answer(g, nil); got != none {
			t.Errorf("%d: %s\nwant %s", g, got, none)
		}
	}
	since := map[string]any{"start_date": 1794700000}
	none = strings.Replace(none, `"start_date":1794702000`, `"start_date":1794700000`, 1)
	for _, g := range []int64{mcpG3, -1002000000004, ghost, mcpTono} {
		if got := answer(g, since); got != none {
			t.Errorf("%d from a date: %s\nwant %s", g, got, none)
		}
	}
	// The readable one has the range's days, empty.
	if r := answer(silent, since); !strings.Contains(r, `"count":2`) || !strings.Contains(r, `"messages":0`) {
		t.Errorf("a group without messages, from a date: %s", r)
	}
	// A range that ends before the first message has nothing to begin
	// with either.
	if got, want := answer(mcpG1, map[string]any{"end_date": 1794700099}),
		strings.ReplaceAll(strings.Replace(none, "1794700000", "1794700099", 1), "1794702000", "1794700099"); got != want {
		t.Errorf("before the first message: %s\nwant %s", got, want)
	}
	// A scope without G1 makes it one of them.
	e.setScope("group", mcpG2)
	if got := answer(mcpG1, since); got != none {
		t.Errorf("out of scope: %s\nwant %s", got, none)
	}
}

// Deleted messages are counted, except for a token that does not see
// them, whose first message is then a live one.
func TestMCPActivityHideDeleted(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.lgExec("UPDATE telegram_group_messages SET deleted_at = '2026-11-15 12:00:00' WHERE id = 5001")
	args := map[string]any{"group_id": mcpG1, "bucket": "hour", "end_date": 1794702000}
	all := sc(e.call(activityTool, args))
	e.setPolicy(nil, false, true)
	live := sc(e.call(activityTool, args))
	if all["messages"] != float64(13) || all["start_date"] != float64(1794700100) ||
		live["messages"] != float64(11) || live["start_date"] != float64(1794700200) {
		t.Errorf("all %v\nlive %v", all, live)
	}
	args["sender_user_id"] = 9300000002
	if n := sc(e.call(activityTool, args))["messages"]; n != float64(3) {
		t.Errorf("Tono's live messages: %v, want 3", n)
	}
}

// A private chat in the token's scope is counted by its id, the logging
// account's own messages as its own once the account is known.
func TestMCPActivityPrivate(t *testing.T) {
	t.Parallel()
	for _, self := range []int64{mcpSelf, 0} {
		e := newMCPEnv(t, MCPConfig{})
		if self != 0 {
			e = newMCPEnvSelf(t, self)
		}
		e.privateChat()
		args := map[string]any{"group_id": mcpTono, "bucket": "day", "end_date": 1794702000}
		r := sc(e.call(activityTool, args))
		senders := 1.0
		if self != 0 {
			senders = 2
		}
		first, _ := r["buckets"].([]any)[0].(map[string]any)
		if r["messages"] != float64(2) || r["start_date"] != float64(1794700111) ||
			first["messages"] != float64(2) || first["senders"] != senders {
			t.Errorf("self %d: %v", self, r)
		}
		args["sender_user_id"] = mcpSelf
		if n := sc(e.call(activityTool, args))["messages"]; n != senders-1 {
			t.Errorf("self %d: %v messages of the logging account", self, n)
		}
	}
}

// The tool is one like any other to a token's allowlist and to the read
// record, which keeps the number of buckets.
func TestMCPActivityPolicyAndRecord(t *testing.T) {
	t.Parallel()
	e, rl := readsEnv(t)
	call := func() string {
		return e.rpc(1, "tools/call", map[string]any{"name": activityTool, "arguments": map[string]any{
			"group_id": mcpG1, "bucket": "weekday"}})
	}
	if a := call(); !strings.Contains(a, `"isError":false`) {
		t.Errorf("without a policy: %s", a)
	}
	e.setPolicy([]string{"telegram_search_messages"}, false, false)
	if a := call(); !strings.Contains(a, `"message":"Unknown tool: `+activityTool+`"`) {
		t.Errorf("not on the allowlist: %s", a)
	}
	e.setPolicy([]string{activityTool}, true, true)
	if got := e.listedTools(); !slices.Equal(got, []string{activityTool}) {
		t.Errorf("tools/list %v", got)
	}
	if a := call(); !strings.Contains(a, `"isError":false`) {
		t.Errorf("on the allowlist: %s", a)
	}
	const row = "1|1|192.0.2.7|" + activityTool + "|[-1002000000001]|"
	if got := readRows(t, e, rl); !slices.Equal(got, []string{row + "7|ok", row + "0|rpc_error", row + "7|ok"}) {
		b, _ := json.Marshal(got)
		t.Errorf("read record %s", b)
	}
}
