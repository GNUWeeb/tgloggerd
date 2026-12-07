// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * file_ext_db_test -- a stored file's row and its blob agree on the
 * extension: the blob is <sha256>[.file_ext], so a row whose file_ext
 * changes after its bytes are stored names a blob that is not there.
 * Against a MySQL with every migration applied. It writes rows under
 * remote ids no real file has and deletes them after; run it only
 * against a throwaway database:
 *
 *   TGL_TEST_MYSQL_HOST=127.0.0.1 TGL_TEST_MYSQL_PORT=3306
 *   TGL_TEST_MYSQL_USER=root TGL_TEST_MYSQL_PASSWORD=...
 *   TGL_TEST_MYSQL_DB=tgloggerd build/file_ext_db_test
 *
 * Without TGL_TEST_MYSQL_HOST it does nothing and exits 77 (skipped).
 */
#include <tgloggerd/BlobPublish.hpp>
#include <tgloggerd/DB.hpp>
#include <tgloggerd/StoragePath.hpp>

#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <optional>
#include <string>

using namespace tgloggerd;

static int g_failures;

#define CHECK(cond, what)                                                     \
	do {                                                                  \
		if (!(cond)) {                                                \
			printf("  FAIL: %s\n", (what));                       \
			g_failures++;                                         \
		} else {                                                      \
			printf("  ok:   %s\n", (what));                       \
		}                                                             \
	} while (0)

static const char *kPrefix = "file_ext_db_test:";

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

static void cleanup(mysql::Database &raw)
{
	raw.execute("DELETE FROM telegram_files WHERE tg_file_id LIKE ?",
		    { std::string(kPrefix) + "%" });
}

static models::File file(const std::string &name, const std::string &hex,
			 std::optional<std::string> ext)
{
	models::File f;
	f.tg_file_id = std::string(kPrefix) + name;
	f.tg_unique_id = std::string(kPrefix) + name + ":u";
	f.file_type = "sticker";
	f.file_size = 10;
	f.sha256_hex = hex;
	f.file_ext = std::move(ext);
	return f;
}

/* file_ext of row @id, "NULL" when it has none. */
static std::string extOf(mysql::Database &raw, uint64_t id)
{
	auto rows = raw.query("SELECT file_ext FROM telegram_files WHERE id = ?",
			      { (int64_t)id });
	if (rows.empty())
		return "(no row)";
	return rows[0][0].value_or("NULL");
}

int main()
{
	if (env("TGL_TEST_MYSQL_HOST").empty()) {
		printf("TGL_TEST_MYSQL_HOST unset: skipped\n");
		return 77;
	}
	mysql::Config cfg;
	cfg.host = env("TGL_TEST_MYSQL_HOST");
	cfg.port = (uint16_t)std::atoi(env("TGL_TEST_MYSQL_PORT", "3306").c_str());
	cfg.user = env("TGL_TEST_MYSQL_USER", "root");
	cfg.password = env("TGL_TEST_MYSQL_PASSWORD");
	cfg.database = env("TGL_TEST_MYSQL_DB", "tgloggerd");
	cfg.pool_size = 2;

	DB db(cfg);
	mysql::Database raw(cfg);
	cleanup(raw);

	const std::string h1(64, 'a');

	printf("metadata seen again after the bytes are stored:\n");
	{
		/* Stored from a local path without an extension. */
		uint64_t id = db.upsertFile(file("stored", h1, std::nullopt));
		CHECK(extOf(raw, id) == "NULL", "stored without an extension");
		/* The same file's metadata again, now with one. */
		models::File meta = file("stored", "", std::string("tgs"));
		meta.on_disk = false;
		models::KnownFile k = db.upsertFileMeta(meta);
		CHECK(k.id == id, "the metadata finds the stored row");
		CHECK(extOf(raw, id) == "NULL",
		      "a stored row keeps the extension its blob is named by");
	}

	printf("metadata before the bytes:\n");
	{
		models::File meta = file("meta", "", std::string("tgs"));
		meta.on_disk = false;
		models::KnownFile k = db.upsertFileMeta(meta);
		CHECK(extOf(raw, k.id) == "tgs",
		      "a row without bytes still takes the extension");
	}

	printf("bytes stored after the metadata:\n");
	{
		const std::string h2(64, 'b');
		models::File meta = file("late", "", std::string("tgs"));
		meta.on_disk = false;
		uint64_t mid = db.upsertFileMeta(meta).id;
		/* TDLib's local path had no extension. */
		std::string row_ext = "unset";
		uint64_t id = db.upsertFile(file("late", h2, std::nullopt),
					    &row_ext);
		CHECK(id == mid, "the bytes go to the metadata-only row");
		CHECK(row_ext == "tgs",
		      "the blob is to be named by the row's extension");
	}

	printf("the same bytes again under another extension:\n");
	{
		const std::string h3(64, 'c');
		uint64_t id = db.upsertFile(file("first", h3,
						 std::string("jpeg")));
		std::string row_ext;
		uint64_t again = db.upsertFile(file("second", h3,
						    std::string("jpg")),
					       &row_ext);
		CHECK(again == id, "the bytes find their row");
		CHECK(row_ext == "jpeg", "the row keeps its extension");
	}

	printf("renameBlob:\n");
	{
		namespace fs = std::filesystem;
		const fs::path dir = fs::temp_directory_path() /
				     "file_ext_db_test-store";
		fs::remove_all(dir);
		const std::string h(64, 'd');
		auto put = [&](const std::string &ext) {
			fs::path p = blobPath(dir.string(), h, ext);
			fs::create_directories(p.parent_path());
			std::ofstream(p) << "x";
		};
		auto has = [&](const std::string &ext) {
			return fs::exists(blobPath(dir.string(), h, ext));
		};
		std::error_code ec;

		put("");
		CHECK(renameBlob(dir.string(), h, "", "tgs", ec) && !ec,
		      "an extensionless blob is renamed");
		CHECK(has("tgs") && !has(""), "it is under the new name only");

		put("jpg");
		CHECK(renameBlob(dir.string(), h, "jpg", "tgs", ec) && !ec,
		      "a second copy when the name exists already");
		CHECK(has("tgs") && !has("jpg"), "the second copy is removed");

		CHECK(renameBlob(dir.string(), h, "png", "tgs", ec) && !ec,
		      "a copy moved away by another store is no error");
		CHECK(!renameBlob(dir.string(), h, "png", "webp", ec) && ec,
		      "no copy under either name is an error");
		fs::remove_all(dir);
	}

	printf("the same file recorded by another writer during a store:\n");
	{
		/*
		 * upsertFile finds no row, then, before its INSERT, another
		 * connection records the file metadata-only: the INSERT meets
		 * that row through the remote id's unique key.
		 */
		DB other(cfg);
		const std::string h3(64, '5');
		models::File meta = file("race", "", std::string("jpg"));
		meta.on_disk = false;
		uint64_t mid = 0;
		db.setUpsertFileRaceHook([&] {
			mid = other.upsertFileMeta(meta).id;
		});
		models::File stored = file("race", h3, std::string("jpg"));
		stored.on_disk = true;
		uint64_t id = db.upsertFile(stored);
		db.setUpsertFileRaceHook(nullptr);
		printf("  (metadata row %llu, stored as row %llu, ext %s)\n",
		       (unsigned long long)mid, (unsigned long long)id,
		       extOf(raw, id).c_str());
		CHECK(mid != 0 && id == mid, "the store lands on that row");
		auto r = raw.query("SELECT LOWER(HEX(sha256)), on_disk"
				   " FROM telegram_files WHERE id = ?",
				   { (int64_t)id });
		CHECK(!r.empty() && r[0][0].value_or("") == h3,
		      "the row holds the stored bytes' sha256");
		CHECK(!r.empty() && r[0][1].value_or("") == "1",
		      "and is stored");
		CHECK(extOf(raw, id) == "jpg", "with its extension");
	}

	printf("... while a third row holds the same bytes:\n");
	{
		/*
		 * Here filling in the sha256 would duplicate the third row's:
		 * the store must retry and find that row by its bytes.
		 */
		DB other(cfg);
		const std::string h4(64, '6');
		models::File meta = file("race2", "", std::string("jpg"));
		meta.on_disk = false;
		models::File twin = file("race2-twin", h4, std::string("jpg"));
		twin.on_disk = true;
		uint64_t mid = 0, tid = 0;
		db.setUpsertFileRaceHook([&] {
			if (mid)
				return; /* the retry: nothing races it */
			mid = other.upsertFileMeta(meta).id;
			tid = other.upsertFile(twin);
		});
		models::File stored = file("race2", h4, std::string("jpg"));
		stored.on_disk = true;
		uint64_t id = 0;
		bool threw = false;
		try {
			id = db.upsertFile(stored);
		} catch (const std::exception &e) {
			threw = true;
			printf("  (threw: %s)\n", e.what());
		}
		db.setUpsertFileRaceHook(nullptr);
		CHECK(!threw && tid != 0 && id == tid,
		      "the store lands on the row with the bytes");
		auto r = raw.query("SELECT IFNULL(alias_of, 0), sha256 IS NULL,"
				   " on_disk FROM telegram_files WHERE id = ?",
				   { (int64_t)mid });
		CHECK(!r.empty() && r[0][0].value_or("") == std::to_string(tid),
		      "the metadata-only row points at it");
		CHECK(!r.empty() && r[0][1].value_or("") == "1" &&
		      r[0][2].value_or("") == "0",
		      "and is not marked stored without bytes");
	}

	printf("other bytes for a row that holds bytes already:\n");
	{
		const std::string h7(64, '7'), h8(64, '8');
		models::File first = file("other", h7, std::string("png"));
		first.on_disk = true;
		uint64_t id = db.upsertFile(first);
		/* Evicted since. */
		raw.execute("UPDATE telegram_files SET on_disk = 0 WHERE id = ?",
			    { (int64_t)id });
		models::File again = file("other", h8, std::string("jpg"));
		again.on_disk = true;
		std::string ext, sha;
		uint64_t id2 = db.upsertFile(again, &ext, &sha);
		CHECK(id2 == id, "the row is found by its ids");
		CHECK(sha == h7 && ext == "png",
		      "it keeps its bytes and extension, and says so");
		auto r = raw.query("SELECT on_disk FROM telegram_files"
				   " WHERE id = ?", { (int64_t)id });
		CHECK(!r.empty() && r[0][0].value_or("") == "0",
		      "and is not marked stored for the other bytes");
	}

	printf("which id a row matched by:\n");
	{
		uint64_t id = db.upsertFile(file("match", std::string(64, '9'),
						 std::string("jpg")));
		const std::string fid = std::string(kPrefix) + "match";
		CHECK(db.fileIdMatch(id, fid, fid + ":u") == "both" &&
		      db.fileIdMatch(id, fid, "x") == "remote id" &&
		      db.fileIdMatch(id, "x", fid + ":u") == "unique id" &&
		      db.fileIdMatch(id, "x", "y") == "neither",
		      "remote id, unique id, both or neither");
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
