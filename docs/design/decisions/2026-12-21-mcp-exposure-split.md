<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-21, Readable over MCP and public on the web

Decided by the project owner on 2026-12-21, for the exposure list,
following [2026-11-21-chat-live-public.md](2026-11-21-chat-live-public.md):

- An exposed group (a row of `telegram_public_groups`) has two
  properties, each on or off: `mcp_readable`, the MCP endpoint reads
  it, and `web_public`, its chat is public on the web to signed-out
  visitors. Both are on by default (migration 000055), so every group
  exposed before the split keeps both and no answer changes. A row
  with both off would be the same as no row and is never stored: the
  group is withdrawn instead.
- The web's database account gets UPDATE on the two columns, next to
  the note, in `docker/mysql/web-grants.sql`, which the daemon applies
  after its migrations on every start.
- Reason: a group could not be given to an MCP reader, such as a bot
  that reads one chat's history, without also publishing its chat.
  MCP access must never publish a group.

Chosen with it, in the change that made the split:

- POST `/api/mcp/groups` takes both properties, each on when left out;
  PATCH takes any of the note and the two properties. A body or a
  change that leaves neither on is refused (400 `no_exposure`).
- Each change of a property is audited (`mcp_exposure`, one row per
  property: `group <id> web_public on -> off`); a group exposed with
  only one property says which in its `mcp_expose` row (`(mcp_readable
  only)` or `(web_public only)` before the note).
- The down migration withdraws a group that has only one property
  before dropping the columns, so a rollback never makes a group that
  was readable over MCP only public on the web. Those exposures are
  lost on a rollback; their ownership records stay.

## Every reader of the table, and the property it follows

MCP (`mcp_readable = 1`):

- `webapi/internal/mcp/gate.go`, `telegram.readable`: the gate of every
  MCP tool, message and group tools alike.
- `webapi/internal/logdb/mcpadmin.go`, `ExposedGroupIDs`: whether a
  token's scope entry reaches its group (`mcpscope.go`,
  `not_exposed`).
- `ExposedStats`: the counts of the MCP index page.
- The token form's group options (`scopeOptions` in `mcpscope.go`,
  from `ExposedGroups`): a token reads only these groups.

Web, signed out (`web_public = 1`):

- `webapi/internal/logdb/entities.go`, `groupQuery`: the exposure joined
  with the condition, so `Group.Exposed` and `OpenChat` (the chat page,
  its JSON feed, the server-rendered pages, the public Files and Polls
  tabs, the public group page) follow it. The group summary's
  `exposed` (shown as "public") follows it too.
- `webapi/internal/logdb/chat.go`, the link preview's target: a preview
  of a message in another chat is shown when that chat is public.
- `webapi/internal/logdb/exposure.go`, `ExposedGroupsAmong`: the live
  streams' exposed topics outside the viewer's scope, checked when a
  stream opens and re-read (`events.go`, `liveExposed`, `liveRecheck`).
- `webapi/internal/logdb/ownable.go`, `AllWebPublicGroupIDs`: the
  signed-out streams' snapshot (`publiclive.go`, refreshed at once when
  `web_public` changes, as on a withdrawal).
- `webapi/internal/logdb/search_entities.go`, the groups page's
  `exposed` column and filter (the "public" mark).
- The signed-out window cache (`publicwindow.go`) does not read the
  table; it keeps an answer for its lifetime, after a withdrawal as
  after `web_public` is turned off.

The row itself, either property:

- `ExposedGroups` (the administration's list, with both properties),
  `ExposeGroup`, `UnexposeGroup`, `SetExposure` and `IsExposed`: the
  row is what an administrator adds, changes and withdraws.
- `webapi/internal/logdb/ownable.go`, `AllExposedGroupIDs`, read by
  `cmd/webapi/assign.go`: the `mcp_group` resource an owner holds is
  the row.
- The daemon, `src/tgloggerd/DB.cpp`, `listContactBackfillUsers`: the
  senders of exposed groups are looked up first because their names
  show as a stand-in until then, both in MCP answers
  (`webapi/internal/mcp/source.go`) and to signed-out visitors. It
  should follow either property, which is what reading every row
  means, since a row with both off is never stored: it needs no
  change. Its test (`contact_backfill_db_test.cpp`) inserts a row with
  the defaults, both on.
