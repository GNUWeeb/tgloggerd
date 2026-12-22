-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- A token that had to name a chat in each call may again search every
-- group in its scope at once; what it can reach does not change
-- (decisions/2026-12-22-mcp-require-group.md).
ALTER TABLE web_mcp_tokens
	DROP COLUMN require_group_id;
