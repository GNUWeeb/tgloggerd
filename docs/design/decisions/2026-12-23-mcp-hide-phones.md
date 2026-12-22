<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-23, phone numbers over MCP

For the mcp-hide-phones item. The archive has a phone number mostly
because the person is in the logging account's address book. The other
members of a group do not see it, but a program answering in that group
got it with `telegram_get_user` and had to be trusted to drop it.

- `hide_phone_numbers` is a setting of the token's policy
  (2026-12-21-mcp-token-policy.md), stored with it in `web_mcp_tokens`
  (web migration 000025, additive), off by default: a token without it
  answers as before.
- The key is left out, not emptied. `telegram_get_user` already leaves
  out what was never seen; in the rows of `telegram_get_users`, where an
  empty string means the archive has none, an empty one would say
  something false.
- It covers the search as well as the answers. A filter on
  `phone_number` would confirm a number, or find it digit by digit with
  a prefix, without ever showing it. The field is an unknown one, and so
  is the kind `phone_numbers` of the history.
- `tools/list` keeps its descriptions, which name the field. They are
  the same text for every token, as captured and compared by the tests,
  and naming a field that is refused tells nothing about a person.
- Text is not searched for numbers. What somebody wrote in a message or
  a bio is what every reader of it sees, and guessing which digits are a
  phone number would cut other text.
