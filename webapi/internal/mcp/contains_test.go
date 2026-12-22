// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func textContains(v string) string {
	b, _ := json.Marshal(v)
	return `{"field":"text","op":"contains","value":` + string(b) + `}`
}

func parseArg(t *testing.T, s string) any {
	t.Helper()
	v, err := decode([]byte(s))
	if err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return v
}

func TestContainsCompile(t *testing.T) {
	t.Parallel()
	for in, bind := range map[string]string{
		"ke":        "%ke%",
		"50%_\\":    `%50\%\_\\%`,
		"\u65e5":    "%\u65e5%",
		`"a" +b -c`: `%"a" +b -c%`,
	} {
		got, err := compile(msgSchema, parseArg(t, textContains(in)))
		if err != nil || got.sql != `(COALESCE(m.text, '') LIKE ? ESCAPE '\\')` ||
			len(got.binds) != 1 || got.binds[0] != bind || got.contains != 1 || got.ftExpr != "" {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	// Beside a match, which alone drives the relevance order.
	got, err := compile(msgSchema, parseArg(t, `{"and":[`+textContains("ke")+
		`,{"field":"text","op":"match","value":"kernel"}]}`))
	if err != nil || got.contains != 1 || got.ftValue != "kernel" || len(got.binds) != 2 {
		t.Errorf("with a match: %+v %v", got, err)
	}

	list := func(n int) string {
		return `{"or":[` + strings.TrimSuffix(strings.Repeat(textContains("ke")+",", n), ",") + `]}`
	}
	if got, err := compile(msgSchema, parseArg(t, list(4))); err != nil || got.contains != 4 {
		t.Errorf("four: %+v %v", got, err)
	}
	for in, msg := range map[string]string{
		list(5):                                                `at most 4 "contains" conditions on a full-text field`,
		textContains(""):                                       `"contains" needs at least 1 character`,
		textContains(strings.Repeat("x", 513)):                 `value for "text" is too long (max 512)`,
		`{"field":"text","op":"contains"}`:                     `"contains" needs a value`,
		`{"field":"text","op":"contains","value":5}`:           `field "text" needs a string`,
		`{"field":"text","op":"not_contains","value":"kern"}`:  `its operators are "match" and "contains"`,
		`{"field":"text","op":"starts_with","value":"kernel"}`: `its operators are "match" and "contains"`,
	} {
		if _, err := compile(msgSchema, parseArg(t, in)); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%.80s: %v, want %q", in, err, msg)
		}
	}
}

// Which filters may use contains: the dates must bound the whole
// filter, from a start, over at most 92 days.
func TestContainsRange(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)
	const (
		inChat  = "the call's group_id"
		start   = "the whole filter needs a start date"
		tooLong = "at most 92 days per call"
	)
	day := int64(86400)
	n := now.Unix()
	date := func(op string, v any) string {
		b, _ := json.Marshal(v)
		return fmt.Sprintf(`{"field":"date","op":%q,"value":%s}`, op, b)
	}
	and := func(nodes ...string) string { return `{"and":[` + strings.Join(nodes, ",") + `]}` }
	or := func(nodes ...string) string { return `{"or":[` + strings.Join(nodes, ",") + `]}` }
	not := func(node string) string { return `{"not":` + node + `}` }
	c := textContains("ke")
	for _, x := range []struct{ in, want string }{
		{c, start},
		{and(c, date("<", n)), start},
		{and(c, date("<=", "2026-12-20")), start},
		{and(c, date("!=", "2026-12-20")), start},
		{and(c, date("in", []any{"2026-12-20"})), start},
		{and(c, `{"field":"date","op":"is_not_null"}`), start},
		{and(c, `{"field":"edit_date","op":">=","value":"2026-12-20"}`), start},
		{or(c, date(">=", "2026-12-20")), start},
		{and(c, or(date(">=", "2026-12-20"), date("=", "2026-12-20"))), start},
		{and(c, not(date("<", "2026-12-20"))), start},
		{not(and(c, date(">=", "2026-12-20"))), start},

		{and(c, date(">=", n-day)), ""},
		{and(c, date(">", "2026-12-20")), ""},
		{and(c, date("=", "2026-01-31")), ""},
		{and(c, `{"field":"date","value":"2026-01-31"}`), ""},
		{and(date(">=", n-day), or(c, `{"field":"deleted","op":"=","value":true}`)), ""},
		{and(date(">=", n-day), not(c)), ""},
		{and(c, and(and(date(">=", "2026-01-01")), date("<", "2026-02-01"))), ""},
		{and(c, date("between", []any{"2026-01-01", "2026-01-31"})), ""},
		// The narrowest of several counts.
		{and(c, date(">=", 0), date(">=", "2026-12-01")), ""},
		{and(c, date(">=", "2026-01-01"), date("<=", n), date("<=", "2026-01-31")), ""},

		// 92 days, whole ones, and by the second; an open range takes
		// a minute more.
		{and(c, date("between", []any{"2026-07-01", "2026-09-30"})), ""},
		{and(c, date("between", []any{"2026-07-01", "2026-10-01"})), tooLong},
		{and(c, date(">=", int64(1e9)), date("<=", 1e9+92*day)), ""},
		{and(c, date(">=", int64(1e9)), date("<=", 1e9+92*day+1)), tooLong},
		{and(c, date(">", int64(1e9)), date("<", 1e9+92*day+2)), ""},
		{and(c, date(">=", n-92*day-60)), ""},
		{and(c, date(">=", n-92*day-61)), tooLong},
		{and(c, date(">=", n-92*day), date("<", n+400*day)), ""},
		{and(c, date(">=", 0)), tooLong},
		{and(c, date(">=", -1<<63+1)), tooLong},
		{and(c, date(">=", -1<<63+1), date("<", -1<<62)), tooLong},

		// Nothing can match: nothing to read.
		{and(c, date(">=", n+day)), ""},
		{and(c, date(">=", n-day), date("<", 0)), ""},
	} {
		f := parseArg(t, x.in)
		if got, err := compile(msgSchema, f); err != nil || got.contains != 1 {
			t.Errorf("%s: %+v %v", x.in, got, err)
			continue
		}
		err := checkContains(f, true, now)
		if x.want == "" && err != nil || x.want != "" && (err == nil || !strings.Contains(err.Error(), x.want)) {
			t.Errorf("%s: %v, want %q", x.in, err, x.want)
		}
		if err := checkContains(f, false, now); err == nil || !strings.Contains(err.Error(), inChat) {
			t.Errorf("%s without a chat: %v", x.in, err)
		}
	}
}
