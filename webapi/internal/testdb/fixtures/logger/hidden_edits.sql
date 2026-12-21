-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Edits the server hid (edit_hide), over the "sample" fixture: TDLib
-- reports them with edit_date 0, which the daemon keeps, recording the
-- content each one replaced as a version stamped 0. Group message 2
-- had two such edits, logged at 14:20 and 14:30; private message 3
-- one, at 15:00. Both still have edit_date 0.

INSERT INTO telegram_group_message_edits (group_message_id, content_type, text, edit_date,
	created_at) VALUES
	(2, 'text', 'first words', 0, '2026-11-17 14:20:00'),
	(2, 'text', 'second words', 0, '2026-11-17 14:30:00');

INSERT INTO telegram_private_message_edits (private_message_id, content_type, text,
	edit_date, created_at) VALUES
	(3, 'text', 'meeting at 7pm', 0, '2026-11-17 15:00:00');
