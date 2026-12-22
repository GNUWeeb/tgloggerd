// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"tgloggerd/webapi/internal/daemon"
)

// The links of files that are not stored
// (decisions/2026-12-23-mcp-unstored-links.md), on the /mcp fixtures:
// message 103's document (770004) and the picture of 110's link
// preview (770006), neither stored here.

// linkUnstored turns the live token's link_unstored_files on or off.
func (e *mcpEnv) linkUnstored(on bool) {
	e.t.Helper()
	e.webExec("UPDATE web_mcp_tokens SET link_unstored_files = ? WHERE id = 1", on)
}

// unstoredEnv has a daemon that answers fetches as fake says and a
// store cap of 1 MiB, with no message's file stored.
func unstoredEnv(t *testing.T, fake *fakeDaemon) *mcpEnv {
	t.Helper()
	e := newMCPEnv(t, MCPConfig{}, func(d *Deps) {
		d.Media.StoreFileCap = 1 << 20
		if fake == nil {
			return
		}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		dc, err := daemon.New(srv.URL, testKey, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		d.Daemon = dc
	})
	e.lgExec("UPDATE telegram_files SET on_disk = 0, sha256 = NULL WHERE id IN (770004, 770006)")
	return e
}

// fileLinks is the document's and the preview picture's url, "" for
// none; both have to say stored: false.
func (e *mcpEnv) fileLinks() (doc, pic string) {
	e.t.Helper()
	r := sc(e.call("telegram_get_messages", map[string]any{"group_id": mcpG1,
		"message_ids": []any{103 << 20, 110 << 20}}))
	n := 0
	for _, m := range r["found"].([]any) {
		j := m.(map[string]any)
		var f map[string]any
		at := &doc
		if j["message_id"] == float64(110<<20) {
			f, at = j["link_preview"].(map[string]any)["image"].(map[string]any), &pic
		} else {
			f = j["media"].(map[string]any)
		}
		if f["stored"] != false {
			e.t.Errorf("stored: %v", f)
		}
		*at, _ = f["url"].(string)
		n++
	}
	if n != 2 {
		e.t.Fatalf("%d messages", n)
	}
	return doc, pic
}

func newFakeDaemon() *fakeDaemon {
	return &fakeDaemon{answers: map[string]func(http.ResponseWriter){}}
}

// The links are there only with the setting, only for a file a request
// without a session may have fetched, and never against no_file_urls.
func TestMCPPolicyLinkUnstored(t *testing.T) {
	t.Parallel()
	e := unstoredEnv(t, newFakeDaemon())
	want := func(what string, wantDoc, wantPic bool) {
		t.Helper()
		doc, pic := e.fileLinks()
		if (doc != "") != wantDoc || (pic != "") != wantPic {
			t.Errorf("%s: document %q, picture %q", what, doc, pic)
		}
	}
	want("off", false, false)

	// Every answer without the setting, to compare what it changes.
	answers := func() map[string]string {
		out := map[string]string{}
		for i, c := range policyCalls() {
			out[fmt.Sprintf("%s#%d", c.tool, i)] = e.rpc(i+1, "tools/call",
				map[string]any{"name": c.tool, "arguments": c.args})
		}
		return out
	}
	link := regexp.MustCompile(`,?\\?"url\\?":\\?"` + regexp.QuoteMeta(mcpPublic) +
		`/files/[A-Za-z0-9_-]+\\?"`)
	before := answers()
	e.linkUnstored(true)
	want("on", true, true)
	changed := 0
	for name, a := range answers() {
		if a == before[name] {
			continue
		}
		changed++
		if got, was := link.ReplaceAllString(a, ""), link.ReplaceAllString(before[name], ""); got != was {
			t.Errorf("%s: more than links changed:\n got %s\n was %s", name, got, was)
		}
	}
	if changed == 0 {
		t.Error("no answer changed")
	}
	// A profile photo that is not stored keeps none.
	e.lgExec("UPDATE telegram_files SET on_disk = 0 WHERE id IN (770001, 770002)")
	for name, a := range answers() {
		if strings.Contains(a, "photo_url") {
			t.Errorf("%s: a photo_url of a photo that is not stored: %s", name, a)
		}
	}

	// At the cap /files wants a session; an unknown size may be past it.
	e.lgExec("UPDATE telegram_files SET file_size = 1 << 20 WHERE id = 770004")
	e.lgExec("UPDATE telegram_files SET file_size = 0 WHERE id = 770006")
	want("too big and of unknown size", false, false)
	e.lgExec("UPDATE telegram_files SET file_size = (1 << 20) - 1 WHERE id IN (770004, 770006)")
	want("under the cap", true, true)

	e.setPolicy(nil, true, false)
	want("with no_file_urls", false, false)
}

// Without a daemon nothing can be fetched, so nothing is linked.
func TestMCPLinkUnstoredNoDaemon(t *testing.T) {
	t.Parallel()
	e := unstoredEnv(t, nil)
	e.linkUnstored(true)
	if doc, pic := e.fileLinks(); doc != "" || pic != "" {
		t.Errorf("document %q, picture %q", doc, pic)
	}
}

// Opening a link, as web/docs/mcp.md ("Opening a file link") promises a
// program: the link's form, the file itself with 200 and no redirect,
// and an error status for one that cannot be had.
func TestMCPOpenUnstoredLink(t *testing.T) {
	t.Parallel()
	fake := newFakeDaemon()
	me := newMediaEnv(t, mediaOpts{cap: 1 << 20})
	e := unstoredEnv(t, fake)
	e.linkUnstored(true)
	doc, _ := e.fileLinks()
	if !regexp.MustCompile(`^https://[^/]+/files/[A-Za-z0-9_-]+$`).MatchString(doc) {
		t.Fatalf("link %q", doc)
	}
	path := strings.TrimPrefix(doc, mcpPublic)
	open := func(h http.Handler) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	for _, c := range []struct {
		status int
		body   string
		want   int
	}{
		{410, `{"error":"gone"}`, 410},
		{503, `{"error":"busy"}`, 503},
		{504, `{"error":"timeout"}`, 504},
		{500, `{"error":"internal"}`, 502},
		{200, `not json`, 502},
		// Bigger than it was said to be: not for a request without a
		// session.
		{200, `{"state":"partial","offset":0,"available":5,"size":2097152,"path":"/x"}`, 403},
	} {
		fake.answer(770004, c.status, "", c.body)
		if rec := open(e.h); rec.Code != c.want {
			t.Errorf("daemon %d %s: %d, want %d", c.status, c.body, rec.Code, c.want)
		}
	}

	// Fetched: the link is the same key's in the media environment,
	// which has a store to put the file in.
	data := []byte("%PDF-1.7 the patch")
	me.addFile(fileRow{id: 770004, typ: "document", ext: "pdf", name: "patch-v2.pdf", size: uint64(len(data))})
	me.addFile(fileRow{id: 42, typ: "document", ext: "pdf", data: data, onDisk: true})
	me.fake.answer(770004, 200, "", `{"state":"stored","id":42}`)
	rec := open(me.h)
	if b, _ := io.ReadAll(rec.Body); rec.Code != http.StatusOK || string(b) != string(data) {
		t.Errorf("fetched: %d %q", rec.Code, b)
	}
}
