-- SPDX-License-Identifier: GPL-2.0-or-later
--
-- Integrity checks of the logger's database: the invariants the code
-- relies on but no constraint enforces. Run by scripts/integrity-check.sh,
-- which records the values and reports what changed since the last run.
--
-- Read-only: every statement is a SELECT, in one read-only transaction
-- with a consistent snapshot, so the counts agree with each other. It
-- needs only SELECT on the logger's schema. Each statement is capped
-- by max_execution_time; a statement that runs over fails the run
-- instead of running on.
--
-- Output: two columns, a check's name and its value. Every value counts
-- violations: 0 is clean. A few counters are not 0 for data written
-- before a fix; what matters is a change. After each check's rows,
-- a row "=ms" gives the time the check took.
--
-- The FORCE INDEX hints keep the plans that were measured on a full
-- archive; an index that no longer exists makes the statement fail, so
-- a schema change cannot quietly turn a check into a table scan.

SET SESSION max_execution_time = 120000;
SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ;
START TRANSACTION READ ONLY, WITH CONSISTENT SNAPSHOT;

-- Foreign keys are only as good as foreign_key_checks: a session that
-- turns it off can leave dangling references behind.
SET @t := SYSDATE(6);
SELECT 'fk_checks_off', 1 - @@GLOBAL.foreign_key_checks;
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- A message's main file exists.
SET @t := SYSDATE(6);
SELECT /*+ SET_VAR(optimizer_switch = 'use_index_extensions=on') */
       'msg_file_dangling.group', COUNT(*)
FROM telegram_group_messages AS m FORCE INDEX (fk_group_messages_file)
WHERE m.file_id IS NOT NULL
  AND NOT EXISTS (SELECT /*+ NO_SEMIJOIN() */ 1
                  FROM telegram_files AS f FORCE INDEX (fk_files_alias_of)
                  WHERE f.alias_of IS NULL AND f.id = m.file_id)
  AND NOT EXISTS (SELECT /*+ NO_SEMIJOIN() */ 1
                  FROM telegram_files AS f2
                  WHERE f2.id = m.file_id)
UNION ALL
SELECT 'msg_file_dangling.private', COUNT(*)
FROM telegram_private_messages AS m FORCE INDEX (fk_private_messages_file)
WHERE m.file_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = m.file_id);
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- A telegram_message_files row has exactly one owner, and the owner and
-- the file exist. No constraint can say this (the owner columns carry
-- foreign key actions, which a CHECK may not use).
SET @t := SYSDATE(6);
SELECT /*+ NO_MERGE(x) SET_VAR(optimizer_switch = 'use_index_extensions=on') */
       'message_files.two_owners', COALESCE(SUM(x.two_owners), 0)
FROM (SELECT mf.private_message_id IS NOT NULL AS two_owners
      FROM telegram_message_files AS mf FORCE INDEX (uq_message_files_group)
      WHERE mf.group_message_id IS NOT NULL) AS x
UNION ALL
SELECT 'message_files.group_message_missing',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_group_messages AS g
                                       FORCE INDEX (idx_group_messages_deleted_at)
                                WHERE g.deleted_at IS NULL
                                  AND g.id = mf.group_message_id)
                    AND NOT EXISTS (SELECT 1 FROM telegram_group_messages AS g2
                                    WHERE g2.id = mf.group_message_id)), 0)
FROM telegram_message_files AS mf FORCE INDEX (uq_message_files_group)
WHERE mf.group_message_id IS NOT NULL
UNION ALL
SELECT 'message_files.group_file_missing',
       COALESCE(SUM(mf.file_id IS NOT NULL
                    AND NOT EXISTS (SELECT 1 FROM telegram_files AS f
                                           FORCE INDEX (fk_files_alias_of)
                                    WHERE f.alias_of IS NULL AND f.id = mf.file_id)
                    AND NOT EXISTS (SELECT 1 FROM telegram_files AS f2
                                    WHERE f2.id = mf.file_id)), 0)
FROM telegram_message_files AS mf FORCE INDEX (uq_message_files_group)
WHERE mf.group_message_id IS NOT NULL
UNION ALL
SELECT 'message_files.private_message_missing', COALESCE(SUM(p.id IS NULL), 0)
FROM telegram_message_files AS mf FORCE INDEX (uq_message_files_private)
LEFT JOIN telegram_private_messages AS p ON p.id = mf.private_message_id
WHERE mf.private_message_id IS NOT NULL
UNION ALL
SELECT 'message_files.private_file_missing',
       COALESCE(SUM(mf.file_id IS NOT NULL AND f.id IS NULL), 0)
FROM telegram_message_files AS mf FORCE INDEX (uq_message_files_private)
LEFT JOIN telegram_files AS f ON f.id = mf.file_id
WHERE mf.private_message_id IS NOT NULL
UNION ALL
SELECT 'message_files.no_owner', COUNT(*)
FROM telegram_message_files AS mf FORCE INDEX (uq_message_files_group)
WHERE mf.group_message_id IS NULL
  AND mf.private_message_id IS NULL;
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- alias_of is one hop to a row that holds the bytes, and an alias holds
-- none of its own: readers follow exactly one hop.
SET @t := SYSDATE(6);
SELECT COALESCE(SUM(t.id IS NULL), 0),
       COALESCE(SUM(f.alias_of <=> f.id), 0),
       COALESCE(SUM(t.alias_of IS NOT NULL), 0),
       COALESCE(SUM(t.id IS NOT NULL AND t.sha256 IS NULL), 0),
       COALESCE(SUM(f.sha256 IS NOT NULL), 0)
FROM telegram_files AS f FORCE INDEX (fk_files_alias_of)
LEFT JOIN telegram_files AS t ON t.id = f.alias_of
WHERE f.alias_of IS NOT NULL
INTO @v1, @v2, @v3, @v4, @v5;
SELECT 'alias.target_missing', CAST(@v1 AS SIGNED)
UNION ALL SELECT 'alias.self', CAST(@v2 AS SIGNED)
UNION ALL SELECT 'alias.target_is_alias', CAST(@v3 AS SIGNED)
UNION ALL SELECT 'alias.target_without_bytes', CAST(@v4 AS SIGNED)
UNION ALL SELECT 'alias.with_own_bytes', CAST(@v5 AS SIGNED);
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- A still generated from a stored video carries the "generated:" marker
-- exactly when it links to its video, which exists and is a video.
SET @t := SYSDATE(6);
SELECT COALESCE(SUM(f.tg_file_id NOT LIKE 'generated:%'), 0),
       COALESCE(SUM(v.id IS NULL), 0),
       COALESCE(SUM(f.generated_from_file_id <=> f.id), 0),
       COALESCE(SUM(f.file_type <> 'thumbnail'), 0),
       COALESCE(SUM(f.tg_unique_id IS NOT NULL), 0),
       COALESCE(SUM(v.tg_file_id LIKE 'generated:%'), 0),
       COALESCE(SUM(v.file_type NOT IN ('video', 'animation', 'video_note',
                                         'sticker')), 0)
FROM telegram_files AS f FORCE INDEX (idx_files_generated_from)
LEFT JOIN telegram_files AS v ON v.id = f.generated_from_file_id
WHERE f.generated_from_file_id IS NOT NULL
INTO @v1, @v2, @v3, @v4, @v5, @v6, @v7;
SELECT COALESCE(SUM(f.generated_from_file_id IS NULL), 0)
FROM telegram_files AS f FORCE INDEX (uq_files_tg_file_id)
WHERE f.tg_file_id LIKE 'generated:%'
INTO @v8;
SELECT 'stills.link_without_marker', CAST(@v1 AS SIGNED)
UNION ALL SELECT 'stills.video_missing', CAST(@v2 AS SIGNED)
UNION ALL SELECT 'stills.self_link', CAST(@v3 AS SIGNED)
UNION ALL SELECT 'stills.not_thumbnail', CAST(@v4 AS SIGNED)
UNION ALL SELECT 'stills.has_unique_id', CAST(@v5 AS SIGNED)
UNION ALL SELECT 'stills.video_is_still', CAST(@v6 AS SIGNED)
UNION ALL SELECT 'stills.video_not_video', CAST(@v7 AS SIGNED)
UNION ALL SELECT 'stills.marker_without_link', CAST(@v8 AS SIGNED);
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- The other references to telegram_files exist.
SET @t := SYSDATE(6);
SELECT /*+ SET_VAR(optimizer_switch = 'use_index_extensions=on') */
       'file_ref_dangling.group_message_edits',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f FORCE INDEX (fk_files_alias_of)
                                WHERE f.alias_of IS NULL AND f.id = c.file_id)
                    AND NOT EXISTS (SELECT 1 FROM telegram_files AS f2 WHERE f2.id = c.file_id)), 0)
FROM telegram_group_message_edits AS c FORCE INDEX (fk_group_message_edits_file)
WHERE c.file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.private_message_edits',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.file_id)), 0)
FROM telegram_private_message_edits AS c FORCE INDEX (fk_private_message_edits_file)
WHERE c.file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.link_previews',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f FORCE INDEX (fk_files_alias_of)
                                WHERE f.alias_of IS NULL AND f.id = c.photo_file_id)
                    AND NOT EXISTS (SELECT 1 FROM telegram_files AS f2 WHERE f2.id = c.photo_file_id)), 0)
FROM telegram_link_previews AS c FORCE INDEX (idx_link_previews_photo)
WHERE c.photo_file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.users_photo',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.profile_photo_file_id)), 0)
FROM telegram_users AS c FORCE INDEX (idx_users_profile_photo_file_id)
WHERE c.profile_photo_file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.groups_photo',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.photo_file_id)), 0)
FROM telegram_groups AS c FORCE INDEX (idx_groups_photo_file_id)
WHERE c.photo_file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.user_hist_photo',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.file_id)), 0)
FROM telegram_user_hist_profile_photo AS c FORCE INDEX (fk_user_hist_profile_photo_file)
WHERE c.file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.user_hist_photo_video',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.video_file_id)), 0)
FROM telegram_user_hist_profile_photo AS c FORCE INDEX (idx_user_hist_profile_photo_video)
WHERE c.video_file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.group_hist_photo',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.file_id)), 0)
FROM telegram_group_hist_photo AS c FORCE INDEX (fk_group_hist_photo_file)
WHERE c.file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.group_hist_photo_video',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.video_file_id)), 0)
FROM telegram_group_hist_photo AS c FORCE INDEX (idx_group_hist_photo_video)
WHERE c.video_file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.custom_emoji',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.file_id)), 0)
FROM telegram_custom_emoji AS c FORCE INDEX (idx_custom_emoji_file)
WHERE c.file_id IS NOT NULL
UNION ALL
SELECT 'file_ref_dangling.message_effects',
       COALESCE(SUM(c.static_icon_file_id IS NOT NULL
                    AND NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.static_icon_file_id))
                + SUM(c.select_animation_file_id IS NOT NULL
                      AND NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.select_animation_file_id))
                + SUM(c.effect_animation_file_id IS NOT NULL
                      AND NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.effect_animation_file_id))
                + SUM(c.sticker_file_id IS NOT NULL
                      AND NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.sticker_file_id)), 0)
FROM telegram_message_effects AS c
UNION ALL
SELECT 'file_ref_dangling.communities_photo',
       COALESCE(SUM(NOT EXISTS (SELECT 1 FROM telegram_files AS f WHERE f.id = c.photo_file_id)), 0)
FROM telegram_communities AS c FORCE INDEX (idx_community_photo)
WHERE c.photo_file_id IS NOT NULL;
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- A live video note has its main file.
SET @t := SYSDATE(6);
SELECT 'video_note_without_file.group',
       COALESCE(SUM(m.deleted_at IS NULL AND m.file_id IS NULL), 0)
FROM telegram_group_messages AS m FORCE INDEX (idx_group_messages_ctype_date)
WHERE m.content_type = 'video_note'
UNION ALL
SELECT 'video_note_without_file.private',
       COALESCE(SUM(m.deleted_at IS NULL AND m.file_id IS NULL), 0)
FROM telegram_private_messages AS m FORCE INDEX (idx_private_messages_ctype_date)
WHERE m.content_type = 'video_note';
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- A user's msg_count equals the number of messages they sent (group
-- and private); a group's equals its number of messages. A counter
-- that was bumped just after its row was committed is off by one for
-- a moment: a change of one that is gone at the next run was that.
SET @t := SYSDATE(6);
WITH gs AS (
  SELECT sender_user_id AS uid, COUNT(*) AS n
  FROM telegram_group_messages FORCE INDEX (idx_group_messages_sender_user_id)
  WHERE sender_user_id IS NOT NULL GROUP BY sender_user_id
), ps AS (
  SELECT sender_id AS uid, COUNT(*) AS n
  FROM telegram_private_messages FORCE INDEX (idx_private_messages_sender_id)
  WHERE sender_id IS NOT NULL GROUP BY sender_id
)
SELECT 'msg_count_off.users',
       COALESCE(SUM(CAST(u.msg_count AS SIGNED)
                    <> IFNULL(gs.n, 0) + IFNULL(ps.n, 0)), 0)
FROM telegram_users AS u FORCE INDEX (idx_users_msg_count)
LEFT JOIN gs ON gs.uid = u.id
LEFT JOIN ps ON ps.uid = u.id;
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

SET @t := SYSDATE(6);
WITH c AS (
  SELECT chat_id, COUNT(*) AS n
  FROM telegram_group_messages FORCE INDEX (uq_group_messages_chat_msg)
  GROUP BY chat_id
)
SELECT 'msg_count_off.groups',
       COALESCE(SUM(CAST(g.msg_count AS SIGNED) <> IFNULL(c.n, 0)), 0)
FROM telegram_groups AS g
LEFT JOIN c ON c.chat_id = g.id;
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- At most one photo-history row per (owner, file). Rows from before
-- that rule leave a fixed surplus; a new duplicate raises it.
SET @t := SYSDATE(6);
SELECT 'photo_history_surplus.users', COALESCE(SUM(n - 1), 0)
FROM (SELECT COUNT(*) AS n
      FROM telegram_user_hist_profile_photo
      WHERE file_id IS NOT NULL
      GROUP BY user_id, file_id
      HAVING COUNT(*) > 1) AS p
UNION ALL
SELECT 'photo_history_surplus.groups', COALESCE(SUM(n - 1), 0)
FROM (SELECT COUNT(*) AS n
      FROM telegram_group_hist_photo
      WHERE file_id IS NOT NULL
      GROUP BY group_id, file_id
      HAVING COUNT(*) > 1) AS p;
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- A username history records a change of case only when the case
-- really changed: rows that flip back and forth between spellings that
-- differ only in case come from a comparison that ignored case.
SET @t := SYSDATE(6);
SELECT 'username_case_flips.users', COALESCE(SUM(sw), 0)
FROM (SELECT CAST(username AS BINARY)
               <> CAST(LAG(username) OVER w AS BINARY) AS sw
      FROM telegram_user_hist_usernames_events
      WINDOW w AS (PARTITION BY user_id, username ORDER BY id)) AS h
UNION ALL
SELECT 'username_case_flips.groups', COALESCE(SUM(sw), 0)
FROM (SELECT CAST(username AS BINARY)
               <> CAST(LAG(username) OVER w AS BINARY) AS sw
      FROM telegram_group_hist_usernames_events
      WINDOW w AS (PARTITION BY group_id, username ORDER BY id)) AS h;
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

-- Stored message ids are Telegram's server ids, which are positive
-- 32-bit numbers; TDLib's own ids (the server id shifted left by 20
-- bits, or a local id) are larger.
SET @t := SYSDATE(6);
SELECT 'message_id_not_server.group',
       COALESCE(SUM(message_id <= 0 OR message_id > 2147483647), 0)
FROM telegram_group_messages FORCE INDEX (uq_group_messages_chat_msg)
UNION ALL
SELECT 'message_id_not_server.private',
       COALESCE(SUM(message_id <= 0 OR message_id > 2147483647), 0)
FROM telegram_private_messages FORCE INDEX (uq_private_messages_chat_msg);
SELECT '=ms', TIMESTAMPDIFF(MICROSECOND, @t, SYSDATE(6)) DIV 1000;

COMMIT;
