// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Paging telegram_search_messages through one chat by message id
// (decisions/2026-12-22-mcp-page-by-id.md) and searching the text for a
// literal piece of it (decisions/2026-12-22-mcp-text-contains.md), on
// the "mcp" fixture, whose group G1 holds the messages 101 to 113, 105
// of them deleted.

// messageNos is the stored message ids of an answer's rows, each
// without its 20 low bits, in the answer's order.
func messageNos(t *testing.T, r map[string]any) string {
	t.Helper()
	ms, ok := sc(r)["messages"].([]any)
	if !ok {
		t.Fatalf("no messages: %v", r)
	}
	ids := make([]int64, len(ms))
	for i, m := range ms {
		ids[i] = int64(m.(map[string]any)["message_id"].(float64)) >> 20
	}
	return fmt.Sprint(ids)
}

// errorText is an isError result's message, "" for any other result.
func errorText(r map[string]any) string {
	if r["isError"] != true {
		return ""
	}
	return r["content"].([]any)[0].(map[string]any)["text"].(string)
}

func where(field, op string, value any) map[string]any {
	return map[string]any{"field": field, "op": op, "value": value}
}

func allOf(conds ...any) map[string]any { return map[string]any{"and": conds} }

// byID is a search of chat g ordered by message id, with the given
// further arguments.
func byID(g int64, extra map[string]any) map[string]any {
	a := map[string]any{"group_id": g, "order_by": "message_id", "limit": 200,
		"fields": []any{"message_id"}}
	for k, v := range extra {
		a[k] = v
	}
	return a
}

func TestMCPOrderByMessageID(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	search := func(args map[string]any) map[string]any {
		t.Helper()
		return e.call("telegram_search_messages", args)
	}
	// A message sent before its neighbours by its date: the order is
	// the ids', not the dates'.
	e.lgExec("UPDATE telegram_group_messages SET date = 1794700050 WHERE id = 5010")

	mid := func(n int64) int64 { return n << 20 }
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"newest first", nil, "[113 112 111 110 109 108 107 106 105 104 103 102 101]"},
		{"oldest first", map[string]any{"order": "asc"},
			"[101 102 103 104 105 106 107 108 109 110 111 112 113]"},
		{"below an id", map[string]any{"filter": where("message_id", "<", mid(111)), "limit": 3},
			"[110 109 108]"},
		{"above an id", map[string]any{"filter": where("message_id", ">", mid(108)), "limit": 3,
			"order": "asc"}, "[109 110 111]"},
		{"between ids", map[string]any{"filter": allOf(where("message_id", ">", mid(108)),
			where("message_id", "<", mid(112)))}, "[111 110 109]"},
		{"with dates", map[string]any{"filter": allOf(where("message_id", "<", mid(112)),
			where("date", ">=", 1794700900), where("date", "<", 1794701100))}, "[109]"},
		{"with a sender", map[string]any{"filter": allOf(where("message_id", "<", mid(112)),
			where("sender_user_id", "=", 9300000002))}, "[110 108 105 102]"},
		{"offset", map[string]any{"offset": 2, "limit": 2}, "[111 110]"},
		{"a match does not turn it to relevance",
			map[string]any{"filter": where("text", "match", "kernel")},
			"[113 111 110 109 104 103 102 101]"},
	} {
		r := search(byID(mcpG1, c.args))
		if got := messageNos(t, r); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if o := sc(r)["order_by"]; o != "message_id" {
			t.Errorf("%s: order_by %v", c.name, o)
		}
	}

	// Pages by cursor, both ways, and by the oldest id seen: every
	// message once, and a short page is the end.
	for _, order := range []string{"desc", "asc"} {
		var pages []string
		args := byID(mcpG1, map[string]any{"limit": 5, "order": order})
		for len(pages) < 9 {
			r := search(args)
			pages = append(pages, messageNos(t, r))
			next := sc(r)["next_cursor"]
			if next == nil {
				break
			}
			args["cursor"] = next
		}
		want := "[[113 112 111 110 109] [108 107 106 105 104] [103 102 101]]"
		if order == "asc" {
			want = "[[101 102 103 104 105] [106 107 108 109 110] [111 112 113]]"
		}
		if got := fmt.Sprint(pages); got != want {
			t.Errorf("%s pages %s, want %s", order, got, want)
		}
	}
	var pages []string
	for below := mid(1 << 20); len(pages) < 9; {
		r := search(byID(mcpG1, map[string]any{"limit": 5, "filter": where("message_id", "<", below)}))
		pages = append(pages, messageNos(t, r))
		ms := sc(r)["messages"].([]any)
		if len(ms) < 5 {
			break
		}
		below = int64(ms[len(ms)-1].(map[string]any)["message_id"].(float64))
	}
	if got := fmt.Sprint(pages); got != "[[113 112 111 110 109] [108 107 106 105 104] [103 102 101]]" {
		t.Errorf("pages by id %s", got)
	}

	// A cursor belongs to its ordering.
	next := sc(search(byID(mcpG1, map[string]any{"limit": 5})))["next_cursor"]
	bad := byID(mcpG1, map[string]any{"cursor": next, "order_by": "date"})
	if m := errorText(search(bad)); !strings.Contains(m, `issued for order_by "message_id"`) {
		t.Errorf("the cursor under another order: %q", m)
	}

	// One chat only, named by the argument: the words of a message_id
	// condition without it.
	const perChat = "message_id is per chat; pass group_id, or use telegram_get_messages"
	for name, args := range map[string]map[string]any{
		"no group_id":       {"order_by": "message_id"},
		"null group_id":     {"order_by": "message_id", "group_id": nil},
		"only in a filter":  {"order_by": "message_id", "filter": where("group_id", "=", mcpG1)},
		"with a match, too": {"order_by": "message_id", "filter": where("text", "match", "kernel")},
	} {
		if m := errorText(search(args)); m != perChat {
			t.Errorf("%s: %q", name, m)
		}
	}
	if m := errorText(search(map[string]any{"order_by": 5})); m !=
		`"order_by" must be a string: date, edit_date, deleted_at or message_id` {
		t.Errorf("order_by 5: %q", m)
	}

	// A group out of reach is an empty one.
	r := search(byID(mcpG3, map[string]any{"include_total": true}))
	if messageNos(t, r) != "[]" || sc(r)["total"] != float64(0) || r["isError"] != false {
		t.Errorf("an unexposed group: %v", r)
	}

	// Hidden deleted messages are skipped, without a hole in the page.
	e.setPolicy([]string{"telegram_search_messages"}, false, true)
	r = search(byID(mcpG1, map[string]any{"limit": 3, "include_total": true,
		"filter": where("message_id", "<", mid(107))}))
	if got := messageNos(t, r); got != "[106 104 103]" || sc(r)["total"] != float64(5) {
		t.Errorf("hide deleted: %s of %v", got, sc(r)["total"])
	}

	// A private chat in the token's scope.
	e.setPolicy(nil, false, false)
	e.privateChat()
	if got := messageNos(t, search(byID(mcpTono, nil))); got != "[2 1]" {
		t.Errorf("private chat: %s", got)
	}
	if got := messageNos(t, search(byID(mcpTono, map[string]any{"order": "asc",
		"filter": where("message_id", ">", mid(1))}))); got != "[2]" {
		t.Errorf("private chat, above an id: %s", got)
	}
}

// The chats the plan tests add: pagingChat and busyChat, exposed, with
// one message each in turn.
const (
	pagingChat = int64(-1002000000021)
	busyChat   = int64(-1002000000022)
	pagingRows = 3000
)

// pagingChats stores pagingRows messages in each of pagingChat and
// busyChat, one every 1000 seconds in turn, the last at end, and the
// same of Tono's private chat. Message n of each has the stored id
// n<<20.
func (e *mcpEnv) pagingChats(end int64) {
	e.t.Helper()
	for _, g := range []int64{pagingChat, busyChat} {
		e.lgExec("INSERT INTO telegram_groups (id, type, title, description) "+
			"VALUES (?, 'supergroup', 'Paging', '')", g)
		e.lgExec("INSERT INTO telegram_public_groups (group_id) VALUES (?)", g)
		e.lgExec("INSERT /*+ SET_VAR(cte_max_recursion_depth = 100000) */ INTO "+
			"telegram_group_messages (chat_id, message_id, sender_user_id, date, content_type, text) "+
			"WITH RECURSIVE s AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM s WHERE n < ?) "+
			"SELECT ?, n << 20, 9300000001, ? - (? - n) * 1000, 'text', CONCAT('note ', n) FROM s",
			pagingRows, g, end, pagingRows)
	}
	e.lgExec("INSERT /*+ SET_VAR(cte_max_recursion_depth = 100000) */ INTO "+
		"telegram_private_messages (chat_id, message_id, sender_id, date, content_type, text) "+
		"WITH RECURSIVE s AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM s WHERE n < ?) "+
		"SELECT ?, n << 20, ?, ? - (? - n) * 1000, 'text', CONCAT('note ', n) FROM s",
		pagingRows, mcpTono, mcpTono, end, pagingRows)
	e.analyzeMessages()
}

// rowsRead is the number of rows MySQL walked, along any index, on the
// connections to this test's logger database while run ran, the walks
// inside derived tables included (a statement's ROWS_EXAMINED leaves
// those out).
func (e *mcpEnv) rowsRead(run func()) int64 {
	e.t.Helper()
	walked := func() (n int64) {
		e.t.Helper()
		if err := e.lg.QueryRow("SELECT COALESCE(SUM(s.VARIABLE_VALUE), 0) " +
			"FROM performance_schema.status_by_thread s " +
			"JOIN performance_schema.threads t ON t.THREAD_ID = s.THREAD_ID " +
			"WHERE t.PROCESSLIST_DB = DATABASE() AND t.PROCESSLIST_ID <> CONNECTION_ID() " +
			"AND s.VARIABLE_NAME IN ('Handler_read_next', 'Handler_read_prev')").Scan(&n); err != nil {
			e.t.Fatalf("rows read: %v", err)
		}
		return n
	}
	before := walked()
	run()
	return walked() - before
}

// A page by message id reads about as many rows as it returns, however
// old it is, in both directions, with a cursor, with hidden deleted
// messages and in a private chat; the page by date with the same bound
// reads the messages above it as well.
func TestMCPPageByIDReadsThePage(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.pagingChats(1794700000)
	old := int64(1500) << 20
	read := func(args map[string]any, want string) int64 {
		t.Helper()
		return e.rowsRead(func() {
			if got := messageNos(t, e.call("telegram_search_messages", args)); got != want {
				t.Errorf("%v: %s, want %s", args, got, want)
			}
		})
	}
	// Ten rows, and a few more for the names shown with each.
	const most = 100
	below := map[string]any{"limit": 10, "filter": where("message_id", "<", old)}
	down, up := "[1499 1498 1497 1496 1495 1494 1493 1492 1491 1490]",
		"[1501 1502 1503 1504 1505 1506 1507 1508 1509 1510]"
	for i := 0; i < 2; i++ {
		if n := read(byID(pagingChat, below), down); n > most {
			t.Errorf("below an old id: %d rows read for 10", n)
		}
		if n := read(byID(pagingChat, map[string]any{"limit": 10, "order": "asc",
			"filter": where("message_id", ">", old)}), up); n > most {
			t.Errorf("above an old id: %d rows read for 10", n)
		}
		// With a window of dates that holds the page.
		if n := read(byID(pagingChat, map[string]any{"limit": 10, "filter": allOf(
			where("message_id", "<", old), where("date", ">=", 1794700000-2000*1000))}), down); n > most {
			t.Errorf("with dates: %d rows read for 10", n)
		}
		page := sc(e.call("telegram_search_messages", byID(pagingChat, map[string]any{"limit": 1,
			"filter": where("message_id", "=", old)})))
		if n := read(byID(pagingChat, map[string]any{"limit": 10, "cursor": page["next_cursor"]}),
			down); n > most {
			t.Errorf("after a cursor: %d rows read for 10", n)
		}
		// The second time under hide deleted.
		e.setPolicy(nil, false, true)
	}
	e.setPolicy(nil, false, false)
	byDate := byID(pagingChat, below)
	byDate["order_by"] = "date"
	if n := read(byDate, down); n < 1000 {
		t.Errorf("by date: only %d rows read, so the counts above prove nothing", n)
	}
	e.setScope("private", mcpTono)
	if n := read(byID(mcpTono, below), down); n > most {
		t.Errorf("private chat: %d rows read for 10", n)
	}
}

// inWindow is a filter for the messages of the fixture's hour that
// conds hold for.
func inWindow(conds ...any) map[string]any {
	return allOf(append([]any{where("date", "between", []any{1794700000, 1794703600})}, conds...)...)
}

// contains on the text finds a literal piece of it, whatever its
// length, case, accents or script, in one chat and one range of dates.
func TestMCPTextContains(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.lgExec("INSERT INTO telegram_group_messages (id, chat_id, message_id, sender_user_id, date, "+
		"content_type, text) VALUES "+
		"(6001, ?, 120 << 20, 9300000001, 1794702000, 'text', 'gw ke sana ya'), "+
		"(6002, ?, 121 << 20, 9300000002, 1794702001, 'text', ?), "+
		"(6003, ?, 122 << 20, 9300000001, 1794702002, 'text', ?), "+
		"(6004, ?, 123 << 20, 9300000001, 1794702003, 'text', ?), "+
		"(6005, ?, 124 << 20, 9300000001, 1794702004, 'photo', NULL)",
		mcpG1, mcpG1, "\u3053\u308c\u306f\u65e5\u672c\u8a9e\u306e\u6587\u7ae0\u3067\u3059",
		mcpG1, "Caf\u00e9 D\u00c9J\u00c0 vu", mcpG1, `100% sure_thing \ back`, mcpG1)
	search := func(g int64, filter map[string]any, extra map[string]any) map[string]any {
		t.Helper()
		a := map[string]any{"group_id": g, "filter": filter, "fields": []any{"message_id"}}
		for k, v := range extra {
			a[k] = v
		}
		return e.call("telegram_search_messages", a)
	}
	has := func(v string) map[string]any { return where("text", "contains", v) }
	for _, c := range []struct {
		name   string
		filter map[string]any
		extra  map[string]any
		want   string
	}{
		{"two letters", inWindow(has("gw")), nil, "[120]"},
		{"another case", inWindow(has("GW KE")), nil, "[120]"},
		{"one letter", inWindow(has("%")), nil, "[123]"},
		{"Japanese", inWindow(has("\u672c\u8a9e")), nil, "[121]"},
		{"katakana for hiragana", inWindow(has("\u30b3\u30ec")), nil, "[121]"},
		{"no accents", inWindow(has("e deja")), nil, "[122]"},
		{"accents not in the text", inWindow(has("\u011dw")), nil, "[120]"},
		{"a literal _", inWindow(has("e_t")), nil, "[123]"},
		{"a literal backslash", inWindow(has(`g \ b`)), nil, "[123]"},
		{"quotes and signs are text", inWindow(has(`+"gw"`)), nil, "[]"},
		{"inside a word, newest first", inWindow(has("erne")), nil,
			"[113 111 110 109 104 103 102 101]"},
		{"several", inWindow(has("kern"), has("panic")), nil, "[103 102 101]"},
		{"either", inWindow(map[string]any{"or": []any{has("gw"), has("meetup")}}), nil, "[120 109 106]"},
		{"not, a message without text too",
			inWindow(where("date", ">=", 1794701200), map[string]any{"not": has("a")}), nil, "[124 121]"},
		{"outside the dates", allOf(has("gw"), where("date", "between", []any{1794700000, 1794701900})),
			nil, "[]"},
		{"oldest first", inWindow(has("panic")), map[string]any{"order": "asc"}, "[101 102 103]"},
		{"by message id", inWindow(has("panic"), where("message_id", "<", 103<<20)),
			map[string]any{"order_by": "message_id"}, "[102 101]"},
		{"by edit date", inWindow(has("patch")), map[string]any{"order_by": "edit_date", "limit": 1},
			"[103]"},
		{"by deletion date", inWindow(has("oops")), map[string]any{"order_by": "deleted_at"}, "[105]"},
		{"with a match, by date", inWindow(has("rel"), where("text", "match", "kernel")),
			map[string]any{"order_by": "date"}, "[110]"},
		{"or a match", inWindow(map[string]any{"or": []any{has("gw"),
			where("text", "match", "scheduler")}}), map[string]any{"order_by": "date"}, "[120 113 106]"},
	} {
		args := map[string]any{"include_total": true}
		for k, v := range c.extra {
			args[k] = v
		}
		r := search(mcpG1, c.filter, args)
		if m := errorText(r); m != "" {
			t.Errorf("%s: %s", c.name, m)
			continue
		}
		if got := messageNos(t, r); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if n := float64(len(strings.Fields(c.want))); c.want != "[]" && sc(r)["total"] != n &&
			c.extra["limit"] == nil {
			t.Errorf("%s: total %v, want %v", c.name, sc(r)["total"], n)
		}
		if o := sc(r)["order_by"]; c.extra["order_by"] == nil && o != "date" {
			t.Errorf("%s: order_by %v", c.name, o)
		}
	}
	// A match beside it still gives the relevance order.
	r := search(mcpG1, inWindow(has("rel"), where("text", "match", "kernel")), nil)
	if messageNos(t, r) != "[110]" || sc(r)["order_by"] != "relevance" {
		t.Errorf("with a match: %v", r)
	}

	// Pages by cursor, by date and by message id.
	for _, by := range []string{"date", "message_id"} {
		var pages []string
		args := map[string]any{"limit": 3, "order_by": by}
		for len(pages) < 9 {
			r := search(mcpG1, inWindow(has("kern")), args)
			pages = append(pages, messageNos(t, r))
			if args["cursor"] = sc(r)["next_cursor"]; args["cursor"] == nil {
				break
			}
		}
		if got := fmt.Sprint(pages); got != "[[113 111 110] [109 104 103] [102 101]]" {
			t.Errorf("pages by %s: %s", by, got)
		}
	}

	// An open range ends now.
	e.lgExec("INSERT INTO telegram_group_messages (id, chat_id, message_id, sender_user_id, date, "+
		"content_type, text) VALUES (6006, ?, 130 << 20, 9300000001, UNIX_TIMESTAMP() - 30, 'text', "+
		"'ok gas')", mcpG1)
	now := time.Now().Unix()
	if got := messageNos(t, search(mcpG1, allOf(has("ok g"), where("date", ">=", now-92*86400)), nil)); got != "[130]" {
		t.Errorf("an open range: %s", got)
	}

	// Refused, saying what to add, whatever the group.
	const (
		noChat  = "pass its id as the call's group_id"
		noStart = "the whole filter needs a start date"
		tooLong = "searches at most 92 days per call"
		noOp    = `field "text" is a full-text field; its operators are "match" and "contains"`
	)
	for _, g := range []int64{mcpG1, mcpG3} {
		for _, c := range []struct {
			name   string
			filter map[string]any
			extra  map[string]any
			want   string
		}{
			{"no group_id", inWindow(has("gw")), map[string]any{"group_id": nil}, noChat},
			{"group_id in the filter", inWindow(has("gw"), where("group_id", "=", g)),
				map[string]any{"group_id": nil}, noChat},
			{"no dates", has("gw"), nil, noStart},
			{"no start", allOf(has("gw"), where("date", "<", 1794703600)), nil, noStart},
			{"dates under or", map[string]any{"or": []any{has("gw"), where("date", ">=", now)}}, nil, noStart},
			{"a long range", allOf(has("gw"), where("date", "between",
				[]any{"2026-08-01", "2026-11-01"})), nil, tooLong},
			{"an open one", allOf(has("gw"), where("date", ">=", now-93*86400)), nil, tooLong},
			{"five", inWindow(has("a"), has("b"), has("c"), has("d"), has("e")), nil,
				`at most 4 "contains" conditions`},
			{"empty", inWindow(has("")), nil, `"contains" needs at least 1 character`},
			{"not_contains", inWindow(where("text", "not_contains", "gw")), nil, noOp},
			{"starts_with", inWindow(where("text", "starts_with", "gw")), nil, noOp},
		} {
			if m := errorText(search(g, c.filter, c.extra)); !strings.Contains(m, c.want) {
				t.Errorf("group %d, %s: %q, want %q", g, c.name, m, c.want)
			}
		}
	}

	// A group out of reach is an empty one.
	r = search(mcpG3, inWindow(has("secret")), map[string]any{"include_total": true})
	if errorText(r) != "" || messageNos(t, r) != "[]" || sc(r)["total"] != float64(0) {
		t.Errorf("an unexposed group: %v", r)
	}

	// Hidden deleted messages, for a token limited to the search.
	e.setPolicy([]string{"telegram_search_messages"}, false, true)
	r = search(mcpG1, inWindow(has("oops")), map[string]any{"include_total": true})
	if messageNos(t, r) != "[]" || sc(r)["total"] != float64(0) {
		t.Errorf("hide deleted: %v", r)
	}
	e.setPolicy(nil, false, false)

	// A private chat in the token's scope.
	e.privateChat()
	r = search(mcpTono, inWindow(has("in tod")), map[string]any{"include_total": true})
	if messageNos(t, r) != "[2]" || sc(r)["total"] != float64(1) {
		t.Errorf("private chat: %v", r)
	}
	if m := errorText(search(mcpTono, has("today"), nil)); !strings.Contains(m, noStart) {
		t.Errorf("private chat, no dates: %q", m)
	}
}

// A search with contains reads the chat's messages of the range and no
// others, for a value that is nowhere and a page of one, which make
// another index look cheaper: not the other chats' messages of those
// dates, and not the chat's messages of other dates. The same for the
// total and in a private chat.
func TestMCPTextContainsReadsTheRange(t *testing.T) {
	t.Parallel()
	const end, inRange = int64(1794700000), 400
	e := newMCPEnv(t, MCPConfig{})
	e.pagingChats(end)
	e.setScope("group", pagingChat, "private", mcpTono)
	dates := where("date", ">=", end-(inRange-1)*1000)
	until := where("date", "<=", end)
	nowhere := where("text", "contains", "xq")
	match := where("text", "match", "absentword")
	for _, g := range []int64{pagingChat, mcpTono} {
		for name, args := range map[string]map[string]any{
			"by date":              {"limit": 1},
			"by date, oldest":      {"limit": 1, "order": "asc"},
			"by message id":        {"limit": 1, "order_by": "message_id"},
			"by edit date":         {"limit": 1, "order_by": "edit_date"},
			"the total":            {"limit": 0, "include_total": true},
			"or a match":           {"limit": 1, "filter": allOf(dates, until, map[string]any{"or": []any{nowhere, match}})},
			"or a match, by id":    {"limit": 1, "order_by": "message_id", "filter": allOf(dates, until, map[string]any{"or": []any{nowhere, match}})},
			"or a match, in total": {"limit": 0, "include_total": true, "filter": allOf(dates, until, map[string]any{"or": []any{nowhere, match}})},
		} {
			a := map[string]any{"group_id": g, "filter": allOf(dates, until, nowhere)}
			for k, v := range args {
				a[k] = v
			}
			n := e.rowsRead(func() {
				r := e.call("telegram_search_messages", a)
				if m := errorText(r); m != "" || sc(r)["count"] != float64(0) {
					t.Errorf("chat %d, %s: %v", g, name, r)
				}
			})
			if n < inRange || n > inRange+20 {
				t.Errorf("chat %d, %s: %d rows read, the range has %d", g, name, n, inRange)
			}
		}
	}
}
