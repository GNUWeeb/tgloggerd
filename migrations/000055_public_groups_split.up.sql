-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Two properties for each exposed group, where the row alone used to
-- decide both (docs/design/decisions/2026-12-21-mcp-exposure-split.md):
--
--   mcp_readable  the MCP endpoint may read the group (its gate);
--   web_public    a signed-out visitor may read the group's chat, its
--                 JSON feed, its live stream and its public tabs.
--
-- Until now a row meant both, so a group could not be given to an MCP
-- reader without publishing its chat on the web. Both default to 1:
-- every group exposed before this migration keeps both, and no answer
-- changes. A row with both off would be the same as no row; the web
-- removes the row instead of storing that state, so readers that only
-- ask whether a row exists (the ownership of an exposed group, the
-- daemon's contact backfill order) keep their meaning.
--
-- Additive, and instant (metadata only): the table holds real data.
-- The web's account gets UPDATE on the two columns in
-- docker/mysql/web-grants.sql, which the daemon applies after its
-- migrations on every start.
ALTER TABLE telegram_public_groups
	ADD COLUMN mcp_readable TINYINT(1) NOT NULL DEFAULT 1
		COMMENT '1: readable over MCP (the endpoint''s gate).',
	ADD COLUMN web_public TINYINT(1) NOT NULL DEFAULT 1
		COMMENT '1: the chat is public on the web to signed-out visitors.',
	ALGORITHM=INSTANT;
