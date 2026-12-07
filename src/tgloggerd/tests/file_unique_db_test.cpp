// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * file_unique_db_test -- which telegram_files row a stored file
 * (DB::upsertFile) or a file recorded without its bytes
 * (DB::upsertFileMeta) goes to when a row with its unique id exists: only
 * the row of the same document. Against a MySQL with every migration
 * applied. It writes rows under ids no real file has and deletes them
 * after; run it only against a throwaway database:
 *
 *   TGL_TEST_MYSQL_HOST=127.0.0.1 TGL_TEST_MYSQL_PORT=3306
 *   TGL_TEST_MYSQL_USER=root TGL_TEST_MYSQL_PASSWORD=...
 *   TGL_TEST_MYSQL_DB=tgloggerd build/file_unique_db_test
 *
 * Without TGL_TEST_MYSQL_HOST it does nothing and exits 77 (skipped).
 */
#include <tgloggerd/DB.hpp>
#include "file_id_encode.hpp"

#include <cstdio>
#include <cstdlib>
#include <set>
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

static const char *kPrefix = "file_unique_db_test:";

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

static std::set<uint64_t> g_rows;

static models::File file(const std::string &rid, const std::string &uid,
			 uint64_t size, const std::string &hex = "")
{
	models::File f;
	f.tg_file_id = rid;
	f.tg_unique_id = uid;
	f.file_type = "voice";
	f.file_size = size;
	f.sha256_hex = hex;
	f.file_ext = std::string("oga");
	f.on_disk = !hex.empty();
	return f;
}

static uint64_t stored(DB &db, const models::File &f)
{
	uint64_t id = db.upsertFile(f);
	g_rows.insert(id);
	return id;
}

static uint64_t meta(DB &db, const models::File &f)
{
	uint64_t id = db.upsertFileMeta(f).id;
	g_rows.insert(id);
	return id;
}

/* The row's unique id and sha256 (hex), "" for NULL. */
static std::pair<std::string, std::string> row(mysql::Database &raw,
					       uint64_t id)
{
	auto r = raw.query("SELECT COALESCE(tg_unique_id, ''),"
			   " COALESCE(LOWER(HEX(sha256)), '')"
			   " FROM telegram_files WHERE id = ?", { (int64_t)id });
	if (r.empty())
		return { "(gone)", "(gone)" };
	return { r[0][0].value_or(""), r[0][1].value_or("") };
}

static void cleanup(mysql::Database &raw)
{
	for (uint64_t id : g_rows)
		raw.execute("DELETE FROM telegram_files WHERE id = ?",
			    { (int64_t)id });
	raw.execute("DELETE FROM telegram_files WHERE tg_file_id LIKE ?",
		    { std::string(kPrefix) + "%" });
}

int main(void)
{
	if (env("TGL_TEST_MYSQL_HOST").empty()) {
		printf("TGL_TEST_MYSQL_HOST not set: skipped\n");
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

	/* Document ids no real file has; one pair per case, so the cases
	 * share no unique id. */
	int64_t next = 0x7e57000000000100LL;
	auto pair = [&next]() {
		next += 0x10;
		return std::make_pair(next, next + 1);
	};
	const std::string h1(64, '1'), h2(64, '2'), h3(64, '3'), h4(64, '4');

	printf("upsertFile: another document carrying a stored file's unique"
	       " id:\n");
	{
		auto [A, B] = pair();
		const std::string uA = unique(2, A);
		uint64_t a = stored(db, file(remote(3, A, 40), uA, 1000, h1));
		uint64_t b = stored(db, file(remote(3, B, 40), uA, 1000, h2));
		CHECK(a != b, "it gets its own row, even at the same size");
		CHECK(row(raw, a) == std::make_pair(uA, h1),
		      "the first row keeps its unique id and bytes");
		CHECK(row(raw, b) == std::make_pair(std::string(), h2),
		      "the second holds its own bytes, without the unique id");
		CHECK(stored(db, file(remote(3, A, 41), uA, 1000, h1)) == a &&
		      stored(db, file(remote(3, B, 41), uA, 1000, h2)) == b,
		      "each document comes back to its own row");
	}

	printf("upsertFile: a re-send of a file recorded without bytes:\n");
	{
		auto [A, B] = pair();
		(void)B;
		const std::string uA = unique(2, A);
		uint64_t m = meta(db, file(remote(3, A, 40), uA, 1000));
		uint64_t s = stored(db, file(remote(3, A, 41), uA, 1000, h3));
		CHECK(s == m, "its bytes fill in the row (new remote id)");
		CHECK(row(raw, m) == std::make_pair(uA, h3), "with its bytes");
		auto [C, D] = pair();
		(void)D;
		const std::string uC = unique(2, C);
		uint64_t m2 = meta(db, file(remote(3, C, 40), uC, 0));
		CHECK(stored(db, file(remote(3, C, 41), uC, 0, h4)) == m2,
		      "also with both sizes unknown");
	}

	printf("upsertFileMeta: another document carrying a recorded file's"
	       " unique id:\n");
	{
		auto [A, B] = pair();
		const std::string uA = unique(2, A);
		uint64_t a = meta(db, file(remote(3, A, 40), uA, 1000));
		uint64_t b = meta(db, file(remote(3, B, 40), uA, 1000));
		CHECK(a != b, "it gets its own row");
		CHECK(row(raw, b).first.empty(), "without the unique id");
		CHECK(meta(db, file(remote(3, A, 41), uA, 0)) == a,
		      "a re-send of the first document still finds its row");
	}

	printf("a row recorded with another document's unique id:\n");
	{
		auto [A, B] = pair();
		const std::string uA = unique(2, A);
		/* Row of document B, holding A's unique id. */
		uint64_t b = raw.insert(
			"INSERT INTO telegram_files (tg_file_id, tg_unique_id,"
			" file_type, file_size, on_disk)"
			" VALUES (?, ?, 'voice', 1000, 0)",
			{ remote(3, B, 40), uA });
		g_rows.insert(b);
		uint64_t a = stored(db, file(remote(3, A, 40), uA, 1000,
					     std::string(64, '7')));
		CHECK(a != b, "document A is not stored under it");
		CHECK(row(raw, b) == std::make_pair(uA, std::string()),
		      "and it is left as it was");
		CHECK(meta(db, file(remote(3, A, 41), uA, 1000)) != b,
		      "nor is a re-send of A");
	}

	printf("a file whose two ids name different documents:\n");
	{
		auto [A, B] = pair();
		uint64_t x = meta(db, file(remote(3, A, 40), unique(2, B), 1000));
		CHECK(row(raw, x).first.empty(),
		      "its unique id is not recorded");
		uint64_t y = stored(db, file(remote(3, B, 40), unique(2, B), 1000,
					     std::string(64, '5')));
		CHECK(y != x, "and the document it named is not matched to it");
		CHECK(row(raw, y).first == unique(2, B),
		      "which keeps its unique id");
	}

	printf("ids that cannot be read:\n");
	{
		const std::string p = kPrefix;
		uint64_t a = meta(db, file(p + "r1", p + "u1", 1000));
		CHECK(meta(db, file(p + "r2", p + "u1", 1000)) == a,
		      "equal known sizes match");
		CHECK(meta(db, file(p + "r3", p + "u1", 999)) != a,
		      "other sizes do not");
		CHECK(meta(db, file(p + "r4", p + "u1", 0)) != a,
		      "an unknown size does not");
		uint64_t c = meta(db, file(p + "r5", p + "u2", 0));
		CHECK(stored(db, file(p + "r6", p + "u2", 0,
				      std::string(64, '6'))) != c,
		      "nor do two unknown sizes");
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
