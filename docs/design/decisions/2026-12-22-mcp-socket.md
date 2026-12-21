<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, /mcp on a Unix socket

For the mcp-socket item: how a program on the same host, under another
Docker daemon, reaches /mcp. It cannot join tgnet (a network is one
daemon's); today it would go through the host's bridge forwarding or
the public site. A host directory can be shared between the daemons.

## The setting

- `WEBAPI_MCP_SOCKET`: an absolute path (at most 107 bytes, a socket
  address's limit). Set, the Go service also serves /mcp on a Unix
  socket there; unset, it listens on TCP alone, as before. A relative
  or too long path stops the start.
- `WEBAPI_MCP_SOCKET_GROUP`: a numeric group id for the socket, only
  for a directory that does not give it the right group. Numeric
  because the image has no entry for a host group; the service must be
  in the group (compose `group_add`), as an unprivileged process can
  give its file only a group it is in. Set without the socket, it stops
  the start.

## What the socket serves

- `POST /mcp` and the `405`s of `GET` and `DELETE /mcp`; every other
  path is `404`. The socket's router is a mux of its own with those
  three routes written out (`mcpSocketHandler`), not the service's mux
  behind a filter: a route added to the service later cannot appear on
  the socket by mistake. The test asks for the pages, `/api/health`,
  `/files/...`, a chat page and its JSON, `/mcp-admin` and the token
  API over the socket and wants `404` from each.
- The handlers are the TCP ones, on the same `Server`
  (`NewHandlers` builds both from one `Deps`): one token check, one
  scope, one policy, one set of `MCP_THREADS` slots shared by both
  listeners, one read record. No second `Server`, which would have had
  slots of its own and doubled the calls that may run at once.

## The client's name

- A Unix connection has no address; Go gives such a request an empty or
  `@` `RemoteAddr`. Every request on the socket is named `unix:` and
  the socket's path, for `clientIP` (so the read record's `client`)
  and the request log's `client` and `remote`. `web_mcp_reads.client`
  is text of up to 255 characters, so the table needs no change.
- The socket's chain does not go through `withClient`, so
  `X-Forwarded-For` is never read on it, whatever
  `WEBAPI_TRUSTED_PROXIES` says. Trusted proxies are TCP peers; on the
  socket the header is only its client's claim. The test trusts every
  address and sends the header over the socket, and wants it in
  neither the record nor the log.

## The socket file

- Made with mode `0660` whatever the umask (a `chmod` right after the
  bind; until then it has the umask's mode, `0750` under the
  containers' `027`, which is stricter, inside a directory that admits
  only its owner and group). The process umask is never changed: it is
  the whole process's.
- At start, what is at the path:
  - nothing: the socket is made;
  - a socket that refuses a connection (a service that stopped without
    removing it, a crash): removed and made again;
  - a socket that accepts one (another instance): the start fails;
  - a file, a directory, a link: the start fails and it stays as it
    is. A wrong path must never delete an operator's file.
- Removed at stop: shutting the socket's server down closes its
  listener, which unlinks it. A crash leaves it, and the next start
  replaces it.
- SIGTERM shuts both servers down side by side within the shutdown
  timeout, so requests in flight on either finish; the read record is
  flushed after both have stopped, as before. A listener that fails
  stops the other too.

## The directory, and compose

- The operator creates the host directory: owned by the uid the webapi
  container runs as (`TG_UID`), so the service can make the socket;
  its group one shared with the reader; mode `2750`. The set-group-ID
  bit gives the socket the directory's group without a `chown`, so the
  service needs no supplementary group; the reader, in the group,
  reaches the socket (group `rw` on it, `x` on the directory); nobody
  else can.
- `docker-compose.mcp-socket.yml`, an override added with `-f` or
  `COMPOSE_FILE`, bind-mounts `TG_MCP_SOCKET_DIR` at
  `/run/tgloggerd-mcp` in the webapi service and sets
  `WEBAPI_MCP_SOCKET=/run/tgloggerd-mcp/mcp.sock`. The mount has
  `create_host_path: false`, as discordd's sessions have: a missing
  directory is an error, not a new one owned by root with the wrong
  group. An override file rather than a profile: a profile selects
  services, and this changes an existing service. Without the file,
  `docker compose config` of the default stack is byte for byte as
  before (checked).
- No new grant, migration or API: `webapi/openapi.yaml` is unchanged,
  as the socket serves the existing /mcp.
