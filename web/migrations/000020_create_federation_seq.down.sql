-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Federation ids are MAX(id) + 1 again, so a deleted one may come back.
ALTER TABLE web_federations
	MODIFY id BIGINT UNSIGNED NOT NULL COMMENT '0 is Default; others MAX(id) + 1 when made.',
	ALGORITHM=INSTANT;

DROP TABLE web_federation_seq;
