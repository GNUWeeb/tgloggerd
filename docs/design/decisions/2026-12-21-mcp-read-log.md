# Decision log: 2026-12-21, a record of each MCP read

For the mcp-read-log item. The project owner decided where the record
lives; the rest was decided with the item.

## Where it lives

- In the web's own database, table `web_mcp_reads`, web migration
  000021. The web's account owns that database, so the record needs no
  grant and no operator step: the webapi service applies the migration
  when it starts (decided by the project owner).
- No foreign keys. A batch of records is one statement, and it must
  not fail because one token or account went away between the call
  and the write. A record of a deleted token stays until it ages out;
  the API reaches records only through a token, so it is never shown.

## What one row is

- One row per `tools/call` that got an answer, an unknown tool's and a
  malformed call's included. Notifications (a `tools/call` without an
  id is one), `initialize`, `ping`, `tools/list`, batches, parse
  errors, refused requests (401, 403, 400 before the body is read) and
  a call whose client went away while it waited for an `MCP_THREADS`
  slot leave none.
- The columns: when the call started running (`called_at`), the token
  (`token_id`), the token's owner at that time (`owner_id`, null for a
  token without an owner record, which counts as the superadmins'),
  where the call came from (`client`), the tool asked for (`tool`, the
  client's string for an unknown one, cut to 64 characters; empty when
  there is none), the chat ids the call named (`chat_ids`, a JSON
  array), how many rows or items it returned (`items`), how it ended
  (`outcome`) and how long it ran (`duration_ms`).
- `owner_id` is the owner, not the minter: the owner is who decides
  what the token reaches (2026-11-20-mcp-auth-by-owner.md), and a
  transfer changes it, so it is kept as it was at the call.
- `client` is the address the request log and the audit use (the
  client behind trusted proxies, `TrustedProxies`). It is text, wide
  enough for a name rather than an address, so a listener that is not
  TCP (a Unix socket, later) records its own name there without a
  schema change.
- `chat_ids` are the call's `group_id` and `group_ids` arguments, each
  once, in the order given, at most 100 (as many as `group_ids`
  accepts); a value that is not an integer is left out (such a call
  failed on it). A chat named only inside a filter is not recorded:
  filter values never are.
- `items` is the answer's `count` when it has one, which every answer
  that is a list has (messages, groups, users, admins, senders, words;
  found messages for `telegram_get_messages`; for
  `telegram_list_groups` the groups, not the private chats beside
  them), 1 for an answer that is one object (a user, a group, a
  message's history, a count of messages), and 0 for an error.
- `outcome` is `ok`, `tool_error` (an `isError` result: a filter to
  fix, a not-found, a timeout) or `rpc_error` (a JSON-RPC error: an
  unknown tool, a missing name, malformed arguments). A tool that a
  token is not allowed (item mcp-token-policy) answers as an unknown
  tool and is recorded as one, so the record needs no change for it.
- Never recorded: message text, filter values, error messages (they
  quote the filter), arguments other than the chat ids, the token, any
  header. The record is written from what `callTool` got and answered,
  in one place (`internal/mcp/callrecord.go`), not by each tool.

## How it is written, kept and lost

- A call only queues its record; a writer of its own writes the queue
  every second, up to 500 rows per statement. No answer waits for the
  web database, and a record that cannot be written is logged (as a
  count, never its contents) and lost; the answer is the same either
  way.
- The queue holds 4096 records. A full queue drops new records and
  the next flush logs how many were dropped.
- On SIGTERM the service stops taking requests, answers those in
  flight, and then writes what is queued. A crash, or a kill without
  SIGTERM, loses what was queued: about the last second of calls.
- Retention: records older than `MCP_READ_LOG_DAYS` days (default 90)
  are deleted at start and every hour, 10000 rows per statement; 0
  keeps them all.
