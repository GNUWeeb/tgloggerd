-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Dummy senders whose stored first and last name may be the logging
-- account's address-book label (migration 000033), in an exposed group,
-- for the tests that no viewer short of full access is shown one.
-- Loaded after "sample". Invented; nothing here comes from a real
-- archive.
--
-- Every label contains "SecretLabel", so a test can look for it in a
-- whole answer.
--
-- Ids:
--   users      9299000601 first seen as a contact: own_name_known = 0,
--                         first/last are the label; has a username
--              9299000602 not reported since 000033: is_contact NULL,
--                         first/last written by the old code (the
--                         label); no username
--              9299000603 not a contact: its own name
--              9299000604 a contact whose own name is known; the
--                         label only in contact_first/last_name
--   group      -1001000000600 Contact Lab, exposed
--   files      869601
--   messages   group rows 9601 - 9605, message id (960000 + n) << 20
--   9602 replies to 9601; 9603 is forwarded from 9602; 9604 is a
--   photo; 9605 replies to 9602.

INSERT INTO telegram_files (id, tg_file_id, tg_unique_id, file_type, file_size, on_disk,
	sha256, file_ext, orig_file_name, created_at, accessed_at) VALUES
	(869601, 'contacts-fixture-869601', 'contacts-u-869601', 'photo', 1000, 1,
	 UNHEX(SHA2('contacts photo 869601', 256)), 'jpg', '', '2026-11-16 10:00:00',
	 '2026-11-16 10:00:00');

INSERT INTO telegram_users (id, first_name, last_name, is_contact, contact_first_name,
	contact_last_name, own_name_known, type, msg_count, created_at, updated_at) VALUES
	(9299000601, 'SecretLabelA', 'Mom', 1, 'SecretLabelA', 'Mom', 0, 'regular', 2,
	 '2025-01-01 00:00:00', '2026-11-17 10:00:00'),
	(9299000602, 'SecretLabelB', 'Boss', NULL, NULL, NULL, 1, 'regular', 2,
	 '2025-01-01 00:00:00', '2026-11-17 10:00:00'),
	(9299000603, 'Citra', 'Own', 0, NULL, NULL, 1, 'regular', 1,
	 '2025-01-01 00:00:00', '2026-11-17 10:00:00'),
	(9299000604, 'Dian', 'Own', 1, 'SecretLabelD', 'Ex', 1, 'regular', 1,
	 '2025-01-01 00:00:00', '2026-11-17 10:00:00');

INSERT INTO telegram_user_usernames (user_id, username, kind, position) VALUES
	(9299000601, 'alpha_public', 'active', 0);

INSERT INTO telegram_groups (id, type, title, description, msg_count, created_at, updated_at)
	VALUES (-1001000000600, 'supergroup', 'Contact Lab', 'An exposed group.', 5,
	 '2025-06-06 06:06:00', '2026-11-17 15:00:00');

INSERT INTO telegram_public_groups (group_id, note) VALUES (-1001000000600, 'tests');

INSERT INTO telegram_group_messages (id, chat_id, message_id, sender_user_id, date,
	content_type, text, file_id, reply_to_chat_id, reply_to_msg_id, reply_to_id) VALUES
	(9601, -1001000000600, 960001 << 20, 9299000601, 1794931200 - 500, 'text',
	 'alpha says hi', NULL, NULL, NULL, NULL),
	(9602, -1001000000600, 960002 << 20, 9299000602, 1794931200 - 400, 'text',
	 'beta answers', NULL, -1001000000600, 960001 << 20, 9601),
	(9603, -1001000000600, 960003 << 20, 9299000603, 1794931200 - 300, 'text',
	 'citra forwards', NULL, NULL, NULL, NULL),
	(9604, -1001000000600, 960004 << 20, 9299000604, 1794931200 - 200, 'photo',
	 NULL, 869601, NULL, NULL, NULL),
	(9605, -1001000000600, 960005 << 20, 9299000603, 1794931200 - 100, 'text',
	 'citra replies to beta', NULL, -1001000000600, 960002 << 20, 9602);

UPDATE telegram_group_messages SET is_forwarded = 1 WHERE id = 9603;
INSERT INTO telegram_group_message_fwd_info (group_message_id, origin_type,
	origin_sender_user_id) VALUES (9603, 'user', 9299000602);
