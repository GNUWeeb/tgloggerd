// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// preflightFor sends a browser's preflight for method on path.
func preflightFor(h http.Handler, path, method string) *http.Response {
	r := httptest.NewRequest(http.MethodOptions, path, nil)
	r.Header.Set("Origin", "https://elsewhere.example")
	r.Header.Set("Access-Control-Request-Method", method)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result()
}

// Any site's scripts may read the JSON API's GET and HEAD answers,
// errors included, never with credentials; a preflight is approved for
// GET and HEAD only, and nothing a write answers is readable.
func TestAPICORS(t *testing.T) {
	t.Parallel()
	e := newMediaEnv(t, mediaOpts{})

	// A signed-out answer and a refusal (401) both carry the header.
	for _, path := range []string{"/api/health", "/api/entities"} {
		g := e.get(path, "", "Origin", "https://elsewhere.example")
		if v := g.h.Get("Access-Control-Allow-Origin"); v != "*" {
			t.Errorf("GET %s (%d): Access-Control-Allow-Origin = %q, want *", path, g.status, v)
		}
		if v := g.h.Get("Access-Control-Allow-Credentials"); v != "" {
			t.Errorf("GET %s: Access-Control-Allow-Credentials = %q, want none", path, v)
		}
	}

	// A GET or HEAD preflight is approved, for any API path.
	for _, m := range []string{http.MethodGet, http.MethodHead} {
		res := preflightFor(e.h, "/api/chats/group/1/messages", m)
		if res.StatusCode != http.StatusNoContent ||
			res.Header.Get("Access-Control-Allow-Origin") != "*" ||
			!strings.Contains(res.Header.Get("Access-Control-Allow-Methods"), m) {
			t.Errorf("%s preflight: %d %v", m, res.StatusCode, res.Header)
		}
	}

	// A preflight for a write is not approved, and a write's answer
	// carries no CORS header, so another site cannot read it.
	for _, m := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete} {
		res := preflightFor(e.h, "/api/login", m)
		if res.StatusCode == http.StatusNoContent ||
			res.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s preflight approved: %d %v", m, res.StatusCode, res.Header)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/api/login",
		strings.NewReader(`{"username":"nobody","password":"wrong-password"}`))
	r.Header.Set("Origin", "https://elsewhere.example")
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = "192.0.2.9:4321"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if v := w.Result().Header.Get("Access-Control-Allow-Origin"); v != "" {
		t.Errorf("POST /api/login (%d): Access-Control-Allow-Origin = %q, want none",
			w.Code, v)
	}

	// The pages stay same-site.
	g := e.get("/login", "", "Origin", "https://elsewhere.example")
	if v := g.h.Get("Access-Control-Allow-Origin"); v != "" {
		t.Errorf("GET /login: Access-Control-Allow-Origin = %q, want none", v)
	}
}
