-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Dropping the allowlist un-exposes everything, which is the safe direction.
DROP TABLE IF EXISTS telegram_public_groups;
