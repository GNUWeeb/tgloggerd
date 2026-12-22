# mcp-counting

<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

A tool that counts a group's messages per hour, day, week or month, and
filters for the leaderboard of who posts most.

## Why

"Messages per day this month" or "our busiest hour" needs every message
read today, some fifty pages for a week of a busy group. The leaderboard
can be narrowed by date only.

## Scope

- `telegram_message_activity`: counts and distinct senders per bucket of
  time, or folded onto the hour of the day or the weekday, at a UTC
  offset, for everyone or one member.
- `telegram_list_group_senders` takes message id bounds, a content type,
  a full-text `match`, `exclude_bots` and `include_deleted: false`.

## Design notes

- (chat_id, date, sender_user_id) covers the counts; a token that hides
  deleted messages reads the rows as well.

## Depends on

Nothing.

## Done when

- The buckets add up to the plain count of the range, empty ones
  included; each filter is tested, alone and combined.
- Existing leaderboard calls answer as before.
