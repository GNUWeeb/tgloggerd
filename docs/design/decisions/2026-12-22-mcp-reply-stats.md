<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, Replies and reactions as statistics over MCP

For the mcp-reply-stats item: the messages with the most replies or
reactions, who replies to whom, and both counts on a message row
(`webapi/internal/mcp/replystats.go`; web/docs/mcp.md, "Replies and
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
- `hide_deleted`: a deleted message is not ranked or paired and a
  deleted reply not counted. For any other token deleted messages
  count, as in the other counts. Reaction totals do not depend on it.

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

## `telegram_top_messages`

- The date range is about when the ranked message was sent, so a month's
  ranking answers "which of this month's messages"; a reply counts
  whenever it was sent.
- The count ranked by is in each row whatever `fields` says: a ranking
  without its number is no answer. At least one; ties are newer first,
  so the order is total.
- 50 messages at most: a ranking is read from the top, and each is a
  full row.

## `telegram_reply_pairs`

- A pair has a direction, and the range is about when the reply was
  sent.
- Replies to oneself are left out unless asked for: in a chat they are
  mostly a message continued, and would head the list.
- A reply by or to a message without a user sender has no user to name
  and is left out. In a private chat the logging account's messages are
  its own, once its id is known, as in the leaderboard.
- Names are the leaderboard's (`ownName`), so an address-book label is
  never given as one.

## Both tools

- A group the token cannot read answers as one without messages: an
  empty list, no error, nothing that says whether it exists.
- `group_id` is required, so no call ranks across groups.

## Cost

No new index. Each statement has the 5-second limit. Measured on a
synthetic table of 800,000 messages, 500,000 of them in one group, 40
percent replies and 8 percent with reactions:

| | All time | 7 days |
|---|---|---|
| by replies | 1.8 s | 0.02 s |
| by reactions | 1.3 s | 0.01 s |
| pairs | 1.8 s | 0.01 s |

(`EXPLAIN ANALYZE`, on a busy host.) All time reads each of the group's
rows once, through `(chat_id, message_id)`, and looks up the target of
each reply by its primary key. A short range is read from `(chat_id,
date)`; ranking by replies then looks each message's replies up in the
`reply_to_id` index instead of reading the group's. The optimizer
picks between the two by the range, so there is no hint. The row
counts read the `reply_to_id` index for the page's messages alone.
