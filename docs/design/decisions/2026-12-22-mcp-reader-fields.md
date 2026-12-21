# Decision log: 2026-12-22, fields for an MCP reader of a chat

For the mcp-reader-fields item: what a program reading one chat's
history over MCP (a bot answering in a chat, with a token bounded as
in [2026-12-21-mcp-token-policy.md](2026-12-21-mcp-token-policy.md))
needs from the message rows and the group list.

## `sender_is_bot` on a message row

- A row carries `sender_is_bot` only when `fields` names it, on every
  tool that returns message rows (search, recent, get messages). A row
  without `fields`, or with `fields` not naming it, is as before.
- It is true when the sender's user row says the account is a bot
  (`telegram_users.type = 'bot'`), the same test as the filter field of
  that name, and false otherwise: for a person, a sender the archive
  does not know, and a message without a sender (a channel post, an
  anonymous admin). It comes from the users row the row's display
  joins already read, so it costs no lookup.
- `compact` drops it when false, as it does `is_outgoing`.
- Like `is_outgoing`, it is left out of `rowFields`: the error for an
  unknown name in `fields` lists the same names as before, so that
  answer is unchanged for every token. `tools/list` names it in the
  `fields` description of the message tools; `tools/list` therefore
  changed for every token (captured answer: `tools-list` in
  `testdata/mcp/overrides.json`). No `tools/call` answer changed.
