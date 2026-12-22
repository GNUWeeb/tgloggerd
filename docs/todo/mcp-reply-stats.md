# mcp-reply-stats

<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

Statistics from replies and reactions: the messages with the most of
them, who replies to whom, and the counts on a message row.

## Why

The archive stores each message's reply target and the reaction totals
Telegram delivered, but no tool can rank or count by them.

## Scope

- The most replied-to and the most reacted messages of a group in a
  range.
- Who replies to whom, as pairs with a count.
- `reply_count` and `reaction_count` as optional `fields` of message
  rows.

## Design notes

- Replies are counted from the archive. The stored reply_count column is
  Telegram's own number and is missing on most messages.
- Reaction totals are as last delivered (design/message-types.md 4.7),
  so they understate; the tools must say so.

## Depends on

Nothing.

## Done when

- Rankings, pairs and fields agree with the rows of the fixtures, with
  and without hidden deleted messages.
- Rows whose `fields` do not name the new keys are unchanged.
