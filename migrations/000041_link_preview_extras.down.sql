-- SPDX-License-Identifier: GPL-2.0-or-later
ALTER TABLE telegram_link_previews
	DROP COLUMN skip_confirmation,
	DROP COLUMN show_media_above_description,
	DROP COLUMN description_entities;
