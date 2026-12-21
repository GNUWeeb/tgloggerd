# mcp-read-log

Record each MCP tools/call: when, which token and owner, which tool,
which chats it named, how many rows it returned, and whether it
failed.

## Why

A read leaves no record today beyond the token's last_used_at and the
optional request-shape log. An owner granting a token to another
program needs to see what it read.

## Scope

- One row per tools/call (not per notification or tools/list): time,
  token id, owner account id, tool name, the chat ids named
  (group_id, group_ids), the number of rows or items returned, and
  whether it ended in an error. Never message text, filter values or
  the token.
- Written without slowing the call noticeably (batched or
  asynchronous); what a crash may lose is documented, and so is the
  retention or pruning rule.
- Visible in the API to whoever may see the token (the tokens list's
  rule); a UI page is optional.

## Design notes

- The table lives in the web's database, which the web's own account
  owns, so it needs no new grant.

## Depends on

Nothing.

## Done when

- One search leaves one record naming the token, the tool and the
  group, with its row count; a failed call is recorded as an error;
  no record holds text or filter values.
- The Go suite passes with -race, and the migration checks pass.
