<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, a literal piece of a message's text over MCP

For the mcp-search-paging item. `match`, the full-text search, ignores
words under 3 characters and finds only whole words and prefixes.
Indonesian chat is full of short words, and Japanese and Chinese are
written without the spaces it splits words at.

- `telegram_search_messages` takes `contains` on `text`: a `LIKE` for
  the value as given, its `%`, `_` and `\` escaped. It compares by the
  column's collation, so case and accents are ignored, and for Japanese
  hiragana or katakana and full or half width.
- No index serves it, so it reads every message it may match. That is
  bounded, not made fast: one chat, named by the `group_id` argument,
  and a range of at most 92 days (three months) of send time.
- The range must hold for the whole filter: only `date` conditions that
  are the filter itself or in its outermost `and`s count. Under an `or`
  or a `not` a date bounds a part of the matches only. `=`, `>=`, `>`
  and `between` give the start, which is required; an end left out, or
  in the future, is now. An `in` list of dates and `!=` do not count.
- A range without an end may start a minute earlier than 92 days ago.
  The caller counts the days from its own clock before it sends the
  call, and a limit to the second would refuse it now and then.
- At most 4 `contains` conditions per filter, as for `match`; a value
  has at least 1 character and at most the filter's 512 bytes.
- Each refusal is an `isError` that says what to add. It comes before
  any message is read, and is the same whether or not the token reads
  the chat.
- `contains` never changes the order: it gives no relevance. Beside a
  `match` the order is what the `match` gives.
- `not_contains` and `starts_with` on `text` stay refused; `{"not":
  {... "contains" ...}}` is the first. A message without text (NULL in
  the archive) contains nothing, so a `not` keeps it; a bare `LIKE`
  would have dropped it from both.

## The index is named

The statement that chooses the ids, and the count of `include_total`,
carry a hint naming the `(chat_id, date)` index, whatever the order.
Left alone MySQL takes an index in the order asked for and counts on
filling the page early, which a rare value never does. On a synthetic
table of 480,000 messages in four chats (240,000 in the one searched),
a value found once in a range of 90 days that holds 19,737 of the
chat's messages read:

| order | without the hint | with it |
|---|---|---|
| `date` | 39,473: the range of all four chats | 19,737 |
| `message_id` | 240,000: the whole chat | 19,737 |

- The matches are then sorted, so a frequent value reads the whole
  range too, where stopping early would have been cheaper. The cost is
  the same for every value, and bounded.
- The hint names the full-text index next to it. MySQL fails a `MATCH`
  whose index a hint leaves out (error 1191). That index can serve
  nothing but a `match`; one that must hold is still read from it, and
  a broad one costs what it does without `contains`.
- It is an optimizer hint, not `FORCE INDEX`: should the index be
  missing, the search gets slow instead of failing.
- `TestMCPTextContainsReadsTheRange` counts the rows MySQL walks, and
  fails without the hint.

Not done: an ngram full-text index, which would serve this without
limits. It costs gigabytes on the archive and serves only this.
