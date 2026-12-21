// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// /mcp on a Unix socket (mcpsocket.go): the same /mcp as over TCP,
// nothing else on it, the socket's name as the client, and the socket
// file's mode and lifetime.

// socketDir is a new directory for a socket. Not t.TempDir: its path
// carries the test's name and can outgrow a socket address's 108 bytes.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mcps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// syncBuffer is a log sink the servers' goroutines may write to.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// socketServer serves e.sock on the socket at path, as main does, and
// answers a client that dials it and a stop that shuts it down; the
// stop also runs at cleanup.
func (e *mcpEnv) socketServer(path string) (*http.Client, func()) {
	e.t.Helper()
	ln, err := ListenMCPSocket(path, -1)
	if err != nil {
		e.t.Fatal(err)
	}
	srv := &http.Server{Handler: e.sock, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := srv.Shutdown(ctx); err != nil {
				e.t.Error(err)
			}
			if err := <-done; !errors.Is(err, http.ErrServerClosed) {
				e.t.Error(err)
			}
		})
	}
	e.t.Cleanup(stop)
	c := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}}
	e.t.Cleanup(c.CloseIdleConnections)
	return c, stop
}

// sockDo sends one request over the socket; the host in the URL is
// never dialled.
func sockDo(t *testing.T, c *http.Client, method, path, body string, hdr map[string]string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, "http://mcp"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(b)
}

// sockCall posts one tools/call with the live token over the socket
// and answers the result, or the JSON-RPC error.
func sockCall(t *testing.T, c *http.Client, tool string, args map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	st, _, b := sockDo(t, c, http.MethodPost, "/mcp", string(body), map[string]string{
		"Authorization": "Bearer " + mcpLive, "Content-Type": "application/json"})
	if st != http.StatusOK {
		t.Fatalf("%s: %d %s", tool, st, b)
	}
	var r struct {
		Result map[string]any `json:"result"`
		Error  map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(b), &r); err != nil {
		t.Fatal(err)
	}
	return r.Result, r.Error
}

// /mcp answers over the socket as over TCP, with and without a token;
// every other path is 404; the socket is 0660 and gone after the stop;
// the client in the read record and the request log is the socket,
// even with every address a trusted proxy and an X-Forwarded-For sent.
func TestMCPSocket(t *testing.T) {
	t.Parallel()
	path := filepath.Join(socketDir(t), "mcp.sock")
	logs := &syncBuffer{}
	var rl *MCPReadLog
	e := newMCPEnv(t, MCPConfig{Socket: path}, func(d *Deps) {
		d.Log = slog.New(slog.NewTextHandler(logs, nil))
		rl = NewMCPReadLog(slog.New(slog.NewTextHandler(io.Discard, nil)), d.App, 90)
		d.MCPReads = rl
		d.Proxies = TrustedProxies{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}
	})
	if e.sock == nil {
		t.Fatal("no socket handler")
	}
	c, stop := e.socketServer(path)

	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode() != fs.ModeSocket|0o660 {
		t.Errorf("socket mode %v, want %v", fi.Mode(), fs.ModeSocket|0o660)
	}

	// A search, as over TCP.
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"telegram_search_messages",` +
		fmt.Sprintf(`"arguments":{"group_id":%d,"limit":3}}}`, mcpG1)
	auth := map[string]string{"Authorization": "Bearer " + mcpLive, "Content-Type": "application/json",
		"X-Forwarded-For": "192.0.2.9", "X-Real-IP": "192.0.2.9"}
	st, _, got := sockDo(t, c, http.MethodPost, "/mcp", call, auth)
	want := e.post(call)
	if st != http.StatusOK || st != want.Code || got != want.Body.String() {
		t.Errorf("search over the socket: %d %s\nover TCP: %d %s", st, got, want.Code, want.Body)
	}
	if !strings.Contains(got, `"isError":false`) || !strings.Contains(got, `\"messages\"`) {
		t.Errorf("search: %s", got)
	}

	// Without a token, or with a revoked one: 401.
	for _, h := range []map[string]string{
		{"Content-Type": "application/json"},
		{"Content-Type": "application/json", "Authorization": "Bearer " + mcpRevoked},
	} {
		if st, _, b := sockDo(t, c, http.MethodPost, "/mcp", call, h); st != http.StatusUnauthorized {
			t.Errorf("%v: %d %s", h, st, b)
		}
	}
	// GET and DELETE: the TCP 405s.
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		st, h, _ := sockDo(t, c, m, "/mcp", "", auth)
		if st != http.StatusMethodNotAllowed || h.Get("Allow") != "POST" {
			t.Errorf("%s /mcp: %d %q", m, st, h.Get("Allow"))
		}
	}
	// Nothing else, with the token or a session or neither.
	for _, p := range []string{"/", "/api/health", "/files/abc", "/app/assets/x.js",
		fmt.Sprintf("/groups/%d/chat", mcpG1), fmt.Sprintf("/groups/%d", mcpG1),
		fmt.Sprintf("/api/page/groups/%d/chat", mcpG1),
		fmt.Sprintf("/api/chats/group/%d/messages", mcpG1), fmt.Sprintf("/v1/chats/group/%d/messages", mcpG1),
		"/mcp-admin", "/mcp-admin/tokens", "/api/mcp/tokens", "/api/events", "/login", "/mcp/"} {
		for _, m := range []string{http.MethodGet, http.MethodPost} {
			if st, _, b := sockDo(t, c, m, p, "", auth); st != http.StatusNotFound {
				t.Errorf("%s %s over the socket: %d %.200s", m, p, st, b)
			}
		}
	}
	// Over TCP those paths are served, so the 404s are the socket's.
	for _, p := range []string{"/api/health", "/mcp-admin", fmt.Sprintf("/groups/%d/chat", mcpG1)} {
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code == http.StatusNotFound {
			t.Errorf("GET %s over TCP: 404", p)
		}
	}

	stop()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket after the stop: %v", err)
	}
	// The record: the socket's call named after the socket, the TCP
	// one after its address, never the header's.
	client := "unix:" + path
	rows := readRows(t, e, rl)
	wantRows := []string{
		fmt.Sprintf("1|1|%s|telegram_search_messages|[%d]|3|ok", client, mcpG1),
		fmt.Sprintf("1|1|192.0.2.7|telegram_search_messages|[%d]|3|ok", mcpG1),
	}
	if !slices.Equal(rows, wantRows) {
		t.Errorf("records %q\nwant %q", rows, wantRows)
	}
	l := logs.String()
	if strings.Contains(l, "192.0.2.9") {
		t.Errorf("the log names the header's address:\n%s", l)
	}
	for _, line := range strings.Split(l, "\n") {
		if strings.Contains(line, "msg=request ") && strings.Contains(line, "remote=unix:") &&
			(!strings.Contains(line, "client="+client+" ") || !strings.HasSuffix(line, "remote="+client)) {
			t.Errorf("request log line %q", line)
		}
	}
	if n := strings.Count(l, "client="+client+" "); n < 10 {
		t.Errorf("%d request log lines name the socket:\n%s", n, l)
	}
}

// Without the setting there is no socket handler.
func TestMCPSocketOff(t *testing.T) {
	t.Parallel()
	if _, sock := NewHandlers(Deps{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}); sock != nil {
		t.Error("a socket handler without WEBAPI_MCP_SOCKET")
	}
}

// What is at the socket's path at start: a stale socket is replaced;
// a live one, a file and a directory are refused and left as they are.
func TestMCPSocketPath(t *testing.T) {
	t.Parallel()
	dir := socketDir(t)

	// A stale socket: left by a listener that did not remove it.
	stale := filepath.Join(dir, "stale.sock")
	old, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatal(err)
	}
	old.(*net.UnixListener).SetUnlinkOnClose(false)
	old.Close()
	if _, err := os.Lstat(stale); err != nil {
		t.Fatal(err)
	}
	ln, err := ListenMCPSocket(stale, -1)
	if err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	if fi, err := os.Lstat(stale); err != nil || fi.Mode() != fs.ModeSocket|0o660 {
		t.Errorf("replaced socket: %v %v", fi, err)
	}
	// It is the new listener that answers.
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	if c, err := net.Dial("unix", stale); err != nil {
		t.Errorf("dial the replaced socket: %v", err)
	} else {
		c.Close()
	}

	// That one is live now: a second start is refused, and it stays.
	if l2, err := ListenMCPSocket(stale, -1); err == nil {
		l2.Close()
		t.Error("a live socket was replaced")
	}
	if fi, err := os.Lstat(stale); err != nil || fi.Mode().Type() != fs.ModeSocket {
		t.Errorf("live socket after a refused start: %v %v", fi, err)
	}
	ln.Close()
	if _, err := os.Lstat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket after close: %v", err)
	}

	// A regular file, a directory and a symbolic link to a socket's
	// path are never removed.
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "dir")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file, sub, link} {
		if l, err := ListenMCPSocket(p, -1); err == nil {
			l.Close()
			t.Errorf("%s: replaced", p)
		}
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "keep" {
		t.Errorf("file after a refused start: %q %v", b, err)
	}
	if fi, err := os.Lstat(sub); err != nil || !fi.IsDir() {
		t.Errorf("directory after a refused start: %v %v", fi, err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode().Type() != fs.ModeSymlink {
		t.Errorf("link after a refused start: %v %v", fi, err)
	}

	// A group: one this process is in.
	grp := filepath.Join(dir, "grp.sock")
	l3, err := ListenMCPSocket(grp, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	defer l3.Close()
	fi, err := os.Lstat(grp)
	if err != nil {
		t.Fatal(err)
	}
	if st := fi.Sys().(*syscall.Stat_t); int(st.Gid) != os.Getgid() || fi.Mode() != fs.ModeSocket|0o660 {
		t.Errorf("group socket: gid %d mode %v", st.Gid, fi.Mode())
	}
}

// The mode is 0660 whatever the umask. Not parallel: the umask is the
// process's.
func TestMCPSocketUmask(t *testing.T) {
	dir := socketDir(t)
	for i, mask := range []int{0o000, 0o027, 0o077, 0o777} {
		old := syscall.Umask(mask)
		p := filepath.Join(dir, fmt.Sprintf("u%d.sock", i))
		ln, err := ListenMCPSocket(p, -1)
		syscall.Umask(old)
		if err != nil {
			t.Fatalf("umask %03o: %v", mask, err)
		}
		if fi, err := os.Lstat(p); err != nil || fi.Mode() != fs.ModeSocket|0o660 {
			t.Errorf("umask %03o: %v %v", mask, fi, err)
		}
		ln.Close()
	}
}

// The reader of web/docs/mcp.md "Reading a chat's history", through
// the socket: its token reads G1, readable over MCP and not public on
// the web, and nothing else: no other group, no other tool, no URL.
func TestMCPSocketReader(t *testing.T) {
	t.Parallel()
	path := filepath.Join(socketDir(t), "mcp.sock")
	e := newMCPEnv(t, MCPConfig{Socket: path})
	e.readerToken()
	c, _ := e.socketServer(path)

	res, rpcErr := sockCall(t, c, "telegram_list_groups", map[string]any{"include_last_message_date": true})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var listed []int64
	for _, g := range sc(res)["groups"].([]any) {
		listed = append(listed, int64(g.(map[string]any)["group_id"].(float64)))
	}
	if !slices.Equal(listed, []int64{mcpG1}) {
		t.Errorf("list_groups %v, want only G1", listed)
	}
	if k := urlKeys("groups", res); len(k) != 0 {
		t.Errorf("URLs %v", k)
	}

	res, rpcErr = sockCall(t, c, "telegram_search_messages", readerPage(mcpG1))
	if rpcErr != nil || res["isError"] != false {
		t.Fatal(rpcErr, res)
	}
	if n := len(sc(res)["messages"].([]any)); n == 0 {
		t.Error("no messages of G1")
	}
	if k := urlKeys("search", res); len(k) != 0 {
		t.Errorf("URLs %v", k)
	}
	if b, _ := json.Marshal(res); strings.Contains(string(b), "oops wrong group") {
		t.Error("the deleted text is in the answer")
	}

	// G2 is exposed, outside the federation; G3 is not exposed.
	for _, g := range []int64{mcpG2, mcpG3} {
		res, rpcErr := sockCall(t, c, "telegram_search_messages", readerPage(g))
		if rpcErr != nil || res["isError"] != false {
			t.Fatalf("%d: %v %v", g, rpcErr, res)
		}
		if ms := sc(res)["messages"].([]any); len(ms) != 0 {
			t.Errorf("%d: %d messages", g, len(ms))
		}
	}
	for _, tool := range []string{"telegram_get_user", "telegram_get_users", "telegram_get_user_history",
		"telegram_get_message_history", "telegram_get_messages", "telegram_list_group_senders",
		"telegram_get_group", "telegram_recent_messages"} {
		_, rpcErr := sockCall(t, c, tool, map[string]any{"group_id": mcpG1, "user_id": 9300000001,
			"message_id": 105 << 20})
		if rpcErr == nil || rpcErr["message"] != "Unknown tool: "+tool {
			t.Errorf("%s: %v", tool, rpcErr)
		}
	}
	// tools/list: the two tools.
	st, _, b := sockDo(t, c, http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		map[string]string{"Authorization": "Bearer " + mcpLive, "Content-Type": "application/json"})
	var tl struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(b), &tl); err != nil || st != http.StatusOK {
		t.Fatal(st, err, b)
	}
	var names []string
	for _, x := range tl.Result.Tools {
		names = append(names, x.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"telegram_list_groups", "telegram_search_messages"}) {
		t.Errorf("tools/list %v", names)
	}
}
