-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- One more setting of an MCP token's policy (web migration 000022;
-- decisions/2026-12-23-mcp-hide-phones.md): whether the user tools
-- leave phone numbers out, for a token whose reader is to know no more
-- of a person than the members of a group do.
--
-- Additive: the default is every token's behaviour before it, a phone
-- number the archive has is returned.
ALTER TABLE web_mcp_tokens
	ADD COLUMN hide_phone_numbers TINYINT(1) NOT NULL DEFAULT 0
		COMMENT '1: the user tools neither return nor search phone numbers.'
		AFTER link_unstored_files;
