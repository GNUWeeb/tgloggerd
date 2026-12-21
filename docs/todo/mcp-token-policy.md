# mcp-token-policy

Give each MCP token a policy: which tools it may call, whether its
answers may carry file URLs, and whether it may see deleted messages.

## Why

A token can call every tool today: user profiles with phone numbers,
edit history, deleted messages' text, and file URLs, which are bearer
credentials that outlive the token. A reader exposed to hostile text
(a bot answering in a chat) must be bounded by tgloggerd, not only by
its own good behaviour.

## Scope

- Stored with the token, set when minting or by PATCH, shown in the
  tokens list, audited like scope changes.
- Tool allowlist: empty means every tool. Any other tool answers
  exactly as an unknown tool, and tools/list lists only the allowed
  ones.
- No file URLs: no answer carries a fetchable URL (media, link
  preview images, profile, group and history photos); the metadata
  (type, size, file name, stored) stays.
- Hide deleted: the gate excludes deleted rows for every message
  tool, whatever the filter says; deletion details and the edit
  history of deleted messages are unreachable.

## Design notes

- Enforce in the one gate and the one row emitter, never per tool, so
  that "is the policy applied?" stays a grep.
- The defaults keep every existing token's answers byte for byte.

## Depends on

- mcp-exposure-split

## Done when

- A limited token gets an unknown-tool answer for the user, history
  and message-by-id tools, and tools/list shows only its tools; with
  no file URLs, a search answer with media and link previews has no
  url key; with hide deleted, deleted = true returns nothing and no
  message tool returns a deleted row; a token without a policy
  answers byte for byte as before.
- The Go suite passes with -race, and the migration checks pass.
