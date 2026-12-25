<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# MCP server (`/mcp`)

A [Model Context Protocol](https://modelcontextprotocol.io) endpoint that lets a language
model query the Telegram archive. Read-only, bearer-authenticated, and restricted to
groups an administrator has explicitly exposed.

The Go service serves it (`webapi/internal/mcp`, transport in
`webapi/internal/server/mcp.go`). It is the port of the retired Drogon web's endpoint, which
was built on gwmcp, a C++ library since removed from the tree, and it answers as that endpoint did, byte for byte: its tests replay a
set of requests against the Drogon web's captured answers (`webapi/README`, MCP). This
document covers the HTTP transport, authentication, the filter grammar, and the tools. One
difference: the Go service authorises a token by its owner, the Drogon web did by its
minter (see [Authentication](#authentication)).

## Exposure — the part that matters

**Nothing is readable until an admin adds it.** `/mcp-admin/groups` manages
`telegram_public_groups`. Each exposed group has two properties, set independently
(migration 000055, [decision](../../docs/design/decisions/2026-12-21-mcp-exposure-split.md)):

- `mcp_readable`: the MCP endpoint reads the group. Every message query is ANDed with
  the groups that have it (bound as constants, see Performance notes):

  ```sql
  AND m.chat_id IN (SELECT group_id FROM telegram_public_groups WHERE mcp_readable = 1)
  ```

- `web_public`: the group's chat is public on the web to signed-out visitors.

Both are on for a group exposed without saying otherwise, and for every group exposed
before the split, so such a group is read over MCP and public on the web as before. A
group can be given to an MCP reader without publishing it (`web_public` off), or
published without being read over MCP (`mcp_readable` off). A group with both off is not
stored: withdraw it instead. The MCP gate never reads `web_public`, and no signed-out
path reads `mcp_readable`.

**`web_public` makes a group's chat public on the web.** For such a group,
`/groups/<id>/chat` and the JSON feed behind it (`/v1/chats/group/<id>/messages`), its
signed-out live stream and its public Files and Polls tabs answer without a session, and
the media they link (`/files/<token>`) was already public by design. Nothing else opens
up: `/users/<id>`, the group's detail and admin pages, search
and every list page still require signing in, and an unlisted group's chat (or that of
a group readable over MCP only) still redirects to `/login` -- the same answer whether
or not the group exists. In the anonymous view a
reply quoting a message from *another* chat shows no preview, since that chat may not be
listed. A signed-in session takes precedence: it sees any group, as before.

Consequences, all verified against the running server:

- With an empty allowlist, every message tool returns zero rows.
- Naming a private group in a filter returns **zero rows, not an error** — the gate is a
  conjunction, so it cannot be argued with.
- An `or` that names a private group beside an allowed one still yields only the allowed
  one's messages.
- `telegram_private_messages` — direct messages — is referenced in
  `webapi/internal/mcp/` only by `private.go`, which is read only
  for a private chat in a superadmin's token scope (below). That is a grep-checkable
  invariant, not a convention (the Go package's tests check it).

Publicness is **curated, not derived**. A group having an active public username is shown
in the admin UI as a hint and is never acted on; see `migrations/000022` for why.

`telegram_get_users` is deliberately *not* gated: it describes accounts, not
conversations, and returns the same profile data the web UI already shows — including
phone numbers where the archive has them, unless the token's policy
[hides them](#token-policy-go-service). On a token a member or an admin owns, the
user tools (`telegram_get_users`, `telegram_get_user`, `telegram_get_user_history`)
describe only the users that owner sees on the web
([decision](../../docs/design/decisions/2026-11-22-mcp-token-owner-view.md)), by the
web's own rule (`scope.UserFilter`): an admin sees every user, a member the senders and
admins of its granted groups, exposed or not. Any other id answers exactly as an id the
archive does not hold: `telegram_get_user` the same error, `telegram_get_user_history`
every category empty, `telegram_get_users` leaves it out. Tokens of superadmins, and
tokens without an owner record, are unchanged.

### Token scopes (Go service)

A token may be narrowed to a **scope**
([decision](../../docs/design/decisions/2026-11-20-mcp-token-scope.md),
`web_mcp_token_scopes`, web migration 000019): a set of federations, groups and, on a
superadmin's token only, private chats. The exposure list still decides; the scope only
narrows it, except for private chats.

- No entries: every exposed group, as before. Every token minted before scopes is such
  a token, and its answers are unchanged, byte for byte.
- Entries: the exposed groups named by a `group` entry or in a `federation` entry
  (Default, id 0, is the groups in no other federation), plus the `private` chats. A
  group that is not exposed is never reached, whatever names it.
- A token a **member** or an **admin** owns reads only the exposed groups its owner
  sees on the web: for a member those within its own grants
  ([decision](../../docs/design/decisions/2026-11-21-mcp-token-owner-grants.md)), for
  an admin every group but those a superadmin hid from it
  ([decision](../../docs/design/decisions/2026-11-22-mcp-token-owner-view.md)). Its
  entries narrow within that, never beyond it, and no entries is every exposed group
  within it. Tokens of superadmins, and tokens without an owner record, are not bounded
  so. One function builds the owner's web scope from its account (`mcp.OwnerScope`),
  for `/mcp` and for the token list alike.
- Read on every request: a group added to or taken out of a federation, a group
  withdrawn from MCP or exposed again, a token changing owner, a grant given to or
  withdrawn from a member owner and a group hidden from or shown to an admin owner
  count from the next request on.
- An entry that reaches nothing stays (a deleted federation, a withdrawn group, a
  private chat on a token now owned by an admin or a member, an entry outside what a
  member or admin owner sees). A token whose every entry
  is inactive reads **nothing**; it never falls back to every exposed group.
- The one place in the code: `telegram.readable` (`webapi/internal/mcp/gate.go`). The
  transport resolves the token's entries into a `Reach` (`scope.go`) per request and puts
  it in the request's context; every tool asks `readable`, which applies it to the
  exposure list. A scope that cannot be read fails the request with 500 rather than read
  unnarrowed.

A private chat is read by **naming it**: pass its chat id (the peer user's id, positive)
as `group_id` to `telegram_search_messages`, `telegram_list_recent_messages`,
`telegram_get_messages`, `telegram_get_message_history`, `telegram_popular_words`,
`telegram_top_messages`, `telegram_reply_pairs`, `telegram_list_group_senders`,
`telegram_count_user_messages` or `telegram_message_activity`. The answers have the
groups' shape: `group_id` is the chat id, `group_title` the peer's name, and there are
no channel posts. A private message also carries `is_outgoing`, true for one the
logging account sent (with `compact`, only when true; `fields` may name it, though it
is not in the tools' field lists, so group answers are unchanged). Such a message has
the logging account as its sender (`sender_user_id`, `sender_name`,
`sender_username`), as the web's chat shows it, once the daemon has reported the
account (`GET /v1/status`); until then its sender is 0 with an empty name. The same
holds for `telegram_get_message_history` (`sender_user_id`, `is_outgoing`), for
`telegram_list_group_senders`, which lists the logging account among the chat's
senders, for `telegram_message_activity`, which counts it as one, and for
`telegram_count_user_messages` and a `sender_user_id` filter, which count its messages
under its id. Searching or listing recent messages without a `group_id` covers groups
only, and the group tools
(`telegram_get_group`, `telegram_get_group_history`, `telegram_list_group_admins`)
answer a private chat's id as any unreadable id. `telegram_list_groups` adds
`private_chats` (`chat_id`, `name`, `username`) and a `private_chats_note` saying how to
read them, only for a token that has any, so every other answer stays as it was.

### Token policy (Go service)

A token may also carry a **policy**
([decision](../../docs/design/decisions/2026-12-21-mcp-token-policy.md),
web migration 000022), for a token given to a program that cannot be fully trusted,
such as a bot that answers in a chat. Its settings are independent:

- **Tools** (`allowed_tools`): the tools it may call; none for every tool. Any other
  tool does not exist for it: `tools/list` lists only the allowed ones, and a call of
  another answers exactly as an unknown tool (`-32602`, `Unknown tool: <name>`),
  whatever its arguments, and is recorded as one (`rpc_error`). An allowlist naming no
  current tool allows nothing.
- **No file URLs** (`no_file_urls`): no answer carries a `/files` link: not `url` of
  `media` (messages, earlier versions, a message's history), not a link preview's
  `image.url`, not `photo_url` (`telegram_list_groups`,
  `telegram_get_group`), `profile_photo_url` (`telegram_get_user`) or the photo
  histories' `url`. File ids, type, size, file name, extension and `stored` stay, and
  so do the message text, URLs written in it included, and a link preview's `url` and
  `display_url`, the address of the page it shows
  ([decision](../../docs/design/decisions/2026-12-22-mcp-preview-address.md)).
- **Hide deleted** (`hide_deleted`): deleted messages do not exist for it. The gate
  leaves them out of every message tool whatever the filter says (`deleted = true`,
  `deleted_at`, `order_by: "deleted_at"` find nothing); their edit history, link
  preview and deletion details are not reachable, an id asked for by
  `telegram_get_messages` is in `missing_ids` and `telegram_get_message_history`
  answers as for an unknown id; popular words, the senders' leaderboard,
  `telegram_count_user_messages` and `telegram_message_activity` do not count them;
  `telegram_top_messages`, `telegram_reply_pairs` and a row's `reply_count` leave out
  deleted messages and deleted replies alike; and `telegram_get_group`'s first and last
  message dates and `telegram_list_groups`' `last_message_date` are the live messages'.
  The stored counters
  (`message_count` of groups and users, `messages_total`, `distinct_senders`) still
  count them.
- **Require a chat** (`require_group_id`, web migration 000023,
  [decision](../../docs/design/decisions/2026-12-22-mcp-require-group.md)): each call
  names the chat it reads. `telegram_search_messages` and
  `telegram_list_recent_messages`, the message tools that otherwise read every group in
  the scope when called without a `group_id`, answer an `isError` result instead: `this
  token must name one chat: pass group_id`. `null` is no `group_id`, and a `group_id`
  condition inside the filter does not count: it need not bound the filter. Other tools
  answer as without the setting: `telegram_list_groups` still lists the groups there are
  to name, and `telegram_get_group` still takes `group_ids`, which names each group and
  returns no message. It is a guard against a program's mistake and not a narrower scope:
  the token still reads any chat of its scope, one per call.
- **Link unstored files** (`link_unstored_files`, web migration 000024,
  [decision](../../docs/design/decisions/2026-12-23-mcp-unstored-links.md)): the one
  setting that gives more. A message's file that is not stored (`media`, in messages,
  earlier versions and a message's history) and a link preview's `image` carry a `url`
  too, still with `stored: false`, when a request without a session may have it fetched:
  its size is known and under `TG_MAX_STORE_FILE_SIZE`, and the daemon's API is
  configured. Opening the link fetches the file from Telegram and stores it
  ([Opening a file link](#opening-a-file-link)). Group photos, profile photos and the
  photo histories keep to stored files. **No file URLs** wins over it.
- **Hide phone numbers** (`hide_phone_numbers`, web migration 000025,
  [decision](../../docs/design/decisions/2026-12-23-mcp-hide-phones.md)): no user tool
  knows of phone numbers. `telegram_get_user` and the rows of `telegram_get_users` have no
  `phone_number`, `telegram_get_user_history` has no `phone_numbers`, and asking for
  either, as a filter field or a kind, is the `isError` result of an unknown one, so a
  number can not be confirmed by searching for it. The descriptions in `tools/list` still
  name them. Text is not looked into: a number written in a message, a bio or a name
  stays.

The defaults are a token's behaviour before the policy, so a token without one answers
byte for byte as before. The policy is read with the token on every request. Each part
is enforced in one place: the allowlist in `Server` (`protocol.go`), the URLs in
`telegram.fileURL` and the row emitter (`messageRow`), deleted messages (`liveCond`) and
the required chat (`chatGate`) in the gate (`gate.go`).

## Authentication

`Authorization: Bearer tgmcp_<64 hex>`, minted at `/mcp-admin/tokens`.

A token may also be passed in the query string, for clients that accept only a URL and
offer no way to set a header:

```
POST /mcp?key=tgmcp_<64 hex>
```

The header is preferred whenever both are present. **The query string is genuinely
weaker** and it is worth being deliberate about: unlike a header, it is recorded in
reverse-proxy and CDN access logs, kept in browser history, and leaked in the `Referer`
of any outbound link. Behind Cloudflare, assume the token reaches their request logs.

What limits the damage is that tokens are per-client, named, individually revocable, and
stored only as a hash. So the practical advice is: **mint a separate token for
query-string use**, name it accordingly, and revoke it on its own if you ever need to —
without disturbing clients that authenticate properly.

Shown once and stored only as a SHA-256, so a database dump grants nobody access. Lose one
and you revoke it and mint another. Revoking stamps `revoked_at` rather than deleting, so
the audit trail survives. A token is authorised by its current **owner**, not by the
account that minted it: it works while its owner is active and, for a member, holds
`mcp_tokens`; a token with no owner record counts as the superadmins' and works while an
active superadmin exists. Deactivating an account, or taking `mcp_tokens` from a member,
stops the tokens it owns on their next request, and a token transferred to an active
owner keeps working after its minter is deactivated. A refused token gets the same 401 as
an unknown one. This is the Go service's rule; the Drogon web refused a token whose minter
was deactivated and nothing else.

This route carries no session filters. A page redirects to `/login` when the
cookie is missing, which is useless to a machine client — it would receive a 302 where it
expects JSON. `/mcp` answers a plain **401**.

### Why the 401 carries no `WWW-Authenticate` header

This looks like a bug and is not. OAuth is **optional** for MCP servers, but the header is
not decorative: a 401 carrying `WWW-Authenticate` is the signal that the server is an OAuth
protected resource, and clients *"MUST parse `WWW-Authenticate` headers and respond
appropriately"* — by fetching `/.well-known/oauth-protected-resource`, discovering an
authorization server, and attempting Dynamic Client Registration.

This server implements none of that, so sending the header advertised a flow that does not
exist. Claude Desktop duly probed the discovery endpoints, got 404s, and failed with
*"Couldn't register with tgloggerd's sign-in service… add an OAuth Client ID"* — never
reaching the token it had already been given.

**If OAuth is added later, add the discovery endpoints and the header together — never the
header alone.**

### A caveat on `?key=`

The authorization spec says access tokens **"MUST NOT be included in the URI query
string."** That rule is about OAuth access tokens and this server is not an OAuth resource
server, so it is not violating a rule it is subject to — but the practical consequence
stands: **query-string credentials are outside what MCP standardises, so no client is
obliged to support them.** Some pass the URL through verbatim and it works; others may
not. A client that can set a header should always use one.

## Transport

Streamable HTTP, in its minimal legal form. The spec requires one endpoint serving POST
and GET, but a server that never initiates messages may answer every POST with
`application/json` and decline GET — so there is **no SSE, no session store, no
streaming**.

| Request | Response |
|---|---|
| `POST` with a JSON-RPC request | `200`, `application/json` |
| `POST` with a notification | `202`, **empty body** |
| `GET` | `405` + `Allow: POST` (no SSE stream offered) |
| `DELETE` | `405` (stateless; no session to end) |
| Missing/revoked token, or one whose owner may not hold it | `401`, **no** `WWW-Authenticate` (see below) |
| Unsupported `MCP-Protocol-Version` | `400` |
| `Origin` not in `MCP_ALLOWED_ORIGINS` (when set) | `403` |

Protocol version `2025-06-18`; `2025-03-26` is accepted and assumed when the header is
absent.

### `Origin`

The spec asks servers to validate `Origin` as a DNS-rebinding defence. That guidance is
written for the common case of an MCP server on localhost with no authentication; this
endpoint is neither, and two stronger things already stand in a hostile page's way:

1. **A bearer token is required** — an attacker's page does not have one.
2. **No CORS headers are ever sent**, so a cross-origin page cannot *read* a response even
   if it manages to send a request; and the `application/json` content type forces a
   preflight this server does not answer, so it usually cannot send one either.

So **the default is to allow**. Set `MCP_ALLOWED_ORIGINS` to a comma-separated list (or
`*`) to restore strict checking — worth doing if this endpoint is ever exposed without a
token.

An earlier version refused any request carrying an `Origin` unless an allowlist was
configured. That rejected every legitimate browser-based and Electron client — including
Claude Desktop — with a **403 raised before authentication was even considered**, which
surfaced to the user as an unexplained sign-in failure. It broke real clients to defend
against an attack the token already prevents.

### Over a Unix socket

For a client on the same host that cannot reach the service's network (a container under
another Docker daemon), `WEBAPI_MCP_SOCKET` makes the Go service also serve `/mcp` on a
Unix socket in a host directory both share
([decision](../../docs/design/decisions/2026-12-22-mcp-socket.md)). Unset, nothing changes.

- The socket serves `POST /mcp` and the `405`s of `GET` and `DELETE /mcp`, exactly as
  above, and **nothing else**: every other path (the pages, `/api/...`, `/files/...`,
  `/mcp-admin`) is `404`.
- The same token, scope, policy, `MCP_THREADS` turns and [read record](#read-record) as
  over TCP. A request needs its token here as anywhere.
- Its client, in the request log and the read record, is `unix:` and the socket's path.
  `X-Forwarded-For` sent over the socket is ignored.
- The socket is `0660`; who can connect is decided by the directory's owner and group.

The operator's steps, once (webapi/README, "MCP over a Unix socket"):

1. Put the reader's user in a group shared with tgloggerd for this purpose. Its container
   must run with that host group, which a rootless or userns-remapped Docker daemon does
   not give it (connecting then fails with `EACCES`).
2. Create the host directory, owned by the uid the webapi container runs as (`TG_UID`),
   its group the shared one, mode `2750` (the set-group-ID bit gives the socket that
   group): `install -d -o <tg-uid> -g <shared-group> -m 2750 <dir>`.
3. In `.env`: `TG_MCP_SOCKET_DIR=<dir>` and
   `COMPOSE_FILE=docker-compose.yml:docker-compose.mcp-socket.yml` (or pass both files
   with `-f`). The override mounts `<dir>` at `/run/tgloggerd-mcp` and sets
   `WEBAPI_MCP_SOCKET=/run/tgloggerd-mcp/mcp.sock`.
4. Recreate the webapi service (`docker compose up -d webapi`; a restart keeps the old
   mounts).
5. The reader mounts `<dir>`, runs with the shared group, and posts to
   `<dir>/mcp.sock`:
   `curl --unix-socket <dir>/mcp.sock -H "Authorization: Bearer $TOKEN"
   -H 'Content-Type: application/json' -d @call.json http://localhost/mcp` (the host
   name is not used).

The service makes the socket at start, replacing one a stopped service left behind (it
refuses a file, a directory or a live socket at that path), and removes it at stop.

## Filter grammar

A node is exactly one of:

| Form | Meaning |
|---|---|
| `{"field": …, "op": …, "value": …}` | a condition |
| `{"and": [node, …]}` | all must hold |
| `{"or": [node, …]}` | any must hold |
| `{"not": node}` | negation |

Groups nest, so `(A OR B) AND NOT C` is expressible — which the flat grammar behind
[`/v1/search`](search-api.md) cannot do at all.

```json
{"and": [
  {"field": "text", "op": "match", "value": "kernel panic"},
  {"or": [{"field": "group_id", "op": "=", "value": -1009999999999},
          {"field": "group_id", "op": "=", "value": -1009999999998}]},
  {"not": {"field": "content_type", "op": "=", "value": "photo"}},
  {"field": "date", "op": "between", "value": ["2026-01-01", "2026-06-30"]}
]}
```

**Operators:** `=` `!=` `<` `>` `<=` `>=` `contains` `not_contains` `starts_with` `in`
`between` `is_null` `is_not_null` `match`. `text`, a full-text field, takes `match` and
`contains` only.

**Guards:** depth 8, 64 nodes, 512-byte values, 100 items in an `in`, and at most 4
`match` conditions and 4 `contains` conditions on `text`. A filter arrives from a model
and may be arbitrarily shaped by accident.

**Dates** accept `YYYY-MM-DD`, `YYYY-MM-DDTHH:MM:SS`, or an integer unix timestamp;
`m.date` is a unix BIGINT internally. An unparseable date is an error rather than a silent
`0`, because `0` is a legitimate stored value and would quietly match those rows.

A plain date (`YYYY-MM-DD`, no time) means that **whole day in UTC**: `=` matches any time
on it and `!=` none, `<=` and the upper value of `between` include it, `>` starts after it,
and `>=` and `<` start at its midnight; in an `in` list it stands for its day. So
`["2026-01-01", "2026-01-31"]` is all of January. A value with a time, or a unix
timestamp, is the instant it names; for a day in another time zone, give its bounds with
an offset, e.g. `2026-01-31T23:59:59+07:00`.

**`message_id`** is per chat, so a filter naming it anywhere needs the call's `group_id`;
without one the call is refused. Across every readable group the ids would name one
message in each, and the group list times the ids is enough ranges that MySQL gives up on
them and walks the whole date index instead, up to the statement timeout. To fetch known
messages, `telegram_get_messages` (a `group_id` and up to 100 ids) is the direct route; to
page by id, `order_by: "message_id"` ([below](#paging-a-live-archive)).

**`match`** is MySQL boolean-mode full text: `+must -exclude "phrase"` all work. Words
shorter than three characters are ignored by the index (`innodb_ft_min_token_size`).

A `match` value takes at most **10 terms**, a repeated word counting again and a quoted
phrase once, and at most **2 wildcards** (`word*`), each with at least **3 characters**
before the `*`; anything more is refused before it reaches MySQL. The reason is cost:
MySQL does not stop the part of a full-text search that expands wildcard terms at the
statement timeout, and that part grows with how many words of the index the terms expand
to, so unbounded terms and short prefix wildcards make a match expensive whatever the time
limit. The limits keep each match cheap. Terms are counted the way MySQL splits them:
letters, digits and `_` (and any non-ASCII character) make a word, everything else
separates words, so `e-mail*` is the wildcard `mail*`.

**`contains` on `text`** finds a literal piece of the text
([decision](../../docs/design/decisions/2026-12-22-mcp-text-contains.md)): short words
(`gw`), parts of words, and Japanese or Chinese, which `match` cannot split at spaces.
Nothing in the value is an operator. It compares as the column does: case and accents are
ignored, and so is hiragana or katakana, full or half width. A message without text
contains nothing, so a `not` around it keeps such a message.

No index serves it: every message it may match is read. So a call with it needs

- a `group_id`, the argument (a `group_id` condition in the filter does not count); a
  private chat of the token's scope works too;
- a range of dates that bounds the **whole filter**: `date` conditions that are the filter
  itself or sit in its outermost `and` (or an `and` within that), not under an `or` or a
  `not`. A start is required (`>=`, `>`, `=` or `between`); without an end (`<=`, `<`) the
  range ends now. It may be at most **92 days** long.

```json
{"group_id": -1009999999999, "order_by": "date",
 "filter": {"and": [
   {"field": "date", "op": "between", "value": ["2026-01-01", "2026-01-31"]},
   {"field": "text", "op": "contains", "value": "gw"}
 ]}}
```

The value has at least 1 character. A call that breaks one of these rules is an `isError`
result that says what to add or change. For a longer time, make several calls. `contains`
never changes the order of the answer: with a `match` beside it, relevance still is the
order unless `order_by` is given. `not_contains` and `starts_with` on `text` are refused.

### Three timestamps, and why that matters

A message carries three, and confusing them silently returns the wrong rows:

| Field | Means | Ask it for |
|---|---|---|
| `date` | when it was **sent** | "what was said last week" |
| `edit_date` | when it was **last edited** | "what changed last week" |
| `deleted_at` | when the deletion was **observed** | "what was removed last week" |

They are not interchangeable. A message sent in December 2022 and edited in December 2024
appears in **no** window on `date` — so "everything edited in December 2024", asked with a
`date` filter, misses it. Measured on this archive that exact query returns 74 messages by
send time and 75 by edit time; the one it drops is message `681387`, edited 735 days after
it was sent.

`edited` and `deleted` are the presence forms — `= true` for "it happened", `= false`
for "it did not" (`is_not_null` / `is_null` mean the same thing) — each compiled to
match how its column spells "never": `edited` reads a column that stores `0`,
`deleted` one that stores `NULL`.

Ordering on all three is index-backed (migration `000025`); see
[Performance notes](#performance-notes).

### Convenience fields

`sender_is_bot` filters on whether the author is a bot, joined from the user table, so bot
noise can be excluded without first discovering any bot's id:

```json
{"not": {"field": "sender_is_bot", "op": "=", "value": true}}
```

`text_length` compares the character count, for skipping megaposts during a scan
(`{"field": "text_length", "op": "<", "value": 500}`).

`sender_is_bot` is also a message row key, returned only when `fields` names it (a full
row and every other projection leave it out, so their answers are as before): `true` for
a bot's message, `false` for a person's and for a message without a sender, such as a
channel post. `compact` drops it when `false`.

`reply_count` and `reaction_count` are row keys of the same kind, returned only when
`fields` names them, on every tool that returns message rows; see
[Replies and reactions as statistics](#replies-and-reactions-as-statistics).

## Tools

| Tool | Notes |
|---|---|
| `telegram_list_groups` | Start here — the others take a `group_id`, and only these are queryable. `include_last_message_date: true` adds each group's `last_message_date`. |
| `telegram_list_recent_messages` | Newest first, optionally one group. |
| `telegram_search_messages` | Full filter tree. `include_total` is off by default. |
| `telegram_get_users` | By `user_id`, `username`, `phone_number` or name. Requires a filter. |
| `telegram_list_group_admins` | A group's admins, owner first, with the privileges each holds. |
| `telegram_list_group_senders` | Message-count leaderboard for a group, busiest first. Optional date range and [filters](#filtering-the-leaderboard). |
| `telegram_count_user_messages` | How many messages one user sent to one group. Optional date range. |
| `telegram_message_activity` | A group's messages per hour, day, week or month, or by hour of the day or weekday. [Below](#telegram_message_activity). |
| `telegram_get_user` | One user's full record by id: names, usernames, bio, phone, birthday, flags. |
| `telegram_get_user_history` | How a profile changed over time: names, usernames, bios, phones, photos. |
| `telegram_get_group` | One group's full record: usernames, photo, counts, participant count, message span. |
| `telegram_get_group_history` | Titles, descriptions, usernames, photos and admin changes over time. |
| `telegram_get_message_history` | ONE message's earlier versions and its deletion record. `format: "diff"` for unified diffs. |
| `telegram_get_messages` | **Batch.** Up to 100 messages of a group by id; `include_history` inlines every revision. |
| `telegram_popular_words` | A group's most-used words, noise filtered. Defaults to the last 30 days. |
| `telegram_top_messages` | A group's most replied-to or most reacted messages. Optional date range. |
| `telegram_reply_pairs` | Who replies to whom in a group, with counts. Optional date range. |

**`group_id`** is a JSON integer on every tool that takes one. Any other value but `null`,
which is no `group_id`, is an `isError` result
([decision](../../docs/design/decisions/2026-12-22-mcp-require-group.md)): `group_id must
be an integer, such as -1009999999999`, or `group_id is required and must be an integer`
from a tool that cannot do without it. So a chat's id passed as a string never searches
or lists every group the token reaches, as a call without one does unless the token's
policy requires a chat.

`last_message_date`, in `telegram_list_groups` when asked and always in
`telegram_get_group`, is the unix `date` of the group's newest stored message (the one
with the highest message id), so it says when the group's archive last grew. It is
absent for a group without messages. Each is one indexed lookup per group, the newest
end of `(chat_id, message_id)`. Under hide deleted it is the newest live message's.

A user's `first_name`, `last_name` and a message's `sender_name` are `''`
where the stored name may be the logging account's address-book label
(a user first seen as a contact, or one not reported since migration
000033), and a name filter matches `''` for such a user; `username` and
the id still identify them ([contact-names.md](contact-names.md)).

Every message result carries **`is_edited` and `is_deleted`**, always present rather than
inferred from a missing field, plus `history_available_via` pointing at the tool that can
say what changed. The text in a listing is only the *latest* version, which matters most
when it is being quoted.

**Edited and recoverable are not the same thing.** Telegram marks a message edited, but an
earlier version exists only if the daemon saw the edit happen — archive-wide there are
8,547 edited messages in one group against 1,378 edit snapshots in total. When a message is
flagged edited with no captured version, `telegram_get_message_history` returns
`previous_version_count: 0` **and a `note` saying why**, because silence there would read
as "nothing changed" — the opposite of the truth.

**An edit the server hides reads as not edited here.** Telegram can hide an edit (its
edit_hide flag); TDLib then reports `edit_date` 0, the logger keeps it at 0 and records
the content the edit replaced as a version stamped `0`. `is_edited`, `last_edit_date`,
the `edited` filter and `order_by: edit_date` all read the message's `edit_date`, so such
a message is `is_edited: false`, while its history lists the earlier versions:
`previous_version_count` above 0 with `is_edited: false` is that case. The web's chat,
message page and message lists count it as edited; the MCP answers keep reading
`edit_date`, as the Drogon server did, so the answers did not change with the port.

**`edit_date` on a version means that version's own start**, not the moment it was
replaced — `0` for the original text of a message that was later edited. It is the
same quantity the live message reports, so a full history reads as the returned
versions followed by the current message, each stamped with when it came into being.
`observed_at` is separate and is when the daemon *recorded* the version, which can lag
the edit itself.

Deletion does not erase content: a deleted message keeps its text, and
`deleted_observed_at` records when the deletion was *noticed*.

`telegram_list_group_admins` reports a **snapshot**: Telegram does not push admin changes to
a regular account, so the list is refreshed by polling and can lag a very recent promotion.
Only privileges actually held are listed — 17 booleans, mostly false, are noise.

`telegram_list_group_senders` measures **participation, not membership**. It can only see
people who have posted, so lurkers never appear; counts include messages later deleted
(unless `include_deleted: false` leaves them out); and channel posts and anonymous-admin
messages are excluded, since those are sent by the chat rather than by a user. The same
three caveats apply to `telegram_count_user_messages`, which is the single-user form of the
same question.

Both take **`start_date` and `end_date`**, inclusive, in any format the filter grammar
accepts (`2026-01-01`, `2026-01-01T10:00:00Z`, or a unix timestamp). A plain-date
`end_date` includes that whole day (UTC), so `start_date` = `end_date` = `2026-01-31` counts
the 31st, and the answer's `end_date` is that day's last second. Omitting them counts
**all time**, and the result says so with `"range": "all time"` rather than leaving the
caller to infer it from two absent fields.

A zero from `telegram_count_user_messages` is ambiguous on its own — unknown user, wrong
group, or a group nobody exposed — so when the group is not on the allowlist it adds a
`note` saying so. That is not a leak: the caller supplied the id, and the answer is about
the allowlist, not about whether the group exists.

### Replies

A reply carries `reply_to_message_id` only when it answers a message of its **own** chat,
so the id can be passed straight back to `telegram_get_messages` with the same `group_id`.
Telegram also lets a message quote one from another chat, and a message id means
something only within its chat: emitted alone, the other chat's id would be read as an
unrelated message of this one. Such a row carries `reply_is_cross_chat: true` instead,
and neither the other chat nor its message id, matching the anonymous web view above,
which shows no preview of a cross-chat reply. Both keys follow `reply_to_message_id` in
`fields`.

### Replies and reactions as statistics

Three views of the replies and reactions the archive stores
([decision](../../docs/design/decisions/2026-12-22-mcp-reply-stats.md)).

**On a message row**, when `fields` names them:

- `reply_count`: how many archived messages of the **same chat** reply to it, `0`
  included. It is counted from the replies themselves, not Telegram's own number, which
  is missing on most messages.
- `reaction_count`: the sum of its stored reactions' counts. The key is **absent** when
  the archive never received reactions for the message, and `0` when it did and all were
  withdrawn.

Asking for either costs one more statement per page, over the page's rows alone.

**`telegram_top_messages`** ranks a group's messages by one of them:

```json
{"group_id": -1009999999999, "by": "reactions", "start_date": "2026-01-01",
 "end_date": "2026-01-31", "limit": 3, "fields": ["date", "sender_username", "text"]}
```
```json
{"group_id": -1009999999999, "by": "reactions", "count": 1, "limit": 3,
 "start_date": 1767225600, "end_date": 1769903999,
 "messages": [{"message_id": 123456700000, "date": 1767225900, "text": "Release day",
               "sender_username": "someone", "reaction_count": 12}]}
```

| Argument | |
|---|---|
| `group_id` | Required. |
| `by` | Required: `replies` or `reactions`. |
| `start_date`, `end_date` | When the ranked message was **sent**, not when it was answered; as for the leaderboard. |
| `limit` | 1-50, default 10. |
| `fields`, `truncate_text`, `include_media`, `compact` | The row's shape, as below. |

The rows are ordinary message rows, highest first, newer first among equals. Each carries
the count it is ranked by, whatever `fields` says; a message without any is not listed.

**`telegram_reply_pairs`** counts who replies to whom:

```json
{"group_id": -1009999999999, "user_id": 1000000001, "limit": 1}
```
```json
{"group_id": -1009999999999, "count": 1, "limit": 1, "range": "all time",
 "pairs": [{"from": {"user_id": 1000000001, "first_name": "Some", "last_name": "One",
                     "username": "someone", "is_bot": false},
            "to": {"user_id": 1000000002, "first_name": "Some Bot", "last_name": "",
                   "username": "some_bot", "is_bot": true},
            "replies": 42}]}
```

| Argument | |
|---|---|
| `group_id` | Required. |
| `start_date`, `end_date` | When the **reply** was sent; as for the leaderboard. |
| `user_id` | Only pairs this user is in, on either side. |
| `include_self` | Default `false`: replies to one's own messages are left out. |
| `limit` | 1-200, default 50. |

A pair has a direction: `from` sent the replies, `to` the messages they answer, so two
people answering each other are two pairs. Most replies first; equal pairs in the order of
their ids. A reply by or to a message without a user sender (a channel post, an anonymous
admin) is in no pair, though it is in `reply_count`.

What the numbers mean:

- **Reactions understate.** They are the totals as last delivered to the logging account,
  which is not told of most later changes, so say that they may be low when quoting one.
- A reply counts when both messages are archived. One in another chat never does.
- In a forum group a message that only belongs to a topic is no reply to the topic's first
  message. A comment on a channel post is a reply to the post's copy in the discussion
  group, and counts.
- Deleted messages and replies count, as in the other counts, unless the token hides
  them (`hide_deleted`): then neither shows or counts.
- A group the token does not read answers as one without messages: an empty list.

### Link previews

A message whose text contains a URL usually carries the preview card Telegram's
servers resolved for it, and message rows return it as `link_preview`:

```json
"link_preview": {
  "url": "https://x.com/inaho_vt/status/…", "display_url": "x.com/inaho_vt/…",
  "site_name": "X (formerly Twitter)", "title": "…", "description": "…",
  "type": "photo",
  "image": {"file_id": 1174645, "size": 601199, "stored": true, "url": "…"}
}
```

It is worth asking for because it is frequently the only surviving record of
what a link pointed at — the page can change or disappear, the card cannot.
`type` is the `LinkPreviewType` Telegram assigned (`photo`, `article`, `chat`,
`embedded_video_player`, …); Telegram tends to use `photo` when the page has a
dominant image and `article` when it does not, so an `article` with no `image`
is normal rather than a gap.

`image` follows the same rules as message media: it is omitted entirely by
`include_media: false`, and its `url` appears only when the bytes are actually
stored. `link_preview` is a valid name for the `fields` projection, so a scan
can ask for previews and nothing else.

### Scanning cheaply

A wide scan usually wants to know **which** messages match, not what they say — and the
text is nearly all of the bytes. Four controls, on every tool that returns message rows.
Each defaults to the old full row, so an existing client sees no change.

| Parameter | Effect |
|---|---|
| `fields: [...]` | Return only these keys. `message_id` is always included — it is the handle every follow-up needs, and a row without one is not a smaller answer but an unusable one. |
| `truncate_text: N` | Cut each text to N bytes (UTF-8 safe). Rows that were cut carry `text_truncated: true`. |
| `include_media: false` | Drop the media object — the largest per-row cost, rarely wanted while scanning. |
| `compact: true` | Omit `false`/empty fields, and hoist `group_id`/`group_title` to the envelope when `group_id` was a call parameter. |

Measured on 200 real rows, comparing the default response with
`fields:["message_id","sender_username","date","edit_date","text"]`, `truncate_text:80`,
`include_media:false`, `compact:true`:

| Scan | Default | Shaped | |
|---|---|---|---|
| long posts (`text_length > 500`) | 507,370 B | 37,860 B | **13.4×** |
| identity only (no `text` field) | 94,813 B | 14,560 B | **6.5×** |
| recent 200 (average text 89 chars) | 94,813 B | 24,266 B | 3.9× |

The last row is the honest floor: with an average text of 89 characters, an 80-byte
truncation has almost nothing to remove. The win scales with how much text you are not
asking for.

### Paging a live archive

`offset` is wrong for an archive that is still being written: new messages arrive between
pages, every later offset shifts by however many landed, and rows get silently duplicated
or skipped. Pass back the `next_cursor` from the previous response instead — it names the
last row (its sort value and row id), so the next page resumes exactly where the last one
stopped regardless of what was inserted meanwhile.

- The cursor is **opaque**; pass it back verbatim, never construct one.
- It is only valid for the ordering that produced it. A cursor minted under
  `order_by: date` used on an `edit_date` scan is refused with a message saying so, rather
  than silently returning plausible nonsense.
- Relevance ordering (the default when a `match` is present) has **no** cursor — a score is
  not a position. Add an explicit `order_by` to page a text search.
- A short page is the end, and carries no cursor.

`order: "asc" | "desc"` (default `desc`) and
`order_by: date | edit_date | deleted_at | message_id` control the sort. `limit: 0` with
`include_total: true` returns just the count, so a job can be sized before it is paged.

**`order_by: "message_id"`** is for paging through one chat, either way
([decision](../../docs/design/decisions/2026-12-22-mcp-page-by-id.md)). Ids grow as
messages arrive, so it is the order they came in, and it needs the call's `group_id` (a
private chat of the token's scope works too): without one the call is refused with the
words of a `message_id` condition without one. A page is read from its cursor, or from the
`message_id <` (or `>`) condition, on, and reading stops when it is full, so it costs the
same at any age. Under `order_by: "date"` a `message_id <` condition does not say where to
start: every newer message is read and dropped first, and a page far back runs into the
time limit.

The other way round, a `date` condition does not bound what `order_by: "message_id"` reads:
messages outside the dates are read and dropped until the page is full or the chat ends.
For a window of dates use `order_by: "date"`; to page back to some date by `message_id`,
leave the date out of the filter and stop at the first message older than it.

### Edits and deletions: the two-call pattern

"List everything edited in the last week, with what changed" used to mean paging the whole
week by send time, filtering client-side, then one `telegram_get_message_history` call per
edited message. On this archive that is roughly sixty calls. It is now two:

```json
// 1. what changed, and which of those actually have a recoverable revision
{"filter": {"field": "edit_date", "op": "between",
            "value": ["2026-08-17", "2026-08-25"]},
 "group_id": -1009999999999, "order_by": "edit_date", "limit": 200,
 "fields": ["message_id", "sender_username", "edit_date", "previous_version_count"],
 "include_media": false, "compact": true}

// 2. the revisions themselves, for as many as 100 messages at once
{"group_id": -1009999999999, "message_ids": [123456700000, 123455600000, ...],
 "include_history": true}
```

`previous_version_count` on the search row is what makes the first call sufficient:
**edited and recoverable are not the same thing.** Telegram marks a message edited, but an
earlier version exists only if the daemon was running and saw the edit happen. Without the
count on the row, discovering which edits have anything to show meant one call each — and
on the December 2024 window above, *all 75* have `previous_version_count: 0`.

`telegram_get_messages` never fails a batch because one id is unknown: those come back in
`missing_ids` while everything found comes back in `found`. An id in an unreadable group is
reported missing, for the same reason the other tools return nothing for one — saying
otherwise would confirm it exists.

`telegram_get_message_history` also takes `format: "diff"`, which returns a unified diff
between consecutive versions instead of the full text of each. A one-word correction to a
long message costs the whole message twice in `full` mode; in `diff` mode it costs the
message once plus the changed line. Measured on a 600-byte message: 1,869 B → 1,125 B.
Diffs are line-based and bounded — past 400 changed lines the entry degrades to a summary
rather than burning CPU on a large LCS.

### `telegram_get_users` in bulk

`user_id` is the primary key, so the `in` operator resolves up to 100 users in one indexed
call. Use it instead of looping:

```json
{"filter": {"field": "user_id", "op": "in", "value": [123, 456, 789]}}
```

`telegram_get_group` takes `group_ids: [...]` for the same reason, returning
`{groups, missing_ids}` instead of a single object. A repeated id is looked up once, in
the order first given. Only a group that is not readable is in `missing_ids`; a statement
that fails for a readable one (a timeout) fails the whole call with its error.

### Freshness in an answer

`telegram_search_messages`, `telegram_list_group_senders`, `telegram_count_user_messages`,
`telegram_message_activity`, `telegram_top_messages` and `telegram_reply_pairs` take
`include_freshness: true` ([decision](../../docs/design/decisions/2026-12-22-mcp-answer-freshness.md))
and then say as well whether the token reads the group (`group_readable`) and when its
newest stored message was sent (`last_message_date`), as
[the reading contract](#freshness) describes. `telegram_count_user_messages` already has a
`last_message_date`, the user's own, so there the group's is `group_last_message_date`.
It is about one chat: a search without `group_id` is refused with it.

### Filtering the leaderboard

`telegram_list_group_senders` counts only some of a group's messages when it is given any
of these ([decision](../../docs/design/decisions/2026-12-22-mcp-sender-filters.md)):

| Argument | Counts only |
|---|---|
| `after_message_id`, `before_message_id` | messages with a greater, or a smaller, `message_id`; the message named is not counted. |
| `content_type` | one kind of message: `photo`, `sticker`, `poll`, … (`tools/list` has every kind). |
| `match` | messages whose text matches one full-text value, with the syntax and limits of [`match`](#filter-grammar). |
| `exclude_bots: true` | messages of senders that are not bots. |
| `include_deleted: false` | messages that were not deleted later. A token with hide deleted never counts those, whatever this says. |

They apply together, along with `start_date` and `end_date`, to the board, to its pages
(`limit`, `offset`) and to `total_senders` alike. "Who talked the most about the kernel
since that message, bots aside":

```json
{"group_id": -1009999999999, "after_message_id": 123456700000,
 "match": "kernel", "exclude_bots": true, "include_total": true}
```

The answer repeats each filter that is set under its own name (`"match": "kernel"`,
`"exclude_bots": true`), and one bounded by message ids does not say `"range": "all time"`.
A filter of the wrong type, an unknown `content_type`, a `match` over its limits and ids
with none between them are `isError` results. `null` is an argument left out, and a call
without filters answers as it always did.

### `telegram_message_activity`

A group's messages counted over time, in one call, with the number of different people who
sent them ([decision](../../docs/design/decisions/2026-12-22-mcp-activity.md)).

| Argument | Meaning |
|---|---|
| `group_id` | Required. A private chat in the token's scope works too. |
| `bucket` | Required. `hour`, `day`, `week` or `month` for a time line; `hour_of_day` or `weekday` to add up the whole range. |
| `start_date`, `end_date` | The range, inclusive. Default: from the group's first message, until now. |
| `utc_offset` | Where days and hours begin: `+07:00`, `-03:30`, `Z`; `-12:00` to `+14:00`, default `+00:00`. A fixed offset: it does not follow summer time. |
| `sender_user_id` | Only this user's messages. |

```json
{"group_id": -1009999999999, "bucket": "day", "utc_offset": "+07:00",
 "start_date": "2026-01-01", "end_date": "2026-01-03"}
```

```json
{"group_id": -1009999999999, "bucket": "day", "utc_offset": "+07:00",
 "start_date": 1767200400, "end_date": 1767459599, "messages": 215, "count": 3,
 "buckets": [
  {"start": 1767200400, "start_local": "2026-01-01T00:00:00+07:00", "messages": 143, "senders": 21},
  {"start": 1767286800, "start_local": "2026-01-02T00:00:00+07:00", "messages": 0, "senders": 0},
  {"start": 1767373200, "start_local": "2026-01-03T00:00:00+07:00", "messages": 72, "senders": 15}
 ]}
```

- **A plain date is a day at `utc_offset`** here, not a UTC day as in the other tools
  (with the default offset it is the same). A time with an offset or a unix timestamp is
  the instant it names, and a time without an offset is UTC.
- The answer always states the range it counted, in unix seconds. `messages` is the total
  and `count` the number of buckets. Empty buckets are listed, so the time line has no gaps.
- `start` is the bucket's first second and `start_local` the same at `utc_offset`. The first
  and the last bucket may be cut by the range: they count only what lies inside it, and the
  first one's `start` may be before `start_date`. Weeks begin on Monday.
- An `hour_of_day` bucket is `{"hour": 0-23, "messages", "senders"}` and a `weekday` one
  `{"weekday": 1-7, "name": "Monday", "messages", "senders"}`, 1 being Monday.
- `senders` are the distinct users of that bucket, so they do not add up across buckets.
  A channel post or an anonymous admin's message has no user: it counts in `messages` only.
  (The leaderboard leaves those messages out, so its counts may add up to less.)
- Counts include messages later deleted, except for a token with hide deleted.
- At most **1000 buckets** of time: a range of more is an `isError` result that says how many
  it holds; use a larger bucket or a shorter range.
- A chat the token does not reach answers with no buckets (`count: 0`) and no error,
  whether it exists or not. So does a group that has no message up to `end_date` when no
  `start_date` is given; the answer's `start_date` is then the same as its `end_date`.

### `telegram_popular_words`

The one tool with a **default window rather than all time**: with no dates it covers the
last 30 days. Word frequency is a snapshot of what is being discussed, and "ever" over a
decade-old group is both far more expensive and much less useful than "lately".
`start_date` and `end_date` read as for the counting tools: a plain-date `end_date`
includes that whole day (UTC).

Counting reads message text, so it scans at most `max_messages` (newest first, default
50,000) and reports `messages_scanned` and `truncated`. When `truncated` is true the counts
describe that newest slice, not the whole window — stated in the result rather than left
for the caller to notice.

**Noise filtering is the whole difficulty.** Raw frequency over chat produces a ranking of
grammar, and the two vendored stopword lists are built from formal prose, which chat is
not. Four layers, each earning its place against this archive:

1. **Vendored stopwords** — `src/mcp/Stopwords.hpp` (and, generated from it,
   `webapi/internal/mcp/stopwords.go`), 885 merged entries from the
   [stopwords-iso Indonesian list][sw-id] and the [NLTK English list][sw-en]. Generated,
   and vendored rather than fetched at runtime: a tool must not depend on a third-party URL
   being reachable, and a word list that changes under you silently changes your results.
2. **Corpus noise** — `src/mcp/NoiseWords.hpp` (and its copy
   `webapi/internal/mcp/noisewords.go`; a Go test keeps the two equal), 384
   hand-maintained entries the formal
   lists have no reason to contain: chat spellings (`gak`, `yg`, `kalo`), particles
   (`aja`, `sih`, `dong`), internet shorthand (`lol`, `btw`, `imo`), interjections,
   quoted-mail scaffolding (`subject`, `wrote`) and calendar vocabulary (`jul`, `senin`).
   A hash set, not a sorted array, precisely because it is hand-maintained — an
   out-of-order insertion in a binary-searched array fails silently.
3. **Shape rules** — laughter and filler are an unbounded family (`wkwk`, `wkwkwkwk`,
   `hahahaha`), so a token built by repeating a one- or two-character unit is dropped, and
   a run of three or more identical characters collapses to one, merging `yesss` into
   `yes`. Three and not two so `coffee` survives.
4. **Structure** — URLs and e-mail addresses are dropped *whole* rather than split, and
   pure numbers are dropped. `@mentions` are kept: who gets talked about is a real answer.

The measured effect, one group, January 2026. Before: `aja`, `trump`, `gak`, `nya`, `udah`,
`update`, `sih`, `wkwk`, `pake`, `kalo`. After: `trump`, `update`, `gold`, `price`, `uring`,
`beli`, `pas`, `time`, `see`, `server`. Dropping addresses alone moved `com`, `org`, `vger`
and `gmail` out of a top six they had held purely on the strength of pasted `From:` lines.

The line held throughout is **topical vs not**. Words that could name a subject stay out of
the noise list even when frequent — `net`, `io`, `id` and `co` read as noise in a chat
corpus and as kernel subsystems in this one. Where that judgement is wrong for a particular
question, `exclude: [...]` drops further words and `include_stopwords: true` turns every
layer off and returns raw frequencies.

Only ASCII case is folded. Keeping every byte ≥ 0x80 as a word character holds a UTF-8 word
together instead of shredding it, but case-folding it would need a Unicode table that does
not belong here — so non-Latin words are counted, just not case-merged, and CJK comes out
as whole runs rather than words.

[sw-id]: https://github.com/stopwords-iso/stopwords-id
[sw-en]: https://gist.github.com/sebleier/554280

`telegram_get_user` **omits fields the archive never saw** rather than returning them empty.
`telegram_user_extra_info` is sparse — 56k rows for 298k users — so "this user has no bio"
and "we never learned one" are different answers, and blank strings would conflate them.

Fetchable URLs appear wherever the archive holds a file: profile photos
(`profile_photo_url`), group photos (`photo_url`), message attachments
(`media.url`), and every photo entry in both history tools.

A URL is emitted **only when the bytes are actually stored**, unless the token's policy
[links unstored files](#token-policy-go-service). A file can be recorded
without its bytes: at or above `TG_MAX_STORE_FILE_SIZE`, from a chat the logging account is
not a member of, or evicted from the store since. `/files/<token>` then has to fetch it from
Telegram ([media.md](media.md)), which a request without a session (an MCP client's) may do
for small files only, and which fails once Telegram no longer has the file, so a link would
promise something the archive may not deliver. Message media carries `stored: false` in that
case, with the metadata (type, size, filename) still present, because "this attachment
existed and was a 2 GB video" is worth knowing even when the bytes are not there.

Both user tools attach a URL alongside a profile photo's `file_id`:
`profile_photo_url` on the current photo, `url` on each history entry. These are the same
`/files/<token>` links the web UI uses — no session needed, so an MCP client can retrieve
the image directly.

Be aware what that means: **a file URL is a bearer credential for that one file**, minted
under `WEB_APP_KEY` and independent of the MCP token that produced it. Revoking an MCP
token does not invalidate links already handed out; only rotating `WEB_APP_KEY` does, and
that signs every web session out too. The links are unguessable and scoped to a single
file, but they are shareable once emitted.

The base URL comes from `WEB_PUBLIC_URL`, falling back to `TG_DISCORD_PUBLIC_URL` since the
daemon already uses that to build these very links. With neither set the URL field is
omitted rather than emitted relative, because a relative path is useless to a client that
is not a browser on this site.

`telegram_get_user_history` timestamps are **when a change was observed**, not when it was
made: the daemon polls, so a value changed and reverted between observations leaves no
trace, and the oldest entry of each kind is usually the value at first sight rather than a
change. `kinds` narrows which categories are fetched.

The two group tools return an empty list for a group that is not exposed, rather than an error — refusing
explicitly would confirm the group exists, which is itself something the allowlist withholds.

All are annotated `readOnlyHint: true` and none can write.

Output is **not HTML-escaped**, unlike `dao::search`. That layer escapes because its rows
land in a browser; these land in a model, where `it&#39;s &lt;b&gt;` is wrong and
unescaping later would be lossy.

Errors use MCP's two channels correctly: an unknown tool or malformed params is a JSON-RPC
error, while a filter the caller can fix is a result with `isError: true` and a message
written to be self-correcting (`unknown field "nope"`, `"banana" is not valid for field
"content_type"; expected one of: …`).

## Reading a chat's history (stable use)

A program that answers in a chat (a bot) may read that chat's earlier messages from
here instead of keeping a log of its own: the archive sees every message and every
deletion it observed. This section is the **contract** such a reader relies on; what
it names is kept working, and a change to it is a breaking change
([decision](../../docs/design/decisions/2026-12-22-mcp-reader-fields.md); the counting
tools and freshness [joined it later](../../docs/design/decisions/2026-12-22-mcp-answer-freshness.md)).
The program, never a model, builds the calls; the model never holds the token or writes a
filter. Every id below is a placeholder.

### The token

Bound in tgloggerd, not by the program's good behaviour, since a program exposed to
hostile text may be compromised:

- owned by a **member** account holding only `mcp_tokens`, granted the groups it reads;
- **scoped** to one federation holding those groups (Token scopes);
- with the **policy** (Token policy) `{"tools": ["telegram_search_messages",
  "telegram_list_groups", "telegram_list_group_senders", "telegram_message_activity"],
  "no_file_urls": true, "hide_deleted": true, "require_group_id": true}`; leave out the
  tools the program does not use, and for one that reads the files itself set
  `no_file_urls` to false and `link_unstored_files` to true; for one that looks up
  members with `telegram_get_user` set `hide_phone_numbers` to true;
- the groups exposed **`mcp_readable`** only, not `web_public`, unless their chat is
  meant to be public on the web too (Exposure).

With it the user tools (phone numbers), edit history, deleted messages and file URLs
are out of reach, a search that names no chat is refused, and the groups stay closed to
signed-out visitors.

### The request

One HTTP request per page of history, a single JSON-RPC `tools/call`. The transport is
stateless: **no `initialize`** before it, no session, nothing kept between requests.

```
POST /mcp
Authorization: Bearer tgmcp_<64 hex>
Content-Type: application/json
```

Over HTTP to the service, or over its [Unix socket](#over-a-unix-socket) when the program
runs on the same host under another Docker daemon; the request and the answer are the
same on both.

```json
{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
  "name": "telegram_search_messages",
  "arguments": {
    "group_id": -1009999999999,
    "filter": {"and": [
      {"field": "deleted", "op": "=", "value": false},
      {"field": "message_id", "op": "<", "value": 123456789012},
      {"field": "sender_user_id", "op": "=", "value": 1000000001},
      {"field": "text", "op": "match", "value": "\"exact phrase\""}
    ]},
    "order_by": "message_id", "order": "desc", "limit": 50, "truncate_text": 2000,
    "fields": ["message_id", "date", "sender_user_id", "sender_name", "sender_username",
               "sender_is_bot", "text", "reply_to_message_id", "media"]
  }}}
```

- `group_id`: the one supergroup's chat id, as a JSON **integer**. Always pass it: it is
  what bounds the call to the chat, and `message_id` conditions need it. One that is not
  an integer (a string such as `"-100..."`) is an `isError` result for every token, and
  so, under `require_group_id`, is a call without one, which otherwise searches every
  group the token reaches. Neither check knows which chat is being answered: passing
  that chat's id, and not another's, is the program's job, or give each chat a token of
  its own scoped to that one group.
- `filter`: an `and` of any of these conditions, each optional (with none, leave
  `filter` out or keep only `deleted`):
  - `deleted = false`. Redundant under hide deleted, harmless, and correct for a token
    without it.
  - `date` `>=` and `<`, unix seconds: a window of send time, best read with
    `order_by: "date"` (below). (`YYYY-MM-DD` works too, as a whole UTC day; see Filter
    grammar.)
  - `message_id` `>` and `<`: the ids exactly as answers return them (the archive's
    stored id, not Telegram's short server id); never compute one.
  - `sender_user_id =`: one author's messages.
  - `text match`: full text. The value is MySQL boolean-mode syntax, so a literal phrase
    goes in **double quotes** (`"\"exact phrase\""`), which keeps the `+ - * ( ) < > ~`
    of the phrase from acting as operators; strip `"` from the phrase itself. Words
    shorter than 3 characters are ignored, so a phrase made only of such words matches
    nothing. At most 10 terms (a quoted phrase counts once) and 2 wildcards (`word*`,
    3 or more characters before the `*`), and at most 4 `match` conditions per filter;
    more is an `isError` result (see `match` under Filter grammar).
  - `text contains`: a literal piece of the text, as it is, with no quoting: for words
    under 3 characters, parts of words, and Japanese or Chinese. It needs `date`
    conditions beside it in the same `and` that span at most 92 days (`>=` alone runs to
    now), else it is an `isError` result saying what to add; at most 4 per filter. Use
    `order_by: "date"` and page by `next_cursor`: each call reads what is left of the
    range (see `contains` under Filter grammar).
- `order_by: "message_id"`, `order: "desc"`: newest first, and the way to page a chat: a
  page starts at its `message_id` condition or cursor and stops when it is full, so one
  from years back is as fast as the newest. Give `order_by` explicitly: a `match` without
  it orders by relevance, which has no cursor.
- `order_by: "date"` is newest first too, and the one for a **window of dates**: with
  `date` conditions it reads that window and no more. Page it by `next_cursor`.
- `limit`: up to 50 is what a reader asks for (the server takes 1-200, default 50).
- `truncate_text`: bytes of text per message, cut on a UTF-8 boundary.
- `include_media`: left out (on), so `media` is there.
- `fields`: exactly these. `message_id` is always returned.

To page back, ask again with `message_id <` the oldest id of the last page, or pass its
`next_cursor` back as `cursor` (same `order_by`). To go back only to some date, leave
`date` out and stop at the first message older than it. To read what arrived since, use
`message_id >` the newest id seen, with `order: "asc"` to take it oldest first.

`message_id` conditions with `order_by: "date"`, the earlier form of this contract, keep
working, but such a call reads every message newer than the bound first: the further back,
the slower, until it fails at the time limit. Combining the two the other way, `date`
conditions with `order_by: "message_id"`, is right as well but reads on through the
messages outside the dates, to the end of the chat when the window has too few left to
fill the page.

### The answer

`result.structuredContent` (and the same JSON as text in `result.content[0].text`),
with `result.isError: false`:

```json
{"count": 2, "limit": 50, "offset": 0, "order": "desc", "order_by": "message_id",
 "messages": [
  {"message_id": 123456700000, "date": 1767225900, "sender_user_id": 1000000002,
   "sender_name": "Some Bot", "sender_username": "some_bot", "sender_is_bot": true,
   "text": "Build passed", "reply_to_message_id": 123455600000},
  {"message_id": 123455600000, "date": 1767225700, "sender_user_id": 1000000001,
   "sender_name": "Some One", "sender_username": "someone", "sender_is_bot": false,
   "text": "patch attached",
   "media": {"file_id": 7001, "type": "document", "size": 204800,
             "filename": "patch.pdf", "extension": "pdf", "stored": true}}
 ]}
```

- `messages` newest first; `count` is how many. `next_cursor` only after a full page.
- `sender_user_id` is `0` and the names `""` for a message without a sender (a channel
  post, an anonymous admin); `sender_is_bot` is then `false`. `sender_name` is `""`
  where the stored name may be an address-book label (see Tools).
- `text_truncated: true` on a row whose text was cut.
- `reply_to_message_id` only for a reply within the chat; a reply to another chat has
  `reply_is_cross_chat: true` instead (Replies).
- `media` only on a message with a file: `file_id`, `type`, `size`, `stored`, and
  `filename` and `extension` when known (a photo usually has no file name). It has a
  `url` when the file is stored or, with `link_unstored_files`, when opening the link can
  fetch it; with no file URLs, never.

### Opening a file link

A `url` is `https://<site>/files/<token>`, the token made of letters, digits, `-` and `_`
only. `GET` it, with no header and no session:

- **200** with the file itself, from the start, never a redirect. A `Range` header is
  answered with 206; send none to get the whole file.
- A file that cannot be had is an **error status**, never a 200 with an error page: 404
  (unknown, or not stored and not fetchable), 403 (too big to fetch without a session),
  410 (no longer on Telegram), 503 (busy or restarting, with `Retry-After`), 502, or 504
  (Telegram took longer than `TG_FETCH_TIMEOUT_SECS`, 30 by default; the fetch goes on,
  so a later try may find it stored).

A stored file starts at once. One with `stored: false` is fetched from Telegram **whole
before the first byte is sent**, so the wait grows with its size; allow for the 504's
time before giving up. Once fetched it is stored, and opens at once until evicted.

### Counting

Two tools count in the database, so a program need not page through messages to do it.
Both take `group_id` and a range, `start_date` and `end_date`, in unix seconds or as
`YYYY-MM-DD`, both inclusive.

**Who posts most**, `telegram_list_group_senders`:

```json
{"group_id": -1009999999999, "start_date": 1767225600, "end_date": 1767311999,
 "after_message_id": 123455600000, "limit": 10, "include_total": true}
```

```json
{"group_id": -1009999999999, "start_date": 1767225600, "end_date": 1767311999,
 "after_message_id": 123455600000, "total_senders": 21, "count": 1, "limit": 10, "offset": 0,
 "senders": [{"user_id": 1000000001, "first_name": "Some", "last_name": "One",
   "username": "someone", "is_bot": false, "messages_in_group": 42}]}
```

- Arguments: `group_id`, `start_date`, `end_date`, `limit` (1-200, default 50) and
  `include_total`, and the bounds `after_message_id` and `before_message_id`, neither
  counting the message it names: a program told to forget everything before a message
  needs only its id. The other [filters](#filtering-the-leaderboard) work here too.
- Keys: `group_id`, `start_date` and `end_date` when given, `total_senders` with
  `include_total`, and `senders`, busiest first, each with the keys above. Other keys may
  be there (`is_verified`, `messages_total`); ignore them.

**Messages over time**, [`telegram_message_activity`](#telegram_message_activity): the
arguments, the answer and the limit of 1000 buckets as that section describes them.

### Freshness

`include_freshness: true` on the search and on the counting tools adds two keys to the
answer, so that one call tells what it found and whether to trust it:

```json
{"group_readable": true, "last_message_date": 1767225900}
```

- `group_readable`: whether the token reads the group. `false` means "not readable with
  this token" and no more: a group that is not exposed, one outside the scope and one that
  does not exist answer alike.
- `last_message_date`: the unix date of the group's newest stored message (live messages
  only, under hide deleted), absent for a group with none or one not readable. It is read
  before the messages are, so the answer is never older than it says. Compare it with the
  time of the message being answered to tell whether the archive has caught up.

It needs `group_id`. For the groups a token reads, all at once:

```json
{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {
  "name": "telegram_list_groups", "arguments": {"include_last_message_date": true}}}
```

lists the groups the token reads, each with the same `last_message_date`. Without either
parameter an answer has none of these keys.

### Errors and the unreachable

- A group the token does not reach (not exposed, not readable over MCP, outside the
  scope or the owner's grants) answers **as an empty group**: `count: 0`, never an
  error that would confirm the group exists.
- A filter to fix (a wrong operator, a `match` or `contains` over its limits, a
  `contains` without dates, a bad date), or a `group_id` that is missing (under
  `require_group_id`) or not an integer: a result with `isError: true` and a message
  saying what to change.
- An unknown tool, a tool outside the policy, a missing `name` or `arguments` that are
  not an object: a JSON-RPC error, `-32602`.
- A bad, revoked or refused token (its owner deactivated or no longer holding
  `mcp_tokens`): HTTP **401**.

### What does not change under it

- A token with no scope entries reads every MCP-readable group its owner may see; an
  entry that reaches nothing never widens to everything.
- Scope, grants, exposure and policy are read on every request.
- The token goes in the header. `?key=` still works but is weaker (see the caveat
  under Authentication); a reader never needs it.

## Performance notes

Both of these were plan problems, found only against the real 4.6M-row table.

**Full-text search is split in two.** With the display joins present, MySQL cannot use the
fulltext index order for `ORDER BY`, so it materialises every hit and sorts — 65,558 rows
and 11.5s to return three. Selecting ids from the message table *alone* lets the index
supply rows in relevance order so `LIMIT` stops early; the joins then decorate at most
`limit` rows. 18 rows examined, 0.10s end to end.

**Recent messages fan out per group.** Ordering by date across the gated set materialises
every message in every exposed group, and there is no `(chat_id, date)` index to avoid it:
2.6s. Within one group `message_id` is monotonic and covered by
`uq_group_messages_chat_msg`, so a reverse index walk stops at `limit` — 2.6ms. No single
query does that across groups, so one indexed walk per exposed group is the plan, merged
in C++. Affordable precisely because the allowlist is curated. 2.6s → 0.01s.

**Anything date-bounded needs `(chat_id, date, sender_user_id)`.** The existing indexes
each answer half of "one group, one time window", so a date bound turned a covering scan
into a row fetch per message and cost grew with the group's whole history however narrow
the window. A leaderboard whose `start_date` merely predates the group took **9.03s** —
past the 5-second statement timeout. Migration `000024` adds the index; the same query is
**0.22s**, a 30-day leaderboard **8ms**, and reading a month of message text for word
counting went 2.55s → **0.03s**. Word counting orders by `date`, not `message_id`, so the
same index supplies the ordering instead of a filesort over the window.

**The gate binds a literal id list, not a semi-join — and that is a performance
decision, not a stylistic one.** It used to be
`chat_id IN (SELECT group_id FROM telegram_public_groups)`. With the subquery MySQL drives
the join from the allowlist table and estimates ~90 rows per group against a real 238k, so
it never picks the `(chat_id, <timestamp>)` indexes: ordering by `edit_date` measured
**6.18s** — past the 5-second statement timeout, so the query could not complete at all —
*with the index already present*. Binding the ids as constants turns the same query into a
reverse covering range scan: **0.012s**. Every other shape improved too (date-ordered
0.138s → 0.0024s, full-text 0.136s → 0.048s), so there is no case where the old form was
better. The allowlist is curated and therefore small, which is what makes inlining it
affordable, and it still fails closed: an empty allowlist compiles to `1=0`, which matches
nothing, rather than to an empty `IN ()`, which is not valid SQL. It is produced in exactly
one function (`msgGate`), so "did we remember the gate?" is still a grep.

**Ordering on `edit_date` or `deleted_at` needs `(chat_id, edit_date)` and
`(chat_id, deleted_at)`.** Migration `000025`. Same shape as `000024` did for `date`: the
range becomes one contiguous stretch of index walked in reverse, which supplies the
`ORDER BY` for free. The two changes are a pair — reverting either one alone puts the
query back over the timeout.

**Paging a chat by id walks `uq_group_messages_chat_msg`.** `order_by: "message_id"` is a
range of `(chat_id, message_id)` read from its end and stopped at the limit, with
`message_id` conditions, `date` conditions and hide deleted alike. Measured on a synthetic
table of 480,000 messages in four chats, 240,000 of them in the one read, a page of 50 below
an id from the middle of the chat's history: 50 index entries. The same page ordered by
`date` walked 240,101 entries of the date index first. A `date` range narrow enough that
sorting it costs less than the walk is read from `(chat_id, date)` instead.

**`contains` on `text` is tied to `(chat_id, date)`.** It reads every message of its range,
and MySQL, expecting to fill the page early, prefers an index in the order asked for: with
a rare value that walk reads the other chats' messages of those dates, or the chat's of
every other date. On the same table, a value found once in 90 days of the chat (19,737
messages) read 39,473 messages ordered by `date`, and all 240,000 of the chat ordered by
`message_id`. A hint on the id selection and on the count (`msgSource.rangeHint`) makes it
the 19,737 in either order. It names the full-text index as well, since MySQL refuses a
`MATCH` whose index a hint leaves out; a `match` that must hold is still served from there.

**Listing a group's senders needs `(chat_id, sender_user_id)`.** Without it, "who has ever
posted here?" reads every message in the group and de-duplicates — 2.3s over one group's
236,490 messages to produce 292 names, and proportional to the group's size rather than the
answer's, so it degrades exactly on the busiest groups. Migration `000023` adds the index,
making the scan covering: 143ms, at about 8% growth in index size.

**Counting by bucket names its index.** `telegram_message_activity` groups by arithmetic on
`date`, which no index holds, so MySQL sees no use in one over another and walked the
chat's message ids, reading every row: 1.3s for 500,000 messages of a synthetic group. All
the statement needs is in `(chat_id, date, sender_user_id)`; with a hint for it, 0.45s. The
buckets need no time zone table: hours, days and weeks are divisions of `date` plus the
offset, and months come from the day's number.

**A filtered leaderboard keeps away from `(chat_id, sender_user_id)`.** A filter on more
than the sender and the date reads the messages' rows, and in that index's order, one
sender after another, they lie scattered over the table. Measured on a synthetic group of
500,000 messages, the live ones take 2.6 s that way and 1.0 s through an index that visits
them about as they are stored, so an optimizer hint leaves that index out (`senderFilter`)
and MySQL picks among the rest: the range of the message ids or of the dates, or the kind's
`(content_type, date)`.

At most `MCP_THREADS` tool calls (default 2) run at once and the others wait for a turn,
which bounds the read-only connections MCP holds. (The Drogon web ran the tools on an
event-loop pool of that size, to keep its HTTP threads free.)

## Read record

Every `tools/call` that gets an answer leaves one row in the web's
`web_mcp_reads` (web migration 000021,
[decision](../../docs/design/decisions/2026-12-21-mcp-read-log.md)),
so whoever manages a token can see what the program holding it read:

| Column | What it holds |
|---|---|
| `called_at` | When the call started running (after its wait for a turn). |
| `token_id` | The token. |
| `owner_id` | The token's owner at the call; null without an owner record. |
| `client` | Where the call came from, as the request log names it: an address, or `unix:` and the path for the [Unix socket](#over-a-unix-socket). |
| `tool` | The tool asked for; an unknown tool's name as sent (64 characters at most), empty without one. |
| `chat_ids` | The call's `group_id` and `group_ids`, each once, at most 100. |
| `items` | The answer's `count` when it has one; 1 for a single object; 0 on an error. |
| `outcome` | `ok`, `tool_error` (an `isError` result) or `rpc_error` (a JSON-RPC error). |
| `duration_ms` | How long the call ran. |

- Not recorded: notifications (a `tools/call` without an id is one),
  `initialize`, `ping`, `tools/list`, and requests refused before a
  call (a bad or revoked token, a refused `Origin`).
- Never recorded: message text, filter values, error messages (they
  quote the filter), any other argument, the token or a header. A
  chat named only inside a filter is not in `chat_ids`.
- The record is written in batches, once a second, after the answers
  went out: no call waits for it, and a record that cannot be
  written is lost without changing any answer. A stop by SIGTERM
  writes what is queued once the last call is answered; a crash loses
  about the last second of records, and a full queue (4096 records)
  drops new ones, counted in a warning.
- Records older than `MCP_READ_LOG_DAYS` days (default 90) are deleted
  at start and every hour; 0 keeps them all.

## Administration through the JSON API (Go service)

The Go service serves the administration as JSON operations
(`webapi/openapi.yaml`, tag `mcp`), with the session's CSRF token in
`X-CSRF-Token`, and the pages' data (`/mcp-admin`, `/mcp-admin/groups`,
`/mcp-admin/tokens`):

    POST   /api/mcp/groups               {"group_id": -100..., "note": "...",
                                          "mcp_readable": b, "web_public": b}; 201
    DELETE /api/mcp/groups/{group_id}
    PATCH  /api/mcp/groups/{group_id}    {"note": "...", "mcp_readable": b, "web_public": b},
                                         any of them; 204
    POST   /api/mcp/tokens               {"name": "...", "owner_id": n, "scope": [...],
                                          "policy": {...}}; 201 {id, token}
    PATCH  /api/mcp/tokens/{id}          {"name": "...", "scope": [...], "policy": {...}},
                                         any of them; 204
    POST   /api/mcp/tokens/{id}/revoke
    POST   /api/mcp/tokens/{id}/transfer {"owner_id": n}; 204
    GET    /api/mcp/tokens/{id}/reads    ?before=<record id>&limit=1..200; the read record

- Who, for the groups: viewers with the `mcp` ability (superadmins
  and admins); to anyone else they do not exist (404).
- Who, for the tokens
  ([decision](../../docs/design/decisions/2026-11-20-mcp-tokens-to-superadmin.md)):
  viewers with `mcp_tokens`, which superadmins and admins hold by role
  and a member when an admin managing it or a superadmin gives it
  ([accounts.md](accounts.md)). A token is listed, renamed and revoked
  by its owner, by an admin when the owner is a member it manages
  (filed in a federation it administers), and by every superadmin; a
  token without an owner record counts as the superadmins'. Any other
  token is 404 like an unknown one, and the list, the index's count
  and its last use cover only the viewer's tokens. A member given
  `mcp_tokens` has the MCP menu entry with the index and the tokens,
  not the groups. Members do not get tokens without the ability; a
  member's token describes only the users of the member's granted
  groups (see the user tools above).
- Minting: `owner_id` (the viewer when left out) must be an active
  account that may hold tokens (a superadmin, an admin, or a member
  with `mcp_tokens`) whose tokens the viewer manages, so an admin mints
  for itself or its members and a member for itself only; any other is
  400. The viewer is always the minter (`web_user_id`), the account
  the token's requests are attributed to. `/mcp` authorises the token
  by its owner, by the same rule: an active account that may hold
  tokens, or for no owner record an active superadmin existing
  (see [Authentication](#authentication)); the minter's state does not
  count. The token, its owner record and
  the `owner_set` audit row are written in one transaction.
- Transfer: superadmins only, to such an account (400 otherwise; 404
  for everyone else). The token keeps its minter and works for its
  new owner. Taking `mcp_tokens` away from a member does not revoke
  its tokens: `/mcp` refuses them until the ability is given back or
  they are transferred.
- Scope ([Token scopes](#token-scopes-go-service)): `scope` is a list
  of `{"kind": "federation" | "group" | "private", "id": n}`, written
  when minting or by PATCH, which replaces it as a whole (`[]` is every
  exposed group again). Each entry once, at most 200. A federation
  must exist and be one the viewer may be told about (as in
  `scope_options` below), a group must be one the viewer can see (it
  need not be exposed: the entry is inactive until it is), unless the
  token already holds that entry, which PATCH keeps as it is even when
  the group or federation is hidden from the viewer, so a form sending
  the whole scope back saves (a new entry for such a group or
  federation is 400), a private chat must be
  a user the archive knows, by its positive id; anything else is 400
  `bad_request` and nothing is written. A `private` entry is written
  only by a superadmin, on a token a superadmin owns or that has no
  owner record; otherwise 403 `forbidden`, with the reason in
  `message`. So an admin editing a token that still carries an
  inactive private entry from an earlier owner drops it to save. The
  tokens list gives each token's `scope` as `{kind, id, name, active,
  inactive_reason}` (federations, then groups, then private chats).
  `active` is false, and `inactive_reason` says why (null while
  active), the first that applies: `not_exposed` for a group not
  readable over MCP (not exposed, or exposed on the web only),
  `federation_deleted` for a deleted federation,
  `private_not_superadmin` for a private chat on a token whose owner is
  not a superadmin, `user_unknown` for a private chat with a user the
  archive does not know, and `outside_owner_grants` for an entry of a
  member's or an admin's token that reaches no group its owner sees: for
  a member, a group not granted or a federation holding no granted
  group; for an admin, a group hidden from it or a federation whose
  exposed groups are all hidden from it (a federation with no exposed
  group is not out of reach because of the hiding). Before all of
  these, an entry the viewer cannot see tells the viewer nothing
  ([decision](../../docs/design/decisions/2026-11-22-mcp-scope-hidden-entries.md)):
  a group hidden from the viewer, or a federation that has at least one
  group, exposed or not, and none the viewer sees (for Default, the
  groups in no other federation), goes out with an empty `name`,
  `active` null and `inactive_reason` `hidden_from_viewer`, whatever
  the owner sees and whatever the groups' exposure, so exposing or
  withdrawing a hidden group changes nothing the viewer is shown. A
  federation with no group at all, or a deleted one, shows its real
  state. Such
  an entry may still reach something, so a token reads nothing, as far
  as the viewer can tell, only when every entry's `active` is false.
  The reach of `/mcp` does not change with the viewer: it follows the
  owner. Then
  `scope_options`: the
  federations the viewer may be told about, by the same rule as a
  federation entry hidden from it (one that has at least one group,
  exposed or not, and none the viewer sees is left out; for Default,
  the groups in no other federation; one with no group stays offered;
  [decision](../../docs/design/decisions/2026-11-22-mcp-scope-federation-options.md)),
  the groups readable over MCP the viewer sees, and `private`, true
  for a superadmin.
- Policy ([Token policy](#token-policy-go-service)): `policy` is
  `{"tools": [names], "no_file_urls": b, "hide_deleted": b,
  "require_group_id": b, "link_unstored_files": b,
  "hide_phone_numbers": b}`, written when minting or by PATCH, which
  replaces it as a whole; a field left out is its default (no tools for
  every tool, false for each switch), so `{}` is the default policy
  again. A tool `/mcp` does not have is 400
  `bad_request` and nothing is written, the token's name and scope
  given with it included; each tool is kept once, in the order of
  `tools/list`. Whoever manages the token sets its policy; a PATCH with
  only a policy needs no name. The tokens list gives each token's
  `policy` in the same shape (`tools` empty for every tool), and
  `tool_options` is every tool a policy may allow, in the order of
  `tools/list`.
- Read record ([Read record](#read-record)): `GET
  /api/mcp/tokens/{id}/reads` gives a token's records to whoever
  manages the token, by the tokens list's rule (404 to anyone else, as
  for an unknown token), a revoked token's too: `{token_id, reads,
  next_before}`, newest first, `limit` records (default 50, at most
  200), those before the record id `before`; `next_before` is the
  `before` of the next page, null on the last. Each record is `{id,
  called_at, owner_id, client, tool, chat_ids, hidden_chats, items,
  outcome, error, duration_ms}`, the columns above, with `error` true
  unless `outcome` is `ok`. A chat the viewer may not see (a group
  hidden from an admin or not granted to a member, a private chat to
  a viewer who sees none) is left out of `chat_ids` and counted in
  `hidden_chats`, and that record's `items`, `outcome`, `error` and
  `duration_ms` are null: next to the chat they would tell whether it
  is there and how much of it the token reads, which the token list
  keeps from such a viewer too (`hidden_from_viewer`).
- Only groups the viewer may see are exposed, listed, counted or
  withdrawn; a hidden group is 404 like an unknown one
  (web-accounts.md section 4). Exposing a group twice is 409
  `already_exposed`. A note is trimmed and cut to 255 characters;
  PATCH rewords it in place (an empty note clears it) and leaves who
  exposed the group and when as they are. `mcp_readable` and
  `web_public` (see Exposure) are each true when POST leaves them
  out; PATCH turns each on or off, and a field it leaves out keeps
  its value. A body with neither property on, or a PATCH that would
  leave neither, is 400 `no_exposure` and changes nothing: withdraw
  the group instead. A PATCH body with none of the three fields is
  400. The page `/mcp-admin/groups` gives both for each group, and
  `/mcp-admin` counts the groups readable over MCP and their
  messages. Turning `web_public` off ends the group's signed-out live
  streams at once, as withdrawing it does; a signed-out window
  already cached (`WEBAPI_LIVE_PUBLIC_CACHE`) is served until it
  expires, as after a withdrawal. The web's database account may
  update these three columns and no other
  (`docker/mysql/web-grants.sql`).
- A token is minted as here, `tgmcp_` and 32 random bytes in hex,
  answered once and stored as its SHA-256; its name is 1 to 64
  characters (renaming cuts and refuses an empty name alike). Revoking
  stamps `revoked_at`; revoking twice is a no-op.
- Every change writes a `web_audit` row: `mcp_expose` (`group <id>
  <note>`, with `(mcp_readable only) ` or `(web_public only) ` before
  the note when only one property is on), `mcp_unexpose`, `mcp_note`,
  `mcp_exposure` (one row per property that changed: `group <id>
  web_public on -> off`), `mcp_token_create` (with `for <owner
  id>` when minted for another account), `mcp_token_rename`,
  `mcp_token_revoke`, `mcp_token_transfer` (`from <id> to <id>`, 0 for
  no owner record), `mcp_token_scope` (`token <id>: <entries>`, or
  `all exposed groups`), `mcp_token_policy` (`token <id>: `, then `no file URLs; `,
  `hide deleted; `, `require group_id; `, `link unstored files; ` and
  `hide phone numbers; ` when set, then
  `tools <names>` or `every tool`,
  so a row cut to 255 characters loses tool names, never a switch; at
  minting only when it is not the default), beside the ownership rows `owner_set` and
  `owner_transfer` (with the group or the token's id and name, never
  the token; `mcp_note` and `mcp_token_rename` with `old -> new`, each
  cut to its share of the 255 characters when both do not fit). An
  unchanged note, name, scope or policy, and a transfer to the owner a
  token has, write no row.
- An exposed group is owned by the account that exposed it, a token
  by the account it was minted for (`web_resource_relations`, see
  *Ownership* in [accounts.md](accounts.md)); withdrawing a group
  drops its owner, a revoked token keeps its own. Every token that
  existed before per-role management was given to `superadmin` by web
  migration 000015. The tokens list names each token's owner (or
  "Shared", id 0, without an owner record) and minter, with `owners`,
  who the viewer may mint for or transfer to, and `can_transfer`.
  What a token reads is the exposure list narrowed by its scope;
  ownership changes it for private chat entries, which work while a
  superadmin owns the token, and for a member or admin owner, whose web
  view bounds the token.

## Configuration

| Variable | Meaning |
|---|---|
| `MCP_THREADS` | How many tool calls run at once (default 2, max 16). |
| `MCP_ALLOWED_ORIGINS` | Comma-separated browser origins, or `*`. Unset allows any origin (see `Origin` above); non-browser clients are unaffected. |
| `WEB_PUBLIC_URL` | Base of the absolute `/files/<token>` links; falls back to `TG_DISCORD_PUBLIC_URL`. |
| `MCP_LOG_REQUESTS` | `1` logs the shape of each request, never a credential's value. |
| `MCP_READ_LOG_DAYS` | Days the [read record](#read-record) keeps a call (default 90); 0 keeps every call. |
| `WEBAPI_MCP_SOCKET` | An absolute path at which `/mcp`, and nothing else, is also served on a [Unix socket](#over-a-unix-socket); unset serves TCP only. |
| `WEBAPI_MCP_SOCKET_GROUP` | The socket's numeric group id; unset keeps its directory's (the documented set-group-ID directory's group). The service must be in the group. |

No grants beyond those in `migrations/000022` and `web/migrations/000003` are needed.

## Trying it

```bash
curl -s -X POST https://logger.example.org/mcp \
  -H 'Authorization: Bearer tgmcp_…' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize",
       "params":{"protocolVersion":"2025-06-18","capabilities":{},
                 "clientInfo":{"name":"curl","version":"1"}}}'
```

Then `tools/list`, then `tools/call`.
