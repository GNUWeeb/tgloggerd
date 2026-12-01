// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/auth"
	"tgloggerd/webapi/internal/live"
	"tgloggerd/webapi/internal/testdb"
)

// A user's stored first and last name may be the logging account's
// address-book label (migration 000033): for a user first seen while a
// contact (own_name_known = 0), and possibly for one the daemon has not
// reported since contacts were told apart (is_contact NULL). Only a
// viewer who sees users in full gets it; a signed-out visitor of an
// exposed group and a member get a name known to be the user's own, or
// a stand-in. Over the "contact_names" fixture, whose labels all
// contain contactLabel.

const (
	contactLab   = int64(-1001000000600)
	contactLabel = "SecretLabel"
)

// contactPaths are the answers that name the Contact Lab's senders: its
// chat window, a window after its first message (what a live event
// makes a page fetch), its page, chat page, files and polls tabs, and
// its server-rendered chat page.
var contactPaths = []string{
	fmt.Sprintf("/api/chats/group/%d/messages", contactLab),
	fmt.Sprintf("/api/chats/group/%d/messages?after=%d", contactLab, int64(960001)<<20),
	fmt.Sprintf("/api/page/groups/%d", contactLab),
	fmt.Sprintf("/api/page/groups/%d/chat", contactLab),
	fmt.Sprintf("/api/page/groups/%d/files", contactLab),
	fmt.Sprintf("/api/page/groups/%d/polls", contactLab),
	fmt.Sprintf("/groups/%d/chat", contactLab),
}

// memberPaths are the further answers a member granted the group gets:
// the users list and search, by the label too, the user page, the
// message lists and search, the files list, the message page and the
// entity lookup.
var memberPaths = []string{
	"/api/page/users",
	"/api/page/users?sort=name&dir=asc",
	"/api/search/users",
	"/api/page/users/9299000601",
	"/api/page/users/9299000602",
	"/api/page/group_messages",
	"/api/search/group_messages",
	"/api/page/files",
	"/api/page/messages/group/9603",
	"/api/page/messages/group/9605",
	"/api/entities?users=9299000601,9299000602,9299000603,9299000604",
}

// contactGet is an answer's status and body as role sees it ("" is
// signed out).
func contactGet(e *adminEnv, role, path string) (int, string) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if role != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: e.cookies[role]})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestContactLabelsHiddenFromNonFullViewers(t *testing.T) {
	t.Parallel()
	e := newAdminEnv(t, "contact_names")
	grantMember(t, e, []int64{contactLab})

	check := func(role, path string) string {
		t.Helper()
		st, body := contactGet(e, role, path)
		if st != http.StatusOK {
			t.Errorf("%q %s: %d %s", role, path, st, body)
		}
		if strings.Contains(body, contactLabel) {
			t.Errorf("%q %s shows a contact label: %s", role, path, body)
		}
		return body
	}
	for _, p := range contactPaths {
		check("", p)
		check("member", p)
	}
	for _, p := range memberPaths {
		check("member", p)
	}
	// A search by a label's first or last name finds no one, on the
	// users page and through the search API.
	for _, p := range []string{
		"/api/page/users?q=Secret",
		"/api/search/users?search=" + url.QueryEscape(`[{"c":"first_name","o":"%LIKE%","v":"Secret"}]`),
		"/api/search/users?search=" + url.QueryEscape(`[{"c":"last_name","o":"=","v":"Mom"}]`),
	} {
		if body := check("member", p); strings.Contains(body, "9299000601") ||
			strings.Contains(body, "9299000602") {
			t.Errorf("%s finds a contact by its label: %s", p, body)
		}
	}

	// Who the window names, and how: the own name where it is known,
	// else the username, else the id.
	_, body := contactGet(e, "", contactPaths[0])
	var w tWindow
	if err := json.Unmarshal([]byte(body), &w); err != nil {
		t.Fatal(err)
	}
	names := map[int64]string{}
	var reply, forward string
	for _, m := range w.Messages {
		if m.Sender != nil {
			names[m.Sender.ID] = m.Sender.Name
		}
		if m.ReplyTo != nil && m.MessageID == int64(960005)<<20 {
			reply = m.ReplyTo.SenderName
		}
		if m.Forward != nil {
			forward = *m.Forward
		}
	}
	want := map[int64]string{9299000601: "@alpha_public", 9299000602: "User #9299000602",
		9299000603: "Citra Own", 9299000604: "Dian Own"}
	for id, n := range want {
		if names[id] != n {
			t.Errorf("sender %d named %q, want %q", id, names[id], n)
		}
	}
	if reply != "User #9299000602" || forward != "User #9299000602" {
		t.Errorf("reply header %q, forward header %q", reply, forward)
	}

	// A viewer who sees users in full keeps the stored name and the
	// contact name beside it.
	for _, role := range []string{"superadmin", "admin"} {
		_, body := contactGet(e, role, contactPaths[0])
		if !strings.Contains(body, "SecretLabelA Mom") || !strings.Contains(body, "SecretLabelD Ex") {
			t.Errorf("%s does not see the stored names: %s", role, body)
		}
	}
}

// A signed-out visitor's live event of the Contact Lab names no one: it
// carries ids, and the page refetches the window after it (checked
// above with ?after=), which applies the viewer's names.
func TestContactLabelsNotInLiveEvents(t *testing.T) {
	t.Parallel()
	lg := testdb.New(t, testdb.Logger, "sample", "contact_names")
	e := newLiveEnv(t, liveOpts{ro: lg.DB})
	e.cookie = ""
	st := e.open(fmt.Sprintf("topics=chat:%d", contactLab))
	if _, f := firstFrames(t, st); f.event != "resync" {
		t.Fatalf("first frame %+v", f)
	}
	e.conn.Send(live.Event{Seq: 101, Kind: live.KindMessageNew, ChatID: contactLab,
		MessageID: int64(960002) << 20})
	f := st.next()
	want := fmt.Sprintf(`{"kind":"message.new","chat_id":%d,"message_id":%d}`, contactLab,
		int64(960002)<<20)
	if f.data != want || strings.Contains(f.data, contactLabel) {
		t.Errorf("frame %+v, want data %s", f, want)
	}
}

// MCP never returns a name that may be the logging account's
// address-book label, to a member's token as to a superadmin's, and a
// filter by first or last name does not match one: Contact Lab's two
// kinds of sender, added to the "mcp" fixture's Rust Belajar.
func TestContactLabelsNotInMCP(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	e.lgExec("INSERT INTO telegram_users (id, first_name, last_name, is_contact, " +
		"contact_first_name, contact_last_name, own_name_known, type, msg_count, created_at, " +
		"updated_at) VALUES " +
		"(9300000601, 'SecretLabelM', 'Mom', 1, 'SecretLabelM', 'Mom', 0, 'regular', 1, " +
		" '2025-01-01 00:00:00', '2026-11-15 00:00:00'), " +
		"(9300000602, 'SecretLabelN', 'Boss', NULL, NULL, NULL, 1, 'regular', 1, " +
		" '2025-01-01 00:00:00', '2026-11-15 00:00:00')")
	e.lgExec("INSERT INTO telegram_group_messages (id, chat_id, message_id, sender_user_id, " +
		"date, content_type, text) VALUES " +
		"(5901, -1002000000002, 901 << 20, 9300000601, 1794700901, 'text', 'labelled hello'), " +
		"(5902, -1002000000002, 902 << 20, 9300000602, 1794700902, 'text', 'labelled reply')")
	users := []any{9300000601, 9300000602}
	calls := map[string]map[string]any{
		"telegram_list_recent_messages": {"group_id": mcpG2},
		"telegram_search_messages":      {"query": "labelled"},
		"telegram_get_messages": {"group_id": mcpG2,
			"message_ids": []any{int64(901) << 20, int64(902) << 20}},
		"telegram_list_group_senders": {"group_id": mcpG2},
		"telegram_get_user":           {"user_id": 9300000601},
		"telegram_get_users": {"filter": map[string]any{"field": "user_id", "op": "in",
			"value": users}},
		"telegram_count_user_messages": {"group_id": mcpG2, "user_id": 9300000602},
	}
	by := map[string]map[string]any{
		"first_name": {"filter": map[string]any{"field": "first_name", "op": "contains",
			"value": "Secret"}},
		"last_name": {"filter": map[string]any{"field": "last_name", "op": "=", "value": "Mom"}},
	}
	check := func(who string) {
		t.Helper()
		for tool, args := range calls {
			b, _ := json.Marshal(e.call(tool, args))
			if strings.Contains(string(b), contactLabel) {
				t.Errorf("%s %s answers a contact label: %s", who, tool, b)
			}
			if !strings.Contains(string(b), "930000060") {
				t.Errorf("%s %s does not answer the users: %s", who, tool, b)
			}
		}
		for field, args := range by {
			b, _ := json.Marshal(e.call("telegram_get_users", args))
			if strings.Contains(string(b), "930000060") {
				t.Errorf("%s: a filter by %s finds a contact by its label: %s", who, field, b)
			}
		}
	}
	check("superadmin")
	e.memberToken(mcpG2)
	check("member")
}
