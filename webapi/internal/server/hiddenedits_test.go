// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"fmt"
	"testing"
)

// Edits the server hid (edit_hide), on the "hidden_edits" fixture: the
// daemon keeps such a message's edit_date at 0 and records the content
// each edit replaced as a version stamped 0. The chat and the message
// page show those versions, the message as edited with no edit time,
// and a later version dated when the logger saw it.

// hiddenEditsEnv is the admin env with the "hidden_edits" fixture:
// group message 2 and private message 3 (both edit_date 0) have
// versions stamped 0, two for the group message, written at 14:20 and
// 14:30, one for the private one.
func hiddenEditsEnv(t *testing.T) *adminEnv {
	t.Helper()
	return newAdminEnv(t, "hidden_edits")
}

// editAts are the at and text of each of a message's edits.
func editAts(m map[string]any) []string {
	out := []string{}
	for _, ed := range asList(m["edits"]) {
		ed := ed.(map[string]any)
		out = append(out, fmt.Sprint(ed["at"], " ", ed["text"]))
	}
	return out
}

// editObserved is the observed flag of each of a message's versions.
func editObserved(m map[string]any) []bool {
	out := []bool{}
	for _, ed := range asList(m["edits"]) {
		o, _ := ed.(map[string]any)["observed"].(bool)
		out = append(out, o)
	}
	return out
}

func TestHiddenEditsInTheChat(t *testing.T) {
	t.Parallel()
	e := hiddenEditsEnv(t)
	byID := func(path string) map[int]map[string]any {
		b := e.want(200, "superadmin", "GET", path, nil)
		out := map[int]map[string]any{}
		for _, m := range asList(b["messages"]) {
			m := m.(map[string]any)
			out[int(m["id"].(float64))] = m
		}
		return out
	}
	ms := byID("/api/chats/group/-1001000000001/messages?limit=100")
	want := fmt.Sprint([]string{iso(1794931200-7100) + " first words",
		"2026-11-17T14:20:00Z second words"})
	if m := ms[2]; fmt.Sprint(editAts(m)) != want || m["edited_at"] != nil ||
		m["text"] != "anyone tried the new kernel rc yet?" {
		t.Errorf("group message 2: edits %v, edited_at %v", editAts(m), m["edited_at"])
	}
	// Only the version a hidden edit brought in is dated when it was
	// seen.
	if got := fmt.Sprint(editObserved(ms[2])); got != "[false true]" {
		t.Errorf("group message 2: observed %s, want [false true]", got)
	}
	if got := fmt.Sprint(editObserved(ms[3])); got != "[false]" {
		t.Errorf("group message 3: observed %s, want [false]", got)
	}
	// A visible edit is as before; an unedited message has none.
	if m := ms[3]; len(asList(m["edits"])) != 1 || m["edited_at"] != iso(1794931200-6900) {
		t.Errorf("group message 3: edits %v, edited_at %v", editAts(m), m["edited_at"])
	}
	if m := ms[1]; len(asList(m["edits"])) != 0 || m["edited_at"] != nil {
		t.Errorf("group message 1: edits %v, edited_at %v", editAts(m), m["edited_at"])
	}

	ps := byID("/api/chats/private/9299000001/messages?limit=100")
	if m := ps[3]; fmt.Sprint(editAts(m)) != fmt.Sprint([]string{iso(1794931200-1800) +
		" meeting at 7pm"}) || m["edited_at"] != nil {
		t.Errorf("private message 3: edits %v, edited_at %v", editAts(m), m["edited_at"])
	}
}

func TestHiddenEditsOnTheMessagePage(t *testing.T) {
	t.Parallel()
	e := hiddenEditsEnv(t)
	for _, c := range []struct {
		path   string
		edited bool
		edits  int
		at     any
	}{
		{"/api/page/messages/group/2", true, 2, nil},
		{"/api/page/messages/private/3", true, 1, nil},
		{"/api/page/messages/group/3", true, 1, iso(1794931200 - 6900)},
		{"/api/page/messages/group/1", false, 0, nil},
	} {
		b := e.want(200, "superadmin", "GET", c.path, nil)
		m := b["props"].(map[string]any)["message"].(map[string]any)
		if m["edited"] != c.edited || len(asList(m["edits"])) != c.edits || m["edited_at"] != c.at {
			t.Errorf("%s: edited %v, edits %v, edited_at %v", c.path, m["edited"],
				editAts(m), m["edited_at"])
		}
	}
}

// The message lists count such a message as edited, in their rows and
// their is_edited filter.
func TestHiddenEditsInTheLists(t *testing.T) {
	t.Parallel()
	e := newSearchEnvOpts(t, searchOpts{fixtures: []string{"hidden_edits"}})
	for _, c := range []struct {
		list, value string
		total       int64
		ids         string
	}{
		{"group_messages", "yes", 2, "3,2"},
		{"private_messages", "yes", 1, "3"},
		{"private_messages", "no", 5, "4,2,1,6,5"},
	} {
		p := e.props("superadmin", c.list, "f",
			`[{"field":"is_edited","op":"is","value":"`+c.value+`"}]`)
		wantList(t, c.list+" "+c.value, p, c.total, c.ids)
		for _, r := range p["rows"].([]any) {
			if r := r.(map[string]any); r["edited"] != (c.value == "yes") {
				t.Errorf("%s %s: row %v edited %v", c.list, c.value, r["id"], r["edited"])
			}
		}
	}
	p := e.props("superadmin", "group_messages", "f",
		`[{"field":"is_edited","op":"is","value":"no"}]`)
	for _, r := range p["rows"].([]any) {
		if id := js(r.(map[string]any)["id"]); id == "2" || id == "3" {
			t.Errorf("not edited: row %s", id)
		}
	}
}
