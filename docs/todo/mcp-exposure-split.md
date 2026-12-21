# mcp-exposure-split

Make "readable over MCP" and "public on the web to signed-out
visitors" two independent properties of each exposed group.

## Why

One list, telegram_public_groups, decides both (web/docs/mcp.md,
"Exposure"; decision 2026-11-21-chat-live-public). A private group
cannot be given to an MCP reader, such as a bot reading one chat's
history, without also publishing the chat to anyone who is not
signed in.

## Scope

- Two columns on telegram_public_groups, both defaulting to on, so
  every group exposed today keeps both and no answer changes.
- The MCP gate (webapi/internal/mcp/gate.go) reads the MCP property;
  every signed-out path reads the web property: the chat page, its
  JSON feed, the signed-out live stream and its exposure re-reads,
  the signed-out cache and the server-rendered pages. Every reader of
  the table is listed, with its choice, in the decision file.
- The admin UI and /api/mcp/groups set both properties; each change
  writes a web_audit row as exposure changes do.
- The web account gets UPDATE on the two new columns alone, in
  docker/mysql/web-grants.sql, which the daemon applies after its
  migrations; the README's upgrade notes say so.

## Design notes

- The migration is additive (ALTER ... ADD COLUMN with a default) and
  must not change any answer.
- A row with both properties off is the same as no row; the admin
  removes the row instead of storing that state.

## Depends on

Nothing.

## Done when

- A member token scoped to a federation reads a group that is
  MCP-readable and not web-public, while the group's signed-out chat
  page, JSON feed and live stream refuse a signed-out visitor; the
  reverse holds for a web-public, not MCP-readable group; an existing
  exposed group is unchanged on both sides.
- scripts/test-web.sh --go-only (with -race, with and without the
  search engine), scripts/check-migrations.sh and
  scripts/test-dbmigrate.sh pass.
