# mcp-reader-fields

Give an MCP reader the two fields it needs to read a chat's history
safely: whether a message's sender is a bot, and when each group's
archive last grew.

## Why

Message rows do not carry sender_is_bot (it is a filter field only),
and nothing a token narrowed to the search and group-list tools can
call says how fresh a group's archive is.

## Scope

- sender_is_bot as a row key, emitted only when fields names it, so
  default answers are unchanged (as is_outgoing is handled).
- In telegram_list_groups, on request only (a parameter), the newest
  stored message's date for each readable group: one indexed lookup
  per group.
- The stable reading contract (one tools/call per page of history,
  its filter, fields and error behaviour) written in web/docs/mcp.md,
  with an example that names no real chat.

## Depends on

- mcp-token-policy

## Done when

- sender_is_bot appears only when asked; the freshness value equals
  the newest stored date of the group; existing answers are
  unchanged.
- The Go suite passes with -race.
