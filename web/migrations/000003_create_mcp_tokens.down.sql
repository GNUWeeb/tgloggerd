-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Dropping the table revokes every MCP token, which is the safe direction.
DROP TABLE IF EXISTS web_mcp_tokens;
