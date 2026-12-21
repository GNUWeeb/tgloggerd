-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Drops the communities and their chat lists; the photos'
-- telegram_files rows stay.
DROP TABLE telegram_community_chats;
DROP TABLE telegram_communities;
