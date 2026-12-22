# mcp-require-group

<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

Make an MCP call that forgets its chat, or names it wrongly, fail
instead of reading every group the token reaches.

## Why

A `group_id` that is missing, or is a string such as `"-100..."`, is not
refused: the call covers every group in the token's scope. One bug in a
program could show one group's messages in another.

## Scope

- Every tool that takes `group_id` refuses one that is present and not
  an integer, for every token.
- A policy setting `require_group_id`, off by default: a tool that can
  run without `group_id` refuses a call without it. Set, shown and
  audited like the other policy settings, in the API and the app.
- Without the setting, a search naming no chat keeps reading the whole
  scope.

## Design notes

- One place each, like the other policy settings: the gate knows the
  call's chat.
- Web migration 000023, additive.

## Depends on

Nothing.

## Done when

- A string `group_id` is an `isError` result; a missing one is refused
  only under the policy; existing tokens' well-formed calls answer as
  before.
