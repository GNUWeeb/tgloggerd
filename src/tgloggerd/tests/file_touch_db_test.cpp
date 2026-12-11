// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * file_touch_db_test -- a file linked without a download counts as used
 * as of the message's date: FileTouches keeps each file's newest use and
 * says when to flush, DB::touchFilesAt raises accessed_at to it. Against
 * a MySQL with every migration applied. It writes rows under remote ids
 * no real file has and deletes them after; run it only against a
 * throwaway database:
 *
 *   TGL_TEST_MYSQL_HOST=127.0.0.1 TGL_TEST_MYSQL_PORT=3306
 *   TGL_TEST_MYSQL_USER=root TGL_TEST_MYSQL_PASSWORD=...
 *   TGL_TEST_MYSQL_DB=tgloggerd build/file_touch_db_test
 *
 * Without TGL_TEST_MYSQL_HOST only the FileTouches checks run.
 */
#include <tgloggerd/DB.hpp>
#include <tgloggerd/FileTouches.hpp>

#include <cstdio>
#include <cstdlib>
#include <ctime>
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

static const char *kPrefix = "file_touch_db_test:";

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

static void touches(void)
{
	printf("FileTouches:\n");
	const time_t t0 = 1800000000;
	FileTouches ft(t0);
	CHECK(!ft.add(7, t0 - 500, t0 + 1), "one use is not yet a flush");
	ft.add(7, t0 - 900, t0 + 2);
	ft.add(7, t0 - 100, t0 + 3);
	ft.add(8, 0, t0 + 4);
	ft.add(9, t0 + 99999, t0 + 5);
	ft.add(0, t0, t0 + 5);
	auto got = ft.take(t0 + 6);
	int64_t u7 = 0, u8 = 0, u9 = 0;
	for (const auto &[id, ts] : got) {
		if (id == 7) u7 = ts;
		if (id == 8) u8 = ts;
		if (id == 9) u9 = ts;
	}
	CHECK(got.size() == 3, "one entry per file, none for id 0");
	CHECK(u7 == t0 - 100, "a file keeps its newest use");
	CHECK(u8 == t0 + 4 && u9 == t0 + 5,
	      "no date, or one in the future, means now");
	CHECK(ft.size() == 0, "take() empties it");
	CHECK(ft.add(1, t0, t0 + 6 + FileTouches::kFlushSecs),
	      "a flush is due a minute after the last one");
	ft.take(t0 + 100);
	bool due = false;
	for (uint64_t i = 1; i <= FileTouches::kFlushAt; i++)
		due = ft.add(i, t0, t0 + 101);
	CHECK(due, "and at a thousand files");
}

int main(void)
{
	touches();
	if (env("TGL_TEST_MYSQL_HOST").empty()) {
		printf("TGL_TEST_MYSQL_HOST unset: database checks skipped\n");
		return g_failures ? 1 : 0;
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
	raw.execute("DELETE FROM telegram_files WHERE tg_file_id LIKE ?",
		    { std::string(kPrefix) + "%" });

	/* A row last used 100 days ago, with an updated_at of its own. */
	auto row = [&](const char *name) {
		return raw.insert(
			"INSERT INTO telegram_files (tg_file_id, file_type,"
			" accessed_at, updated_at) VALUES (?, 'photo',"
			" NOW() - INTERVAL 100 DAY, '2026-01-01 00:00:00')",
			{ std::string(kPrefix) + name });
	};
	auto age_days = [&](uint64_t id) {
		auto r = raw.query("SELECT TIMESTAMPDIFF(DAY, accessed_at,"
				   " NOW()), updated_at FROM telegram_files"
				   " WHERE id = ?", { (int64_t)id });
		return r.empty() ? -1 : std::stoi(r[0][0].value_or("-1"));
	};
	auto updated = [&](uint64_t id) {
		auto r = raw.query("SELECT updated_at FROM telegram_files"
				   " WHERE id = ?", { (int64_t)id });
		return r.empty() ? std::string() : r[0][0].value_or("");
	};
	const int64_t now = (int64_t)time(nullptr);
	const uint64_t fresh = row("fresh"), old = row("old"),
		       future = row("future"), recent = row("recent");

	printf("touchFilesAt:\n");
	uint64_t n = db.touchFilesAt({
		{ fresh, now - 2 * 86400 },	/* posted two days ago */
		{ old, now - 200 * 86400 },	/* backfilled 200-day-old message */
		{ future, now + 86400 },	/* a clock ahead of ours */
	});
	CHECK(n == 2, "two rows raised");
	CHECK(age_days(fresh) == 2, "a re-post two days ago counts as a use then");
	CHECK(age_days(old) == 100,
	      "a message older than the last use changes nothing");
	CHECK(age_days(future) == 0, "a use in the future is capped at now");
	CHECK(updated(fresh) == "2026-01-01 00:00:00",
	      "updated_at is kept (a use is not a change)");
	db.touchFilesAt({ { recent, now - 3600 * 10 } });
	CHECK(db.touchFilesAt({ { recent, now - 3600 * 10 + 1800 } }) == 0,
	      "less than an hour newer: no write");
	CHECK(db.touchFilesAt({}) == 0, "an empty batch is no statement");

	raw.execute("DELETE FROM telegram_files WHERE tg_file_id LIKE ?",
		    { std::string(kPrefix) + "%" });
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
