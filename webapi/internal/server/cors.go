// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"net/http"
	"strings"
)

// Cross-site use of the public content: the token-addressed file links
// (GET /files/{token}), the client bundle's assets (GET
// /app/assets/...) and the JSON API's GET and HEAD answers (/api/...).
// Any site's scripts may read them (fetch, a canvas, a font, an
// EventSource), but never with credentials. Browsers leave the SameSite=Lax
// session cookie off another site's requests, so these are served as
// anonymous ones; and the allowed origin is the literal "*", which a
// browser does not honour for a credentialed request, so even one that
// carried a session could not be read by the other site. No site can
// borrow a signed-in viewer's access (big files, audit rows in their
// name); of the API, another site reads only what a signed-out visitor
// sees, such as the public chats of exposed groups. A fixed value also
// keeps one cached copy right for every site behind a shared cache.
// The pages send no CORS headers, nor does any API method but GET and
// HEAD: another site's script never reads what a POST, PATCH or DELETE
// answered (a login attempt, say).

// publicCORSExpose lists the headers a cross-site script may read
// besides the CORS-safelisted ones, for range reads and file names.
const publicCORSExpose = "Accept-Ranges, Content-Disposition, Content-Range, ETag"

// publicCORSMaxAge is how long, in seconds, a browser may reuse a
// preflight's answer.
const publicCORSMaxAge = "86400"

// setPublicCORS marks an answer of a public route readable by any
// site, without credentials.
func setPublicCORS(h http.Header) {
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Expose-Headers", publicCORSExpose)
}

// publicPreflight answers a CORS preflight (OPTIONS) for the public
// routes: a cross-site request that sends a header a browser does not
// let through unasked, such as a Range of several ranges.
func (s *Server) publicPreflight(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	setPublicCORS(h)
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Range, If-Range, If-Modified-Since, If-None-Match")
	h.Set("Access-Control-Max-Age", publicCORSMaxAge)
	w.WriteHeader(http.StatusNoContent)
}

// apiCORS wraps the router: a GET or HEAD under /api/ is answered with
// Access-Control-Allow-Origin: *, whatever the handler answers (a 401
// included), and a preflight is approved for GET and HEAD only. Any
// other method, and a preflight for one, passes through without CORS
// headers, so the browser refuses it. It runs before the router, as
// the route table holds no OPTIONS for the API.
func apiCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			w.Header().Set("Access-Control-Allow-Origin", "*")
		case http.MethodOptions:
			switch r.Header.Get("Access-Control-Request-Method") {
			case http.MethodGet, http.MethodHead:
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", "*")
				h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Last-Event-ID")
				h.Set("Access-Control-Max-Age", publicCORSMaxAge)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
