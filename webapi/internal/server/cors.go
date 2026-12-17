// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import "net/http"

// Cross-site use of the public content: the token-addressed file links
// (GET /files/{token}) and the client bundle's assets (GET
// /app/assets/...). Any site's scripts may read them (fetch, a canvas,
// a font), but never with credentials. Browsers leave the SameSite=Lax
// session cookie off another site's requests, so these are served as
// anonymous ones; and the allowed origin is the literal "*", which a
// browser does not honour for a credentialed request, so even one that
// carried a session could not be read by the other site. No site can
// borrow a signed-in viewer's access (big files, audit rows in their
// name). A fixed value also keeps one cached copy right for every site
// behind a shared cache.
// The JSON API, the pages and the live events send no CORS headers.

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
