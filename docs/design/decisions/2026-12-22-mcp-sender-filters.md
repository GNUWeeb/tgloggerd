<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, filters for the MCP leaderboard

For the mcp-counting item: `telegram_list_group_senders` could be
narrowed by date only, so "who posts the most photos" or "who talks the
most about X" meant reading every message.

## The filters

Six optional arguments, which combine with each other, with the dates
and with `include_total`:

- `after_message_id` and `before_message_id`, both exclusive, as `>`
  and `<` are in the filter tree. A reader told to forget all before a
  message has only its id, and needed a call more to learn its date.
- `content_type`, one kind.
- `match`, one full-text value under the limits of the filter tree's
  `match` (`checkMatch`): the same search, at the same cost.
- `exclude_bots`: accounts that are bots (`telegram_users.type`).
- `include_deleted`, default true, the count as it always was. It only
  narrows: under `hide_deleted` the gate leaves deleted messages out
  whatever it says, and `true` changes nothing.

A filter of the wrong type or value is an error, never ignored: a board
of everybody would answer another question than the one asked. That
holds for an empty `match` and for ids that leave no room between them.
`null` is an argument left out.

The answer repeats each filter that is set under its own name, and one
at its default is not set. An answer bounded by message ids no longer
says `"range": "all time"`, which it would for want of dates. A call
without filters sends the same statements and gets the same bytes as
before.

## Two lists of content types

The argument takes every kind the column holds (`logdb.MessageTypes`,
the web's own list). The filter tree's `content_type` field still names
the first ten: its list is part of an error message, and so of a
captured answer (`search-bad-enum` in `testdata/mcp`), which stays as it
was. Widening it is a change of that answer to decide on its own.

## The statements

- Bots are left out by a condition on the groups (`HAVING`), which looks
  up each sender's account once, not by one on the messages, which
  looked it up for each: 0.33 s against 0.55 s on a synthetic group of
  500,000 messages from 4,000 senders.
- Every other filter needs the message's row. MySQL then liked to walk
  `(chat_id, sender_user_id)`, whose order saves the grouping a
  temporary table but visits the rows scattered over the table: 2.6 s
  for the live messages of that group and 3.0 s for its `text`, against
  1.0 s and 1.1 s through an index that visits them about in the order
  they are stored. A hint takes that one index away and leaves the
  choice among the others, so a bound by message id or by date still
  reads only its range.
- `total_senders` with a filter counts the groups of the same statement,
  so the two cannot disagree. Without a filter it is the statement it
  was.
- A `match` is found through the full-text index of the whole archive
  before the group and the dates apply, as in a search; a word most
  messages hold may reach the 5-second limit.
