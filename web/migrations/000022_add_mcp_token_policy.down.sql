-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Every token goes back to every tool, URLs and deleted messages: a
-- rollback widens what a token with a policy may do. Revoke such
-- tokens first if that matters (decisions/2026-12-21-mcp-token-policy.md).
ALTER TABLE web_mcp_tokens
	DROP COLUMN hide_deleted,
	DROP COLUMN no_file_urls,
	DROP COLUMN allowed_tools;
