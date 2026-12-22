<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, paging a chat by message id over MCP

For the mcp-search-paging item. A reader pages back through a chat with
`message_id <` the oldest id it has seen. The reading contract asked
for that under `order_by: "date"`, where the condition does not tell
MySQL where to start: it walks the dates from the newest message and
drops every row above the id, so each page costs more than the last and
the call fails at the 5-second limit some way back.

- `telegram_search_messages` takes `order_by: "message_id"`, both
  directions, with `next_cursor` as the other orderings have. It is a
  walk of the unique index on `(chat_id, message_id)` from the bound or
  the cursor on, stopped at the limit.
- It needs `group_id` as an integer. Ids are per chat: across chats the
  order would mean nothing and no index would serve it. Without one the
  call is refused with the words of a `message_id` condition without one
  (`message_id is per chat; pass group_id, or use
  telegram_get_messages`). A private chat in the token's scope works as
  a group does.
- The error for an unknown `order_by` names the new value, so that
  answer changed (captured answer: `search-bad-order-by` in
  `testdata/mcp/overrides.json`). It answers a malformed call, and an
  error that lists the values has to list all of them.
- The reading contract pages by `message_id`. `order_by: "date"` with a
  `message_id` bound keeps working and is described as slow far back.

## Dates

`order_by: "message_id"` with `date` conditions is correct but not
bounded by them. The walk drops messages outside the dates one by one,
so the last page of a window reads on to the end of the chat, and the
first page of a window long ago reads everything newer. On a synthetic
table (480,000 messages in four chats, 240,000 in the one read) the last
page of a 60-day window, 10 messages, read the 226,842 older messages of
the chat as well; ordered by `date`, with the cursor, it read the 10.

- Left so, and documented: `order_by: "date"` is the ordering for a
  window of dates, which bounds it on both sides, and a reader that
  pages by id stops by itself at the first message older than it wants.
- Not done: deriving an id bound from the dates. Ids and dates grow
  together, but nothing in the archive guarantees it for every row, and
  a message left out silently is worse than a slow page.
- Not done: tying the statement to the id index. MySQL picks it for
  every form of the contract's call; for a range of dates narrow enough
  to sort it reads `(chat_id, date)`, which is then the cheaper of the
  two.

## Measured

A page of 50 below an id from the middle of the chat's history, on the
same synthetic table: `order_by: "date"` walked 240,101 entries of the
date index, `order_by: "message_id"` 50 entries. A test pages a chat
of 3,000 messages and counts the rows MySQL walks
(`TestMCPPageByIDReadsThePage`).
