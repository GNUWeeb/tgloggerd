// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"time"

	"tgloggerd/webapi/internal/logdb"
)

// /mcp on a Unix socket (WEBAPI_MCP_SOCKET), for a reader that cannot
// reach the TCP listener: a container under another Docker daemon on
// the same host, sharing a host directory with this service
// (docs/design/decisions/2026-12-22-mcp-socket.md).
//
// The socket serves /mcp and nothing else. Its router is a mux of its
// own holding only /mcp's three routes, not the service's mux behind a
// filter, so a route added to the service later cannot appear on the
// socket. The handlers are the TCP ones on the same Server: the same
// token check, scope, policy, MCP_THREADS slots and read record.
//
// A Unix connection has no address: Go gives such a request an empty
// or "@" RemoteAddr. The socket's requests are named "unix:<path>"
// instead, in the request log and the read record, and the
// X-Forwarded-For chain is never read for them: trusted proxies are
// TCP peers, and whatever a client on the socket puts in that header
// is its own claim.

// mcpSocketHandler is the socket's handler: /mcp's routes, with the
// request log, every request's client named after the socket.
func (s *Server) mcpSocketHandler(path string, counts *logdb.CountCache) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", s.postMCP)
	mux.HandleFunc("GET /mcp", s.getMCP)
	mux.HandleFunc("DELETE /mcp", s.deleteMCP)
	return socketClient("unix:"+path, s.logRequests(withCounts(counts, mux)))
}

// socketClient names every request's client, for clientIP and the
// request log's remote, in place of withClient.
func socketClient(client string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), clientKey{}, client))
		r.RemoteAddr = client
		next.ServeHTTP(w, r)
	})
}

// mcpSocketMode is the socket's mode: its owner (this service) and its
// group (the reader's) may connect, nobody else.
const mcpSocketMode fs.FileMode = 0o660

// ListenMCPSocket binds the Unix socket at path, with mode 0660
// whatever the umask, and gives it group gid when gid >= 0 (else it
// keeps the group it was created with, the directory's when that is
// set-group-ID). A socket left at path by a service that stopped
// without removing it is replaced; one that still answers, or a file
// of any other kind, is an error and stays as it is. Closing the
// listener removes the socket.
func ListenMCPSocket(path string, gid int) (net.Listener, error) {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	case fi.Mode().Type() != fs.ModeSocket:
		return nil, fmt.Errorf("%s exists and is not a socket (%s); not replacing it",
			path, fi.Mode().Type())
	default:
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("%s is in use by another process", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("removing the stale socket: %w", err)
		}
	}

	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Until the chmod the socket has the umask's mode: 0750 under the
	// containers' umask 027, which is stricter. The directory admits
	// only the owner and the reader's group either way.
	if err := os.Chmod(path, mcpSocketMode); err != nil {
		ln.Close()
		return nil, err
	}
	if gid >= 0 {
		if err := os.Lchown(path, -1, gid); err != nil {
			ln.Close()
			return nil, fmt.Errorf("giving the socket group %d: %w", gid, err)
		}
	}
	return ln, nil
}
