<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, message counts over time over MCP

For the mcp-counting item: "messages per day this month" or "the busiest
hour" needed every message to be read, page by page. The tool
`telegram_message_activity` counts them in the database.

## What it answers

- `bucket` is `hour`, `day`, `week` or `month`, a time line, or
  `hour_of_day` or `weekday`, which add up the whole range. Weeks begin
  on Monday, weekday 1 is Monday, and months are the calendar's.
- Every bucket of the range is in the answer, the empty ones with 0, so
  that a gap in a chart is the group's silence and not a missing row.
  `start` is the bucket's own first second, also where the range begins
  later; the first and last bucket count what lies in the range.
- `messages` counts every message; `senders` the distinct users who sent
  them. A channel post and an anonymous admin's message have no user, so
  they are in `messages` alone. The leaderboard leaves them out; this is
  a count of messages, not of people.
- The range used is always stated. It ends now unless `end_date` is
  given, and begins at the first message unless `start_date` is. A row
  stored with date 0 is of no time and never counted.
- At most 1000 buckets of time (41 days of hours, 32 months of days).
  More is an error that says how many the range holds, not a list cut
  short, which would read as the whole range.

## Days at an offset

- `utc_offset` is a fixed offset, not a zone name: a zone needs MySQL's
  time zone tables or the service's own copy, and would make days of 23
  and 25 hours. A caller who minds summer time asks for each half of the
  year with its own offset.
- A plain date (`2026-01-31`) in `start_date` and `end_date` is a day at
  `utc_offset`. Elsewhere it is a UTC day, and with the default offset
  it is here too. Read as UTC at `+07:00`, "January" would begin at
  seven in the morning, and the first day would count 17 of its 24
  hours. A time without an offset stays UTC, as in every tool; one with
  an offset, and a unix timestamp, are the instant they name.
- The buckets are integer arithmetic on the date plus the offset; a
  month is taken from the day's number (`FROM_DAYS`), a calendar without
  a zone. The session's `time_zone` changes nothing (tested).

## Chats without an answer

A chat the token does not reach answers with no buckets and no error,
the same for one that does not exist, one not exposed and one outside
the scope. A readable group with no message up to `end_date` answers so
too when no `start_date` is given, since there is no first message to
begin at; `start_date` is then `end_date`, a range of nothing. Given a
`start_date`, it answers the range's buckets with zeros, which tells a
readable group from an unreadable one. That is no secret:
`telegram_list_groups` lists exactly the readable ones.

## The statement

One statement with a hint for `(chat_id, date, sender_user_id)`, which
holds all it needs. On a synthetic group of 500,000 messages over five
years, by day: 0.45 s, and 1.3 s without the hint, when MySQL walked the
chat's message ids and read every row. A token that hides deleted
messages reads the rows as well, 1.2 s. The first message is one step
into the same index. Counting by bucket and sender first and adding up
after was slower (1.3 s to 1.6 s against 0.4 s).
