// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// The two properties of an exposed group (migration 000055,
// decisions/2026-12-21-mcp-exposure-split.md): readable over MCP
// (mcp_readable), which only the MCP gate reads, and public on the web
// (web_public), which every signed-out path reads.

// signedOut GETs path on h without a session and answers its status.
func signedOut(t *testing.T, h http.Handler, path string) int {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code
}

// A group readable over MCP and not public on the web is read by a
// member's token scoped to a federation holding it, within the
// member's grants, while a signed-out visitor is asked to sign in for
// its chat page and its JSON feed. A group public on the web and not
// readable over MCP is the reverse.
func TestExposureSplitMCP(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t, MCPConfig{})
	page := func(g int64) string { return fmt.Sprintf("/api/page/groups/%d/chat", g) }
	feed := func(g int64) string { return fmt.Sprintf("/api/chats/group/%d/messages", g) }

	// Both groups exposed as today: both sides open.
	for _, g := range []int64{mcpG1, mcpG2} {
		if st := signedOut(t, e.h, page(g)); st != http.StatusOK {
			t.Errorf("%d exposed: signed-out page %d", g, st)
		}
	}

	e.lgExec("UPDATE telegram_public_groups SET web_public = 0 WHERE group_id = ?", mcpG2)
	e.lgExec("UPDATE telegram_public_groups SET mcp_readable = 0 WHERE group_id = ?", mcpG1)

	// The live token is the member's, scoped to a federation that
	// holds both groups, and the member is granted both there.
	e.memberToken()
	e.webExec("INSERT INTO web_federations (id, name) VALUES (50, 'Reader')")
	e.webExec("INSERT INTO web_federation_groups (federation_id, group_id) VALUES (50, ?), (50, ?)",
		mcpG2, mcpG1)
	e.webExec("INSERT IGNORE INTO web_federation_members (federation_id, web_user_id) VALUES (50, 5)")
	e.webExec("INSERT INTO web_member_grant_groups (federation_id, web_user_id, group_id) "+
		"VALUES (50, 5, ?), (50, 5, ?)", mcpG2, mcpG1)
	e.setScope("federation", 50)

	if got := e.listedGroups(); !slices.Equal(got, []int64{mcpG2}) {
		t.Errorf("list_groups %v, want only the MCP-readable group", got)
	}
	r := e.call("telegram_search_messages", map[string]any{"group_id": mcpG2, "limit": 50,
		"order_by": "date", "order": "desc"})
	if g := groupIDs(r); len(g) != 1 || g[float64(mcpG2)] != 3 {
		t.Errorf("search of the MCP-readable group: %v", g)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"telegram_search_messages", map[string]any{"group_id": mcpG1}},
		{"telegram_list_recent_messages", map[string]any{"group_id": mcpG1}},
		{"telegram_get_messages", map[string]any{"group_id": mcpG1,
			"message_ids": []any{int64(101) << 20}}},
	} {
		if n := e.count(c.tool, c.args); n != float64(0) {
			t.Errorf("%s of the web-only group: %v", c.tool, n)
		}
	}
	if r := e.call("telegram_get_group", map[string]any{"group_id": mcpG1}); r["isError"] != true {
		t.Errorf("get_group of the web-only group: %v", r)
	}
	// Unscoped, the superadmin's token reads no web-only group either.
	e.webExec("UPDATE web_resource_relations SET user_id = 1 WHERE resource_type = 'mcp_token' " +
		"AND resource_id = 1")
	e.setScope()
	if got := e.listedGroups(); !slices.Equal(got, []int64{mcpG2}) {
		t.Errorf("unscoped list_groups %v", got)
	}

	// Signed out: the MCP-only group asks to sign in, the web-only one
	// answers.
	for _, p := range []string{page(mcpG2), feed(mcpG2)} {
		if st := signedOut(t, e.h, p); st != http.StatusUnauthorized {
			t.Errorf("MCP-only %s signed out: %d, want 401", p, st)
		}
	}
	for _, p := range []string{page(mcpG1), feed(mcpG1)} {
		if st := signedOut(t, e.h, p); st != http.StatusOK {
			t.Errorf("web-only %s signed out: %d, want 200", p, st)
		}
	}
}

// The signed-out pages and feed of the "chats" fixture's exposed
// group: off with web_public, whatever mcp_readable says, and back on
// with it; a signed-in viewer that sees the group is not affected.
func TestExposureSplitWeb(t *testing.T) {
	t.Parallel()
	e := newChatEnv(t, false)
	set := func(mcp, web int) {
		t.Helper()
		if _, err := e.roExec("UPDATE telegram_public_groups SET mcp_readable = ?, web_public = ? "+
			"WHERE group_id = ?", mcp, web, openLab); err != nil {
			t.Fatal(err)
		}
	}
	doc := fmt.Sprintf("/groups/%d/chat", openLab)
	paths := []string{"/api/page" + doc, fmt.Sprintf("/api/chats/group/%d/messages?limit=5", openLab),
		fmt.Sprintf("/api/page/groups/%d/files", openLab)}

	set(1, 0)
	for _, p := range paths {
		if code, _, b := e.get(p, ""); code != http.StatusUnauthorized {
			t.Errorf("MCP-only %s: %d %s", p, code, b)
		}
	}
	if code, h, _ := e.get(doc, ""); code != http.StatusFound ||
		!strings.HasPrefix(h.Get("Location"), "/login?") {
		t.Errorf("MCP-only document: %d %q", code, h.Get("Location"))
	}
	if code, _, _ := e.get("/api/page"+doc, e.as("admin")); code != http.StatusOK {
		t.Errorf("signed in, MCP-only: %d", code)
	}
	// The groups page no longer marks it public.
	var gp struct {
		Props struct {
			Rows []struct {
				ID      int64 `json:"id"`
				Exposed bool  `json:"exposed"`
			} `json:"rows"`
		} `json:"props"`
	}
	_, _, b := e.get("/api/page/groups?per_page=100", e.as("admin"))
	if err := json.Unmarshal(b, &gp); err != nil {
		t.Fatal(err)
	}
	for _, g := range gp.Props.Rows {
		if g.ID == openLab && g.Exposed {
			t.Error("groups page: an MCP-only group is marked public")
		}
	}

	set(0, 1)
	for _, p := range paths {
		if code, _, b := e.get(p, ""); code != http.StatusOK {
			t.Errorf("web-only %s: %d %s", p, code, b)
		}
	}
}

// A signed-out live stream follows web_public: a group readable over
// MCP alone is refused like any group that is not exposed, a web-only
// group is followed, and turning web_public off ends its streams.
func TestExposureSplitLive(t *testing.T) {
	t.Parallel()
	e, lg := newPublicEnv(t, liveOpts{})
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := lg.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE telegram_public_groups SET web_public = 0 WHERE group_id = ?", rustChat)
	exec("UPDATE telegram_public_groups SET mcp_readable = 0 WHERE group_id = ?", gnuWeeb)

	resp, cancel := e.request(fmt.Sprintf("topics=chat:%d", rustChat))
	b, _ := io.ReadAll(resp.Body)
	cancel()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("MCP-only group's stream: %d %s", resp.StatusCode, b)
	}

	st := e.open(fmt.Sprintf("topics=chat:%d", gnuWeeb))
	if _, f := firstFrames(t, st); f.event != "resync" {
		t.Fatalf("web-only group's stream: %+v", f)
	}
	exec("UPDATE telegram_public_groups SET web_public = 0, mcp_readable = 1 WHERE group_id = ?", gnuWeeb)
	e.s.public().expo.refresh(t.Context())
	if f := st.next(); f.event != "session" || f.data != `{"kind":"session","reason":"scope_changed"}` {
		t.Fatalf("after web_public off: %+v", f)
	}
	st.ended()
}

// The administration of the two properties: POST takes them (both on
// when left out), PATCH turns each on or off, a change that leaves
// neither is refused, each change is audited, and the token form
// offers only the groups readable over MCP.
func TestMcpGroupExposure(t *testing.T) {
	t.Parallel()
	e := newAdminEnv(t)
	const (
		kernel = -1001000000002 // Linux Kernel Indonesia, not exposed
		gnu    = -1001000000001 // GNU/Weeb, exposed
	)
	props := func(id int64) string {
		return e.one("SELECT CONCAT(mcp_readable, web_public) FROM telegram_public_groups "+
			"WHERE group_id = ?", id)
	}
	if st, b, _ := e.call("admin", "POST", "/api/mcp/groups", map[string]any{"group_id": kernel,
		"mcp_readable": false, "web_public": false}); st != 400 || b["error"] != "no_exposure" {
		t.Errorf("both off: %d %v", st, b)
	}
	e.want(201, "admin", "POST", "/api/mcp/groups", map[string]any{"group_id": kernel,
		"note": "bot", "web_public": false})
	if got := props(kernel); got != "10" {
		t.Errorf("exposed MCP-only: %q", got)
	}
	path := fmt.Sprintf("/api/mcp/groups/%d", kernel)
	if st, b, _ := e.call("admin", "PATCH", path, map[string]any{"mcp_readable": false}); st != 400 ||
		b["error"] != "no_exposure" {
		t.Errorf("PATCH to neither: %d %v", st, b)
	}
	if got := props(kernel); got != "10" {
		t.Errorf("after the refusal: %q", got)
	}
	e.want(204, "admin", "PATCH", path, map[string]any{"web_public": true})
	e.want(204, "admin", "PATCH", path, map[string]any{"mcp_readable": false, "note": "web"})
	if got := props(kernel); got != "01" {
		t.Errorf("after PATCH: %q", got)
	}
	// Unchanged: nothing to audit.
	e.want(204, "admin", "PATCH", path, map[string]any{"mcp_readable": false, "web_public": true})
	e.want(204, "superadmin", "PATCH", fmt.Sprintf("/api/mcp/groups/%d", gnu),
		map[string]any{"web_public": false})
	if got := props(gnu); got != "10" {
		t.Errorf("GNU/Weeb: %q", got)
	}

	want := []string{
		fmt.Sprintf("3 mcp_expose group %d (mcp_readable only) bot", kernel),
		fmt.Sprintf("3 owner_set mcp_group %d", kernel),
		fmt.Sprintf("3 mcp_exposure group %d web_public off -> on", kernel),
		fmt.Sprintf("3 mcp_note group %d bot -> web", kernel),
		fmt.Sprintf("3 mcp_exposure group %d mcp_readable on -> off", kernel),
		fmt.Sprintf("1 mcp_exposure group %d web_public on -> off", gnu),
	}
	if got := e.audits(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The groups page shows both; the token form offers GNU/Weeb (MCP
	// only now) and not Linux Kernel Indonesia (web only).
	_, pg := e.page("superadmin", "/mcp-admin/groups")
	byID := map[float64]map[string]any{}
	for _, g := range pg["props"].(map[string]any)["groups"].([]any) {
		m := g.(map[string]any)
		byID[m["group"].(map[string]any)["id"].(float64)] = m
	}
	for id, w := range map[float64][2]bool{kernel: {false, true}, gnu: {true, false}} {
		if m := byID[id]; m["mcp_readable"] != w[0] || m["web_public"] != w[1] {
			t.Errorf("groups page %v: %v", id, m)
		}
	}
	_, pg = e.page("superadmin", "/mcp-admin/tokens")
	var opts []float64
	for _, g := range pg["props"].(map[string]any)["scope_options"].(map[string]any)["groups"].([]any) {
		opts = append(opts, g.(map[string]any)["id"].(float64))
	}
	if !slices.Contains(opts, float64(gnu)) || slices.Contains(opts, float64(kernel)) {
		t.Errorf("token form groups %v", opts)
	}
	// The index counts the groups readable over MCP.
	_, pg = e.page("superadmin", "/mcp-admin")
	if n := e.one("SELECT COUNT(*) FROM telegram_public_groups WHERE mcp_readable = 1"); fmt.Sprint(
		pg["props"].(map[string]any)["exposed_groups"]) != n {
		t.Errorf("index %v, want %s groups", pg["props"], n)
	}
}
