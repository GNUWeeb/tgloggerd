-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- CAUTION: a token that was not to know phone numbers reads them again
-- (decisions/2026-12-23-mcp-hide-phones.md).
ALTER TABLE web_mcp_tokens
	DROP COLUMN hide_phone_numbers;
