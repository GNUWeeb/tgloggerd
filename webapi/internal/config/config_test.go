// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package config

import (
	"strings"
	"testing"
)

// WEBAPI_MCP_SOCKET and WEBAPI_MCP_SOCKET_GROUP.
func TestMCPSocket(t *testing.T) {
	long := "/" + strings.Repeat("a", maxSocketPath)
	for _, c := range []struct {
		path, group string
		want        string
		gid         int
		err         bool
	}{
		{"", "", "", -1, false},
		{"/run/mcp/mcp.sock", "", "/run/mcp/mcp.sock", -1, false},
		{"/run/mcp//mcp.sock", "1234", "/run/mcp/mcp.sock", 1234, false},
		{"/run/mcp/mcp.sock", "0", "/run/mcp/mcp.sock", 0, false},
		{"run/mcp.sock", "", "", 0, true},
		{long, "", "", 0, true},
		{"/run/mcp/mcp.sock", "staff", "", 0, true},
		{"/run/mcp/mcp.sock", "-1", "", 0, true},
		{"", "1234", "", 0, true},
	} {
		got, gid, err := mcpSocket(c.path, c.group)
		if (err != nil) != c.err || got != c.want || (err == nil && gid != c.gid) {
			t.Errorf("mcpSocket(%q, %q) = %q, %d, %v", c.path, c.group, got, gid, err)
		}
	}
}
