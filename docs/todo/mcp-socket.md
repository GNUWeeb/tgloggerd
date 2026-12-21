# mcp-socket

Let the Go service also serve /mcp, and nothing else, on a Unix
socket in a host directory, for a reader under another Docker daemon
on the same host.

## Why

The web service listens on TCP only. A container under another
Docker daemon cannot join tgloggerd's network, so today it can reach
/mcp only through the host's bridge forwarding or the public site. A
host directory can be shared between the two.

## Scope

- A setting (WEBAPI_MCP_SOCKET, a path) adds the listener; unset,
  nothing changes.
- The socket serves POST /mcp and its 405s for GET and DELETE; every
  other path is 404. Same authentication, scope, policy, MCP slots
  and read record as over TCP.
- Mode 0660 (group configurable if needed); a stale socket is
  replaced at start and removed at stop.
- An optional compose override or profile adds the bind mount and
  the setting, following the render-socket and x-mask-env patterns,
  so the default stack is unchanged.
- Logs and the read record name the socket as the client address.
  The record's client is clientIP(r) (web_mcp_reads.client, text of
  up to 255 characters), so it is enough for the socket's handler to
  put the socket's name where withClient puts the address; the table
  needs no change.
- The operator's steps (directory, owner, shared group, mode)
  documented without real paths, user names or ids.

## Depends on

- mcp-reader-fields

## Done when

- With the setting, POST /mcp over the socket works with a token and
  fails without one; GET /, /api/health, /files/... and a chat page
  over the socket are 404; the socket's mode is 0660; a stale socket
  file is replaced at start.
- A token owned by a member with only the MCP tokens ability, scoped
  to one federation, limited to the search and group-list tools, with
  no file URLs and hide deleted, reads an MCP-readable, not
  web-public group through the socket, and nothing else.
