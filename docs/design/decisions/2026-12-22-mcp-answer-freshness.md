<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, freshness in an MCP answer

For the mcp-reader-freshness item. A reader called
`telegram_list_groups` after each read only to learn whether the archive
had caught up and whether its token reached the group at all, since a
group out of reach answers as an empty one.

## `include_freshness`

- A boolean, default false, on `telegram_search_messages`,
  `telegram_list_group_senders`, `telegram_count_user_messages`,
  `telegram_message_activity`, `telegram_top_messages` and
  `telegram_reply_pairs`. Without it an answer is as before. The tools
  about single messages or users do not take it.
- It adds `group_readable` and `last_message_date` beside the answer's
  own keys. `telegram_count_user_messages` already answers a
  `last_message_date`, the user's; renaming that would break its
  callers, so the group's date is `group_last_message_date` there.
- `last_message_date` is the one of `telegram_list_groups`, by the same
  code (`spanEnd`, one reverse walk of `(chat_id, message_id)`): the
  newest live message for a token that hides deleted ones, absent for a
  chat without messages. It works for a private chat in the scope.
- `group_readable: false` says that this token cannot read a chat of
  that id. It is the same for a group that is not exposed, one outside
  the scope and one that does not exist, so it confirms no group. That
  an empty answer may mean "not readable" was already documented; the
  key only saves the caller from guessing.
- The date is read before the tool runs. A message stored in between may
  be in the answer and newer than the date; the other way round a reader
  would take the answer to hold a message it was too early for.
- It needs an integer `group_id`: the search, which can do without one,
  refuses the combination instead of leaving the keys out.
- One wrapper (`withFreshness`) adds the argument and the keys around
  each tool's handler, so the tools do not know of it.

## The reading contract

`telegram_list_group_senders` and `telegram_message_activity` join the
contract of `web/docs/mcp.md`, "Reading a chat's history": their
arguments and keys named there are kept working. Of the leaderboard's
filters the contract names the two message id bounds; the others are
described with the tool and may still change. The contract's example
policy lists both tools. `TestMCPReaderContract` sends the calls.
