<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, the chat an MCP call names

For the mcp-require-group item. A program that answers in chats passes
the chat it answers in as `group_id`. The gate took a `group_id` that
was not an integer as none at all, as the Drogon web did, and a search
that names no chat reads every group in the token's scope: a chat id
turned into a string somewhere in the program was enough for one group
to be shown another's messages.

## A `group_id` of the wrong type

- `group_id` present, not null and not an integer is an `isError`
  result, for every token and on every tool that takes one. An integer
  is what it was for the tools that already required one (`intValue`):
  a JSON number written without a fraction or an exponent. A string of
  digits is not converted: the caller has a bug, and guessing right for
  this one hides the next.
- null counts as absent, as it does for `start_date` and `end_date`:
  clients that send every argument of a schema fill the unused ones
  with it.
- The tools that require a `group_id` keep their message, `group_id is
  required and must be an integer`. New is `group_id must be an
  integer, such as -1009999999999`, from `telegram_search_messages`,
  `telegram_list_recent_messages`, and `telegram_get_group` when
  `group_ids` is given next to it: that call reads `group_ids` alone,
  but its caller has the same bug.
- One place, `groupIDArg` in `internal/mcp/gate.go`, which `msgGate`
  asks, so a message tool added later has the check by using the gate.
- This changes answers of malformed calls for existing tokens, on
  purpose. No well-formed call answers differently, and none of the
  captured requests (`testdata/mcp/cases.json`) passes a wrong
  `group_id`, so no override was needed.
- `tools/list` is unchanged: the schemas already said `integer`.
