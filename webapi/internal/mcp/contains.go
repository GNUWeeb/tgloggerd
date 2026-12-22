// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"math"
	"strconv"
	"time"
)

// "contains" ON A MESSAGE'S TEXT (decisions/2026-12-22-mcp-text-
// contains.md): a literal piece of the text, for the words "match"
// cannot find, those under 3 characters and those of languages written
// without spaces. No index serves it, so every message it may match is
// read. It is therefore allowed only where the messages to read are
// few enough: one chat, named by the call, over a limited range of
// dates (checkContains), and the statement is tied to the index that
// reads just that range (msgSource.rangeHint).

const (
	maxContains     = 4  // contains conditions per filter
	maxContainsDays = 92 // the longest range, three months
	// containsGrace is added to a range without an end, which ends
	// now: a caller counts its days back from its own clock, some time
	// before the call is looked at.
	containsGrace = 60
)

// containsText compiles "contains" on the full-text column expr: a
// LIKE, so it compares by the column's collation, which ignores case
// and accents. The NULL of a message without text counts as an empty
// one, so that a "not" keeps the message.
func (c *compiler) containsText(expr, value string) (string, error) {
	if value == "" {
		return "", toolErr(`"contains" needs at least 1 character`)
	}
	if c.contains++; c.contains > maxContains {
		return "", toolErr(`a filter takes at most ` + strconv.Itoa(maxContains) +
			` "contains" conditions on a full-text field`)
	}
	c.binds = append(c.binds, "%"+likeEscape(value)+"%")
	return "(COALESCE(" + expr + `, '') LIKE ? ESCAPE '\\')`, nil
}

// checkContains is the error of a filter that compiled, has a contains
// condition on the text, and may match more messages than one chat has
// in maxContainsDays days; nil for a filter that may not. inChat is
// whether the call names its chat.
func checkContains(filter any, inChat bool, now time.Time) error {
	if !inChat {
		return toolErr(`"contains" on "text" reads every message it may match, so it searches one ` +
			`chat at a time; pass its id as the call's group_id (a group_id condition in the ` +
			`filter does not count)`)
	}
	r := dateSpan{from: math.MinInt64, to: math.MaxInt64}
	r.narrow(filter)
	if r.from == math.MinInt64 {
		return toolErr(`"contains" on "text" reads every message it may match, so the whole filter ` +
			`needs a start date: write it as {"and":[{"field":"date","op":">=","value":` +
			`"YYYY-MM-DD"}, ...the rest]} (a date under "or" or "not" does not count). The range ` +
			`ends now unless the filter gives an end as well, and may be at most ` +
			strconv.Itoa(maxContainsDays) + ` days long`)
	}
	longest := int64(maxContainsDays * 86400)
	if n := now.Unix(); r.to >= n {
		r.to = n
		longest += containsGrace
	}
	if r.from <= r.to && r.from < r.to-longest {
		return toolErr(`"contains" on "text" searches at most ` + strconv.Itoa(maxContainsDays) +
			` days per call; bring the start and the end of the filter's date range closer ` +
			`together (without an end it ends now), and search a longer time in several calls`)
	}
	return nil
}

// dateSpan is a range of send time in unix seconds, both ends included.
type dateSpan struct{ from, to int64 }

// narrow narrows the span to what a compiled filter's date conditions
// leave of it for every message the filter lets through: the ones that
// are the filter itself or sit in its outermost "and"s, however nested.
// Under an "or" or a "not" a condition bounds only a part of the
// matches and is not counted. Values read as in compiler.leaf: a plain
// date is its whole UTC day.
func (s *dateSpan) narrow(filter any) {
	node, _ := filter.(map[string]any)
	if and, ok := node["and"].([]any); ok {
		for _, n := range and {
			s.narrow(n)
		}
		return
	}
	if node["field"] != "date" {
		return
	}
	v := node["value"]
	op, ok := node["op"].(string)
	if !ok {
		op = "="
	}
	first, last := v, v
	if op == "between" {
		if a, ok := v.([]any); ok && len(a) == 2 {
			first, last = a[0], a[1]
		}
	}
	// The filter compiled, so the values parse.
	switch op {
	case "=", ">=", "between":
		n, _ := parseDate(first)
		s.from = max(s.from, n)
	case ">":
		n, _ := parseEndDate(v)
		s.from = max(s.from, n+1)
	}
	switch op {
	case "=", "<=", "between":
		n, _ := parseEndDate(last)
		s.to = min(s.to, n)
	case "<":
		n, _ := parseDate(v)
		s.to = min(s.to, n-1)
	}
}
