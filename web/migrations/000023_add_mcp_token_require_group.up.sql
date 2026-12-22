-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- One more setting of an MCP token's policy (web migration 000022;
-- decisions/2026-12-22-mcp-require-group.md): whether a call has to
-- name the chat it reads, for a token given to a program that answers
-- in one chat at a time.
--
-- Additive: the default is every token's behaviour before it, a call
-- without a group_id reads every group in the token's scope.
ALTER TABLE web_mcp_tokens
	ADD COLUMN require_group_id TINYINT(1) NOT NULL DEFAULT 0
		COMMENT '1: a message tool called without group_id is refused.'
		AFTER hide_deleted;
