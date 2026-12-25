-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- A token that had links to files that are not stored gets links to
-- stored files only; what it can reach does not change
-- (decisions/2026-12-23-mcp-unstored-links.md).
ALTER TABLE web_mcp_tokens
	DROP COLUMN link_unstored_files;
