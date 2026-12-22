<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, fields for an MCP reader of a chat

Amended on 2026-12-22 by
[2026-12-22-mcp-page-by-id.md](2026-12-22-mcp-page-by-id.md): the
reading contract pages by message id; and by
[2026-12-22-mcp-text-contains.md](2026-12-22-mcp-text-contains.md):
`text` takes `contains` as well, within limits.

For the mcp-reader-fields item: what a program reading one chat's
history over MCP (a bot answering in a chat, with a token bounded as
in [2026-12-21-mcp-token-policy.md](2026-12-21-mcp-token-policy.md))
needs from the message rows and the group list.

## `sender_is_bot` on a message row

- A row carries `sender_is_bot` only when `fields` names it, on every
  tool that returns message rows (search, recent, get messages). A row
  without `fields`, or with `fields` not naming it, is as before.
- It is true when the sender's user row says the account is a bot
  (`telegram_users.type = 'bot'`), the same test as the filter field of
  that name, and false otherwise: for a person, a sender the archive
  does not know, and a message without a sender (a channel post, an
  anonymous admin). It comes from the users row the row's display
  joins already read, so it costs no lookup.
- `compact` drops it when false, as it does `is_outgoing`.
- Like `is_outgoing`, it is left out of `rowFields`: the error for an
  unknown name in `fields` lists the same names as before, so that
  answer is unchanged for every token. `tools/list` names it in the
  `fields` description of the message tools; `tools/list` therefore
  changed for every token (captured answer: `tools-list` in
  `testdata/mcp/overrides.json`). No `tools/call` answer changed.

## How fresh a group's archive is

- `telegram_list_groups` takes `include_last_message_date` (a boolean,
  default false). When it is true each group carries
  `last_message_date`: the unix `date` of the group's newest stored
  message, absent when the group has none (or only messages stored
  with date 0, which is a stored value, not a time). Without it the
  answer and its statement are as before.
- It is `telegram_get_group`'s `last_message_date`, computed by the
  same code (`spanEnd`): the date of the message with the highest
  message id, one reverse walk of `uq_group_messages_chat_msg`
  `(chat_id, message_id)` stopped at its first row. Message ids grow
  as messages arrive, so this is when the group's archive last grew.
  A token narrowed to the search and the group list cannot call
  `telegram_get_group`, hence the parameter.
- One statement per group listed, the chat id bound as a constant. A
  correlated subquery in the list's own statement was tried and
  rejected: with the chat id taken from the outer row MySQL read every
  message of the group through the index and sorted them (measured:
  30,008 rows read per group on a synthetic 60,000-row table, against
  1 row with the constant). Ordering by `date` instead of the message
  id picked the archive-wide `(date)` index, a walk across every group.
- Hide deleted: the value counts only live messages (`liveCond`, the
  gate's condition), as `telegram_get_group`'s first and last message
  dates already do (2026-12-21-mcp-token-policy.md, "What hide deleted
  does not change"). Deleted messages do not exist for such a token;
  a date newer than any message it can read would send the reader
  looking for one it cannot get. The walk then stops at the newest live
  row, so it reads as many rows as there are deleted messages after
  it. The stored counters (`message_count`) still count deleted
  messages, as before.
- Private chats in `private_chats` get no date: the item is about
  groups, and only `private.go` may name their table.

## The reading contract

`web/docs/mcp.md`, "Reading a chat's history (stable use)", is the
contract: one `tools/call` of `telegram_search_messages` per page, with
no `initialize` before it, its filter, ordering, fields and answer
shape, the freshness call, and the errors. What it names is kept
working; changing it is a breaking change. A test sends those calls
with a token set up as it says (`TestMCPReaderContract`).

Written against what the code does, which differs from the first
draft of the contract in three places; the code was not changed:

- `text` is a full-text field whose only operator is `match` (MySQL
  boolean mode), not `contains`. A literal phrase is written in double
  quotes; words shorter than 3 characters are ignored; a value takes
  at most 10 terms and 2 wildcards. `contains` on `text` is an
  `isError` result.
- The media's file name is the key `filename`, present only when the
  archive knows one (photos usually have none), next to `file_id`,
  `type`, `size`, `extension` and `stored`.
- `limit` goes up to 200 on the server; 50 is what the reader asks for.

`order_by` must be given: a `match` without it orders by relevance,
which has no cursor and is not newest first.
