# mcp-reader-freshness

<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

Let a reader learn from the answer itself whether the archive has caught
up and whether its token reaches the group, and promise the counting
tools it depends on.

## Why

A reader calls telegram_list_groups after each read only for the group's
newest message date and whether the group is there at all. And the
reading contract covers two tools while readers use the leaderboard
too.

## Scope

- `include_freshness: true` on the search and the counting tools adds
  `last_message_date` and `group_readable`. False says only "not readable
  with this token".
- The reading contract gains the leaderboard and the activity tool: their
  arguments and keys, and both tools in the example policy.

## Design notes

- The date is telegram_list_groups' `last_message_date`, by the same
  code.

## Depends on

- mcp-search-paging
- mcp-require-group
- mcp-counting
- mcp-reply-stats

## Done when

- One call gives the page and its freshness; without the argument every
  answer is as before.
- The contract test sends the documented counting calls.
