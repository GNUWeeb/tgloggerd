-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Drops the two properties; every remaining row means both again, as
-- before 000055. A group that has only one of them is withdrawn
-- first, rather than gaining the other: a group readable over MCP
-- only must not become public on the web by a rollback. Failing
-- closed is the table's rule (000022). Their ownership records in the
-- web's database stay: exposing the group again keeps that owner.
DELETE FROM telegram_public_groups WHERE mcp_readable = 0 OR web_public = 0;

ALTER TABLE telegram_public_groups
	DROP COLUMN web_public,
	DROP COLUMN mcp_readable,
	ALGORITHM=INSTANT;
