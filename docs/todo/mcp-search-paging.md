# mcp-search-paging

<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

Let telegram_search_messages page a chat by message id at any age, and
search message text for a literal piece of it.

## Why

The documented way to page back is `message_id <` the oldest id seen,
ordered by date. MySQL then walks the dates from the newest message and
drops every row above the id, so the call gets slower with age and
fails at the time limit some ten thousand messages back.

`match` skips words under 3 characters and finds only whole words and
prefixes. Indonesian chat is full of short words, and Japanese and
Chinese text has no spaces to split words at.

## Scope

- `order_by: "message_id"`, served by uq_group_messages_chat_msg, both
  directions, with a cursor. Ids are per chat, so it needs `group_id`.
- `contains` on `text`: a literal, case- and accent-insensitive piece of
  the text, allowed only with `group_id` and a date range of at most 92
  days that holds for the whole filter. Refused otherwise with an error
  that says what to add.
- The reading contract pages by message id; the old way keeps working.

## Design notes

- The `contains` scan must walk (chat_id, date): with a rare value and a
  LIMIT, MySQL may pick another index and run into the time limit.
- No new full-text index: an ngram one over the archive costs gigabytes
  and serves only this.

## Depends on

Nothing.

## Done when

- Paging back by id reads about as many rows as it returns, at any age.
- `contains` finds a two-letter word and a piece of Japanese text, and
  its refusals are tested.
