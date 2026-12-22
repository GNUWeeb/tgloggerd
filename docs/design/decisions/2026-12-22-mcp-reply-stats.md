<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, Replies and reactions as statistics over MCP

For the mcp-reply-stats item: the replies and reactions of a message,
counted (`webapi/internal/mcp/replystats.go`; web/docs/mcp.md, "Replies and
reactions as statistics").

## What is counted

- A message's replies are the archived messages of the same chat whose
  `reply_to_id` is its row. The stored `reply_count` column is not
  used: it is Telegram's number as last delivered, NULL on most
  messages, and counts replies the archive may not hold.
- A reply from another chat does not count: it may be a chat the token
  cannot read, whose activity the number would show.
- A message posted in a forum topic is not a reply to the topic's first
  message. TDLib leaves `reply_to` out when it would only name that
  message (`MessagesManager::get_message_object`), so the daemon
  stores no reply target and no condition is needed. Comments of a
  channel post in its discussion group are replies to the post there
  and count. Service messages never are replies: TDLib drops their
  reply target.
- A message's reactions are the sum of the counts in the stored
  `reactions`. NULL, the archive never received any, leaves the key
  out; `[]`, all withdrawn, is 0. The totals are as last delivered and
  understate (message-types.md section 4.7), which the tools'
  descriptions say, since a model quotes the number.
- `hide_deleted`: a deleted reply is not counted. For any other token it
  is, as in the other counts.

## On a message row

- `reply_count` and `reaction_count` are emitted only when `fields`
  names them, on every tool that returns message rows. Like
  `sender_is_bot` they are left out of `rowFields`, so no answer that
  does not ask, the error for an unknown field included, changed; the
  `fields` description in `tools/list` names them.
- `compact` keeps a 0: it drops false and empty fields, and for
  reactions 0 and an absent key say different things.
- One statement per page looks them up by the page's row ids. They are
  not columns of the page's own statement, which stays as it was for
  every call.

## Cost

No new index: the count reads the `reply_to_id` index for the page's
messages alone. On a synthetic table of 800,000 messages the statement
for 200 rows takes 1 ms.
