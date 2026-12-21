-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- A policy for each MCP token (docs/todo/mcp-token-policy.md,
-- decisions/2026-12-21-mcp-token-policy.md): which tools it may call,
-- whether its answers may carry file URLs, and whether it sees deleted
-- messages, for a token given to a program that cannot be fully
-- trusted.
--
-- Additive: three columns whose defaults are every token's behaviour
-- before them (every tool, URLs, deleted messages), so every existing
-- token answers as it did.
ALTER TABLE web_mcp_tokens
	ADD COLUMN allowed_tools JSON DEFAULT NULL
		COMMENT 'Array of the tool names the token may call; NULL for every tool.'
		AFTER revoked_at,
	ADD COLUMN no_file_urls TINYINT(1) NOT NULL DEFAULT 0
		COMMENT '1: no answer carries a file or link URL.'
		AFTER allowed_tools,
	ADD COLUMN hide_deleted TINYINT(1) NOT NULL DEFAULT 0
		COMMENT '1: deleted messages are left out of every message tool.'
		AFTER no_file_urls;
