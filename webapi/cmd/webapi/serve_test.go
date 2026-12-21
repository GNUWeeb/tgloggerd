// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"tgloggerd/webapi/internal/server"
)

// serve with the MCP socket: SIGTERM stops both servers, letting a
// request in flight finish, and removes the socket; a TCP listener
// that fails stops the socket's server too.

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// testSocket binds a socket in a new short directory (a socket's path
// is at most 107 bytes) and serves h on it.
func testSocket(t *testing.T, h http.Handler) (*mcpSocketServer, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mcps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "mcp.sock")
	ln, err := server.ListenMCPSocket(path, -1)
	if err != nil {
		t.Fatal(err)
	}
	return &mcpSocketServer{srv: newHTTPServer(quiet, h), ln: ln, path: path}, path
}

func unixClient(path string) *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}}
}

// Not parallel: it sends the process SIGTERM, caught by the context as
// in run.
func TestServeSIGTERM(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	sock, path := testSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		io.WriteString(w, "done")
	}))
	tcp := newHTTPServer(quiet, http.NotFoundHandler())
	tcp.Addr = "127.0.0.1:0"

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- serve(ctx, quiet, tcp, sock) }()

	// A request in flight on the socket when the signal comes.
	answer := make(chan string, 1)
	go func() {
		res, err := unixClient(path).Get("http://mcp/mcp")
		if err != nil {
			answer <- err.Error()
			return
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		answer <- string(b)
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the request did not arrive")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("no SIGTERM")
	}
	select {
	case err := <-served:
		t.Fatalf("serve returned with a request in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if a := <-answer; a != "done" {
		t.Errorf("the request in flight got %q", a)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("serve: %v", err)
		}
	case <-time.After(2 * shutdownTimeout):
		t.Fatal("serve did not return")
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket after the stop: %v", err)
	}
	if _, err := unixClient(path).Get("http://mcp/mcp"); err == nil {
		t.Error("the socket still answers")
	}
}

func TestServeTCPFails(t *testing.T) {
	t.Parallel()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	sock, path := testSocket(t, http.NotFoundHandler())
	tcp := newHTTPServer(quiet, http.NotFoundHandler())
	tcp.Addr = busy.Addr().String()

	done := make(chan error, 1)
	go func() { done <- serve(context.Background(), quiet, tcp, sock) }()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve: %v, want the listener's error", err)
		}
	case <-time.After(2 * shutdownTimeout):
		t.Fatal("serve did not return")
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket after the failure: %v", err)
	}
}
