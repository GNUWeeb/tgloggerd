-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- One more setting of an MCP token's policy (web migration 000022;
-- decisions/2026-12-23-mcp-unstored-links.md): whether a message's file
-- that is not stored has a link too, which fetches it from Telegram
-- when opened, for a program that reads the files itself.
--
-- Additive: the default is every token's behaviour before it, only
-- stored files have links.
ALTER TABLE web_mcp_tokens
	ADD COLUMN link_unstored_files TINYINT(1) NOT NULL DEFAULT 0
		COMMENT '1: a file not stored has a link when opening it can fetch it.'
		AFTER require_group_id;
