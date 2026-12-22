-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- A record of each MCP read (docs/todo/mcp-read-log.md,
-- decisions/2026-12-21-mcp-read-log.md): one row per tools/call the
-- /mcp endpoint ran, so whoever manages a token can see what the
-- program holding it read. Notifications, tools/list and requests
-- refused before a call (401, 403) leave no row.
--
-- What a call named and got, never what it asked for: the tool, the
-- chat ids of its group_id and group_ids arguments, how many rows or
-- items it returned and whether it failed. No message text, no filter
-- value, no error message (those quote the filter) and no token.
--
-- Additive: a new table only. The web service writes the rows in
-- batches, after the answers went out, so a crash loses the last
-- second or so of records; it deletes rows older than
-- MCP_READ_LOG_DAYS (webapi/README "MCP").
--
-- No foreign keys: a batch must not fail as a whole because one token
-- or account went away between the call and the write, and a record
-- outlives a deleted token until it ages out (the API reaches records
-- only through a token, so those are never shown).
CREATE TABLE web_mcp_reads (
	id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
	called_at   DATETIME        NOT NULL COMMENT 'When the call started running.',
	token_id    BIGINT UNSIGNED NOT NULL COMMENT 'web_mcp_tokens.id.',
	owner_id    BIGINT UNSIGNED DEFAULT NULL
	                            COMMENT 'The token''s owner at the call; NULL for none (the superadmins'').',
	client      VARCHAR(255)    NOT NULL DEFAULT ''
	                            COMMENT 'Where the call came from: an address, or the listener''s name.',
	tool        VARCHAR(64)     NOT NULL COMMENT 'The tool asked for, known or not; empty if none.',
	chat_ids    JSON            NOT NULL COMMENT 'Array of the group_id and group_ids the call named.',
	items       INT UNSIGNED    NOT NULL COMMENT 'Rows or items returned; 1 for a single object, 0 on error.',
	outcome     ENUM('ok', 'tool_error', 'rpc_error') NOT NULL
	                            COMMENT 'tool_error: an isError result; rpc_error: a JSON-RPC error.',
	duration_ms INT UNSIGNED    NOT NULL COMMENT 'How long the call ran.',

	PRIMARY KEY (id),
	KEY idx_web_mcp_reads_token (token_id, id),
	KEY idx_web_mcp_reads_called (called_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
  COMMENT='One row per MCP tools/call: who read what, never the text.';
