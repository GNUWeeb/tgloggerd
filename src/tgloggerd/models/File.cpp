// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Ammar Faizi <ammarfaizi2@gnuweeb.org>
 */
#include <tgloggerd/DB.hpp>
#include <tgloggerd/FileIds.hpp>

#include <algorithm>
#include <string>
#include <optional>
#include <unordered_map>
#include <vector>
#include <cstdint>

namespace tgloggerd {

/*
 * The rows a file may already be: the one holding its bytes (sha256), the
 * one recorded under its remote id (tg_file_id) and the one recorded under
 * its unique id (tg_unique_id). Any of them may be missing, and two or all
 * three may be the same row.
 */
namespace {
struct FileCandidates {
	std::optional<uint64_t> by_sha256;
	std::optional<uint64_t> by_file_id;
	std::optional<uint64_t> by_unique_id;
	/* The unique-id row's own remote id and size (0: unknown). */
	std::string unique_row_file_id;
	uint64_t unique_row_size = 0;
	/* Candidates whose bytes were never seen (sha256 IS NULL). */
	std::vector<uint64_t> meta_only;
};

FileCandidates find_file_candidates(mysql::Transaction &tx,
				    const mysql::Param &sha256_hex,
				    const std::string &tg_file_id,
				    const mysql::Param &tg_unique_id)
{
	/* A NULL parameter matches nothing, so an unknown sha256 or unique
	 * id simply drops out of the lookup. */
	auto rows = tx.query(
		"SELECT id, sha256 = UNHEX(?), tg_file_id = ?,"
		" tg_unique_id = ?, sha256 IS NULL, tg_file_id, file_size"
		" FROM telegram_files"
		" WHERE sha256 = UNHEX(?) OR tg_file_id = ? OR tg_unique_id = ?",
		{ sha256_hex, tg_file_id, tg_unique_id,
		  sha256_hex, tg_file_id, tg_unique_id });

	auto is_true = [](const std::optional<std::string> &v) {
		return v.has_value() && *v == "1";
	};
	FileCandidates c;
	for (const auto &r : rows) {
		if (!r[0].has_value())
			continue;
		uint64_t id = (uint64_t)std::stoull(*r[0]);
		if (is_true(r[1]))
			c.by_sha256 = id;
		if (is_true(r[2]))
			c.by_file_id = id;
		if (is_true(r[3])) {
			c.by_unique_id = id;
			c.unique_row_file_id = r[5].value_or("");
			c.unique_row_size = r[6].has_value()
				? (uint64_t)std::stoull(*r[6]) : 0;
		}
		if (is_true(r[4]))
			c.meta_only.push_back(id);
	}
	return c;
}

/*
 * Drop the unique-id candidate unless it is the file @f: it is when it is
 * also the row with these bytes or with this remote id, or when
 * uniqueMatchHolds() says so. TDLib has handed over file objects carrying
 * another file's unique id, and matching by it alone stored or linked one
 * file under another's row.
 *
 * Returns the unique id to write: none when the file's two ids name
 * different documents, or when a row of another file holds it (the column
 * is UNIQUE).
 */
mysql::Param settle_unique_candidate(FileCandidates &c, const models::File &f,
				     uint64_t size)
{
	mysql::Param uid = std::monostate{};
	if (!f.tg_unique_id.empty() &&
	    !fileIdsDisagree(f.tg_file_id, f.tg_unique_id))
		uid = f.tg_unique_id;
	if (!c.by_unique_id)
		return uid;
	const uint64_t u = *c.by_unique_id;
	if (c.by_sha256 == u || c.by_file_id == u ||
	    uniqueMatchHolds(f.tg_file_id, f.tg_unique_id, size,
			     remoteDocId(c.unique_row_file_id),
			     c.unique_row_size))
		return uid;
	c.by_unique_id.reset();
	c.meta_only.erase(std::remove(c.meta_only.begin(), c.meta_only.end(),
				      u), c.meta_only.end());
	return std::monostate{};
}
} /* namespace */

uint64_t DB::upsertFile(const models::File &f, std::string *row_ext,
			    std::string *row_sha256)
{
	/*
	 * De-duplicate by content: the SHA-256 is stored as BINARY(32), so
	 * bind the hex digest and let the server decode it with UNHEX().
	 *
	 * The file may already have a row three ways, and they can be three
	 * different rows: same bytes (sha256), same remote id (tg_file_id),
	 * or same unique id (tg_unique_id) -- the last one typically a row
	 * recorded metadata-only (upsertFileMeta) that is now downloaded.
	 * A single INSERT ... ON DUPLICATE KEY UPDATE would update whichever
	 * row InnoDB meets first and then fail on another unique key while
	 * filling in sha256 or tg_unique_id. So look the candidates up first
	 * and update the right one:
	 *
	 *  - the row holding the same bytes wins (content dedup, as before);
	 *    a metadata-only candidate is pointed at it through alias_of,
	 *    so what was linked to it becomes servable too;
	 *  - else the row with the same unique id, else the one with the
	 *    same remote id, takes the bytes: sha256 and file_ext are filled
	 *    in and on_disk is raised;
	 *  - else a new row is inserted.
	 *
	 * The row with the same unique id counts only if it is the same
	 * document (settle_unique_candidate); else these bytes go to the
	 * row with the same remote id or a new one, without the unique id.
	 *
	 * A concurrent writer can record the same file between the lookup
	 * and the INSERT: another file-pool worker storing the same bytes,
	 * the same message reprocessed by real time and the backfiller, or
	 * upsertFileMeta recording the file metadata-only for another
	 * message. The INSERT then hits a unique key. It must not update the
	 * row it hits in place (ON DUPLICATE KEY UPDATE did, and left a
	 * metadata-only row marked stored without its sha256, and these
	 * bytes' blob without a row): the transaction is run again instead,
	 * and its fresh lookup finds that row and takes the path above,
	 * which fills in the sha256, or points the row at the one holding
	 * these bytes. The UPDATE retries the same way when filling in the
	 * sha256 meets a third row that has just taken these bytes.
	 */
	mysql::Param ext = std::monostate{};
	if (f.file_ext.has_value())
		ext = *f.file_ext;
	mysql::Param uid = std::monostate{};
	if (!f.tg_unique_id.empty())
		uid = f.tg_unique_id;
	mysql::Param hex = f.sha256_hex;
	const int64_t on_disk = f.on_disk ? 1 : 0;

	uint64_t id = 0;
	auto attempt = [&](mysql::Transaction &tx) {
		FileCandidates c = find_file_candidates(tx, hex, f.tg_file_id,
							uid);
		const std::optional<uint64_t> uid_row = c.by_unique_id;
		const mysql::Param set_uid =
			settle_unique_candidate(c, f, f.file_size);
		std::optional<uint64_t> target = c.by_sha256;
		if (!target)
			target = c.by_unique_id;
		if (!target)
			target = c.by_file_id;

		if (!target) {
			if (upsert_file_race_hook_)
				upsert_file_race_hook_();
			id = tx.insert(
				"INSERT INTO telegram_files (tg_file_id,"
				" tg_unique_id, file_type, file_size, sha256,"
				" file_ext, orig_file_name, on_disk)"
				" VALUES (?, ?, ?, ?, UNHEX(?), ?, ?, ?)",
				{
					f.tg_file_id,
					uid_row ? mysql::Param(std::monostate{})
						: set_uid,
					f.file_type,
					(int64_t)f.file_size,
					hex,
					ext,
					f.orig_file_name,
					on_disk,
				});
			return;
		}

		id = *target;
		/*
		 * Fill in what the target lacks. sha256 is free to take when
		 * no row holds these bytes (else that row is the target and
		 * COALESCE keeps its value); the unique id only when no other
		 * row holds it, or the UNIQUE key would reject the update.
		 */
		mysql::Param fill_uid = set_uid;
		if (uid_row && *uid_row != id)
			fill_uid = std::monostate{};
		/*
		 * A row that holds other bytes keeps them: it is not marked
		 * stored, nor renamed, for these. The assignments run left to
		 * right, so on_disk and file_ext test sha256 before it is
		 * filled in.
		 */
		tx.execute(
			"UPDATE telegram_files SET"
			" hit_count = hit_count + 1,"
			" on_disk = on_disk OR (? AND (sha256 IS NULL OR"
			" sha256 = UNHEX(?))),"
			" file_ext = IF(sha256 IS NULL OR sha256 = UNHEX(?),"
			" COALESCE(file_ext, ?), file_ext),"
			" sha256 = COALESCE(sha256, UNHEX(?)),"
			" tg_unique_id = COALESCE(tg_unique_id, ?),"
			" orig_file_name = IF(orig_file_name = '', ?, orig_file_name),"
			" accessed_at = NOW()"
			" WHERE id = ?",
			{ on_disk, hex, hex, ext, hex, fill_uid,
			  f.orig_file_name, (int64_t)id });

		/* The same file recorded metadata-only under another row:
		 * point it at the row with the bytes (one hop, see
		 * migration 000032). */
		for (uint64_t other : c.meta_only) {
			if (other == id)
				continue;
			tx.execute("UPDATE telegram_files SET alias_of = ?"
				   " WHERE id = ? AND alias_of IS NULL",
				   { (int64_t)id, (int64_t)other });
		}
	};
	/* Run again on a unique key a concurrent writer took (above). */
	for (int tries = 1;; tries++) {
		try {
			db_.transaction(attempt);
			break;
		} catch (const mysql::DuplicateKey &) {
			if (tries == 3)
				throw;
		}
	}
	if (row_ext || row_sha256) {
		auto rows = db_.query("SELECT COALESCE(file_ext, ''),"
				      " COALESCE(LOWER(HEX(sha256)), '')"
				      " FROM telegram_files WHERE id = ?",
				      { (int64_t)id });
		if (row_ext)
			*row_ext = rows.empty() ? std::string()
						: rows[0][0].value_or("");
		if (row_sha256)
			*row_sha256 = rows.empty() ? std::string()
						   : rows[0][1].value_or("");
	}
	return id;
}

models::KnownFile DB::upsertFileMeta(const models::File &f)
{
	mysql::Param ext = std::monostate{};
	if (f.file_ext.has_value())
		ext = *f.file_ext;
	mysql::Param uid = std::monostate{};
	if (!f.tg_unique_id.empty())
		uid = f.tg_unique_id;
	const mysql::Param no_sha = std::monostate{};

	models::KnownFile out;
	db_.transaction([&](mysql::Transaction &tx) {
		/*
		 * The unique id is the dedup key here (there are no bytes to
		 * hash), the remote id a fallback for rows written before it
		 * was recorded. See upsertFile for why the candidates are
		 * looked up before writing. The row with the same unique id
		 * counts only if it is the same document
		 * (settle_unique_candidate).
		 */
		FileCandidates c = find_file_candidates(tx, no_sha,
							f.tg_file_id, uid);
		const std::optional<uint64_t> uid_row = c.by_unique_id;
		const mysql::Param set_uid =
			settle_unique_candidate(c, f, f.file_size);
		std::optional<uint64_t> target = c.by_unique_id;
		if (!target)
			target = c.by_file_id;

		if (!target) {
			/* ON DUPLICATE KEY UPDATE: a concurrent writer may
			 * have recorded the same file since the lookup. */
			out.id = tx.insert(
				"INSERT INTO telegram_files (tg_file_id,"
				" tg_unique_id, file_type, file_size, sha256,"
				" file_ext, orig_file_name, on_disk)"
				" VALUES (?, ?, ?, ?, NULL, ?, ?, 0) AS new"
				" ON DUPLICATE KEY UPDATE"
				" id = LAST_INSERT_ID(id),"
				" hit_count = hit_count + 1,"
				" orig_file_name = IF(telegram_files.orig_file_name = '',"
				" new.orig_file_name, telegram_files.orig_file_name),"
				" accessed_at = NOW()",
				{
					f.tg_file_id,
					uid_row ? mysql::Param(std::monostate{})
						: set_uid,
					f.file_type,
					(int64_t)f.file_size,
					ext,
					f.orig_file_name,
				});
		} else {
			out.id = *target;
			mysql::Param fill_uid = set_uid;
			if (uid_row && *uid_row != out.id)
				fill_uid = std::monostate{};
			tx.execute(
				"UPDATE telegram_files SET"
				" hit_count = hit_count + 1,"
				" tg_unique_id = COALESCE(tg_unique_id, ?),"
				/* The blob of a row with bytes is named
				 * <sha256>[.file_ext] (blobPath): its
				 * extension is fixed once they are stored. */
				" file_ext = IF(sha256 IS NULL,"
				" COALESCE(file_ext, ?), file_ext),"
				" orig_file_name = IF(orig_file_name = '', ?, orig_file_name),"
				/* Seen again: in use, keep it from eviction. */
				" accessed_at = NOW()"
				" WHERE id = ?",
				{ fill_uid, ext, f.orig_file_name,
				  (int64_t)out.id });
		}

		/* The row may be a stored one: tell the index which. */
		auto rows = tx.query("SELECT sha256 IS NULL FROM telegram_files"
				     " WHERE id = ?", { (int64_t)out.id });
		out.meta_only = rows.empty() || !rows[0][0].has_value() ||
				*rows[0][0] != "0";
	});
	return out;
}

std::unordered_map<std::string, models::KnownFile> DB::loadFileIndex(void)
{
	/* Follow alias_of (one hop, see migration 000032): a metadata-only
	 * row whose bytes turned out to be another row's maps to that row,
	 * so its remote id does not look metadata-only after a restart. */
	auto rows = db_.query(
		"SELECT f.tg_file_id, COALESCE(a.id, f.id),"
		" IF(a.id IS NULL, f.sha256, a.sha256) IS NULL"
		" FROM telegram_files f"
		" LEFT JOIN telegram_files a ON a.id = f.alias_of");

	std::unordered_map<std::string, models::KnownFile> out;
	out.reserve(rows.size());
	for (const auto &r : rows) {
		if (!r[0].has_value() || !r[1].has_value())
			continue;
		models::KnownFile k;
		k.id = (uint64_t)std::stoull(*r[1]);
		k.meta_only = r[2].has_value() && *r[2] == "1";
		out.emplace(*r[0], k);
	}
	return out;
}

std::unordered_map<std::string, models::KnownFile>
DB::loadUniqueIndex(void)
{
	/* Follow alias_of (one hop, see migration 000032): the leftover
	 * metadata-only row keeps the unique id, the target has the bytes. */
	auto rows = db_.query(
		"SELECT f.tg_unique_id, COALESCE(a.id, f.id),"
		" IF(a.id IS NULL, f.sha256, a.sha256) IS NULL,"
		" f.tg_file_id, f.file_size"
		" FROM telegram_files f"
		" LEFT JOIN telegram_files a ON a.id = f.alias_of"
		" WHERE f.tg_unique_id IS NOT NULL");

	std::unordered_map<std::string, models::KnownFile> out;
	out.reserve(rows.size());
	for (const auto &r : rows) {
		if (!r[0].has_value() || !r[1].has_value())
			continue;
		models::KnownFile k;
		k.id = (uint64_t)std::stoull(*r[1]);
		k.meta_only = r[2].has_value() && *r[2] == "1";
		if (r[3].has_value())
			k.doc_id = remoteDocId(*r[3]);
		if (r[4].has_value())
			k.file_size = (uint64_t)std::stoull(*r[4]);
		out.emplace(*r[0], k);
	}
	return out;
}

} /* namespace tgloggerd */
