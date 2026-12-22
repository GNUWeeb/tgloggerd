<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-21, a policy for each MCP token

Amended on 2026-12-22 by
[2026-12-22-mcp-preview-address.md](2026-12-22-mcp-preview-address.md):
a link preview keeps its page's address under `no_file_urls`, and a
member may change a policy an administrator set on its token.

For the mcp-token-policy item. A token's scope says which chats it
reads; its policy says what it may do with them, so that a token given
to a program exposed to hostile text (a bot answering in a chat) is
bounded by tgloggerd and not only by the program's good behaviour.

## What a policy is

Three settings, stored with the token in `web_mcp_tokens` (web
migration 000022, additive columns):

- `allowed_tools`: the tools the token may call, a JSON array; NULL for
  every tool. Any other tool does not exist for the token: `tools/list`
  leaves it out, and a call answers exactly as a tool that does not
  exist (`-32602`, `Unknown tool: <name>`), before its arguments are
  looked at, so a refusal does not even tell the tool is there. The read
  record (2026-12-21-mcp-read-log.md) keeps such a call as it keeps an
  unknown tool: `rpc_error`, with the name as sent.
- `no_file_urls`: no answer carries a fetchable URL. A `/files` link is
  a bearer credential for its file that outlives the token that got
  it. Gone are `media.url` (messages, earlier versions, a message's
  history), `link_preview.image.url`, `photo_url` (`telegram_list_groups`,
  `telegram_get_group`), `profile_photo_url` (`telegram_get_user`) and
  `url` of the photo histories (`telegram_get_group_history`,
  `telegram_get_user_history`). The metadata stays: file ids, type,
  size, file name, extension, `stored`.
- `hide_deleted`: deleted messages do not exist for the token.

The defaults (NULL, 0, 0) are every token's behaviour before the
policy, so every existing token answers byte for byte as it did; the
captured answers (`testdata/mcp/drogon.json`) are replayed against a
token without a policy. An allowlist stored as an empty array is every
tool too. A non-empty allowlist naming no tool that exists (a tool
renamed or removed later) allows nothing: it never falls back to every
tool.

## The link preview's own URL

`no_file_urls` also leaves out the link preview's `url` and
`display_url`, though they are the linked page's address and not a
`/files` link. The requirement was that no answer carries a fetchable
URL, tested as "no `url` key anywhere in an answer with media and link
previews"; the page's address is fetchable, and a reader that wants it
has it in the message text. The rest of the preview (site name, title,
description, author, type, its image's metadata) stays. The message
text is never changed: a URL written in a message is content.

## Where it is enforced

In one place each, so that "is the policy applied?" stays a grep:

- The allowlist in `Server` (`internal/mcp/protocol.go`): `listTools`
  and `callTool`, the only places a tool is looked up.
- File URLs in `telegram.fileURL` (`internal/mcp/tools.go`), the only
  caller of the link maker; the link preview's address in `messageRow`,
  the one row emitter. A test counts the calls.
- Deleted messages in the gate (`internal/mcp/gate.go`): `chatGate`
  adds `liveCond`, `m.deleted_at IS NULL`, to the gate's condition for
  groups and private chats alike, so every message statement built on
  the gate leaves deleted rows out whatever the filter says (`deleted =
  true`, `deleted_at`, `order_by: "deleted_at"` find nothing). The one
  message tool that runs statements of its own per group,
  `telegram_list_recent_messages`, adds the gate's `live` to each. A
  message's edit history (`telegram_get_messages` with
  `include_history`, `telegram_get_message_history`), its link preview
  and its deletion details are read only for rows the gate let through,
  so a deleted message's are unreachable; its id in
  `telegram_get_messages` comes back in `missing_ids`, as an unknown
  id does. `telegram_popular_words` does not count its words, and
  `telegram_list_group_senders` and `telegram_count_user_messages` do
  not count it.

## What hide deleted does not change

- `telegram_get_group`'s `first_message_date` and `last_message_date`
  are those of the live messages (`liveCond`, one reverse walk of the
  `(chat_id, message_id)` index each). Its `message_count` and
  `distinct_senders`, `telegram_list_groups`' `message_count`, and the
  user tools' `message_count` and the senders' `messages_total` are the
  archive's stored counters or an index-only count, and include deleted
  messages: they are aggregates that name no message, and recounting
  them would scan the whole group.
- A live message that replies to a deleted one keeps its
  `reply_to_message_id`: the id is part of the live message.
- Under hide deleted the senders' count of a group without a date
  range reads the rows as well as the `(chat_id, sender_user_id)` index;
  it is slower on a large group and may reach the statement time limit
  sooner.

## Read with the token

The policy is read by `ResolveToken`, in the statement that finds the
token, on every request, and put in the request's context
(`mcp.WithPolicy`); a change counts from the next request. An
allowlist that cannot be read fails the request rather than allow
every tool.

## Rolling back

The down migration drops the three columns, which gives every token
every tool, URLs and deleted messages again. Revoke a token whose
policy matters before rolling back.

## Setting it

- POST `/api/mcp/tokens` and PATCH `/api/mcp/tokens/{id}` take
  `policy`, `{"tools": [...], "no_file_urls": b, "hide_deleted": b}`,
  replaced as a whole like the scope; a field left out is its default,
  so `{}` is the default policy. Whoever manages the token sets it (the
  tokens list's rule), a member holding `mcp_tokens` for its own tokens
  included. So a member may lift a policy an admin set on its token:
  the policy bounds the program holding the token, which cannot change
  it (that takes a web session, not the token), not the member, whose
  token still reads only what the member sees on the web. Whether an
  admin's policy should bind the member too is left open.
- A tool `/mcp` does not have is 400 `bad_request`, checked before
  anything of the request is written; each tool is kept once, in the
  order of `tools/list`.
- The tokens list shows each token's `policy` and offers `tool_options`,
  every tool in the order of `tools/list`.
- A change is audited as `mcp_token_policy` (`token <id>: no file
  URLs; hide deleted; tools a, b`, `every tool` for none), the switches
  first so that a row cut to the column's 255 characters loses tool
  names, never a switch; at minting only when the policy is not the
  default; an unchanged policy writes no row.
