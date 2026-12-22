-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- The next federation id, so a deleted federation's id is never given
-- out again. The ids are not AUTO_INCREMENT (web migration 000006) and
-- were MAX(id) + 1: once the newest federations were deleted, the next
-- one took a deleted id, and an MCP token's scope entry left behind for
-- the deleted federation (web migration 000019) reached the new one's
-- groups.
--
-- Additive: a new one-row table, and a new comment on the id column.
-- The web service takes the row's lock to create a federation, uses
-- next_id or, if higher, MAX(id) + 1 (a row inserted by hand behind
-- it), and moves next_id past the id it used.
CREATE TABLE web_federation_seq (
	one     TINYINT UNSIGNED NOT NULL DEFAULT 1 COMMENT 'Always 1: the table has one row.',
	next_id BIGINT UNSIGNED  NOT NULL COMMENT 'Above every federation id ever given.',

	PRIMARY KEY (one),
	CONSTRAINT ck_web_federation_seq_one CHECK (one = 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
  COMMENT='The next web_federations.id; ids are never reused.';

-- Past every id given so far: the live ones, the ids scope entries
-- still name, and every id a federation_create audit row recorded
-- ("federation <id> <name>...", the editor's only format; the audit is
-- never pruned).
INSERT INTO web_federation_seq (one, next_id)
SELECT 1, GREATEST(
	(SELECT COALESCE(MAX(id), 0) FROM web_federations),
	(SELECT COALESCE(MAX(target_id), 0) FROM web_mcp_token_scopes
		WHERE kind = 'federation'),
	(SELECT COALESCE(MAX(CAST(SUBSTRING_INDEX(SUBSTRING_INDEX(detail, ' ', 2), ' ', -1)
		AS UNSIGNED)), 0)
		FROM web_audit
		WHERE action = 'federation_create' AND detail REGEXP '^federation [0-9]+ ')) + 1;

ALTER TABLE web_federations
	MODIFY id BIGINT UNSIGNED NOT NULL
		COMMENT '0 is Default; others from web_federation_seq, never reused.',
	ALGORITHM=INSTANT;
