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

## A policy that requires one

- `require_group_id` is a setting of the token's policy
  (2026-12-21-mcp-token-policy.md), stored with it in `web_mcp_tokens`
  (web migration 000023, additive) and read with it on every request.
  With it a message tool called without a `group_id`, or with null, is
  an `isError` result: `this token must name one chat: pass group_id`.
- It is opt-in, and the default is no. This amends the last bullet of
  [2026-12-22-mcp-preview-address.md](2026-12-22-mcp-preview-address.md),
  which decided that no policy requires a `group_id`: a token without
  the setting keeps reading its whole scope when a search names no chat,
  as decided there.
- One place, `chatGate` in `internal/mcp/gate.go`: under the setting no
  gate over every readable group is ever built, so no message statement
  can run over them, a later tool's included. Today it stops
  `telegram_search_messages` and `telegram_list_recent_messages`; every
  other message tool requires a `group_id` itself.
- A `group_id` condition in the filter does not count. It may sit under
  "or" or "not" and bound nothing, and telling when it does bound the
  filter is a second rule that could be wrong; the argument is always
  there to use.
- `telegram_list_groups` is not affected: a program finds there which
  chats it can name. Nor is `telegram_get_group` with `group_ids`: the
  call names every group it reads, and answers their titles and counts,
  no message. The user tools take no `group_id`.
- It guards against a program's mistake, not against the program: a
  token can still read each chat of its scope, one per call. What a
  token must never read belongs outside its scope.
- Set, shown and audited like the other settings: `require_group_id`
  in the `policy` of POST and PATCH `/api/mcp/tokens`, false when left
  out, since a policy is written as a whole; in the tokens list's
  `policy`; and `require group_id` in the `mcp_token_policy` audit row,
  after `hide deleted` and before the tools, so that a row cut to the
  column's length keeps it.
