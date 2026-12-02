// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * janitor_db_test -- one real StorageJanitor sweep against a throwaway
 * MySQL with every migration applied (TGL_TEST_MYSQL_*): what it evicts,
 * the totals it reports, and how often it reads the stored total.
 * Skipped (exit 77) when TGL_TEST_MYSQL_HOST is unset.
 */
#include <tgloggerd/DB.hpp>
#include <tgloggerd/StorageJanitor.hpp>

#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <string>
#include <thread>

#include <unistd.h>

using namespace tgloggerd;
namespace fs = std::filesystem;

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

static const char *kPrefix = "janitor_db_test:";

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

/* How many times the stored-total statement (DB::storedTotals) has run. */
static uint64_t totalReads(mysql::Database &raw)
{
	auto r = raw.query(
		"SELECT COALESCE(SUM(COUNT_STAR), 0)"
		" FROM performance_schema.events_statements_summary_by_digest"
		" WHERE DIGEST_TEXT LIKE '%SUM ( `file_size` )%'"
		" AND DIGEST_TEXT LIKE '%`on_disk` = ?%'"
		" AND DIGEST_TEXT NOT LIKE '%`accessed_at` <%'");
	return r.empty() ? 0 : std::stoull(r[0][0].value_or("0"));
}

int main(void)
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
	cfg.pool_size = 3;

	DB db(cfg);
	mysql::Database raw(cfg);
	raw.execute("DELETE FROM telegram_files WHERE tg_file_id LIKE ?",
		    { std::string(kPrefix) + "%" });

	const fs::path store = fs::temp_directory_path() /
		("janitor_db_test." + std::to_string(getpid()));
	fs::create_directories(store);

	/* Five stored files of 100 bytes; three of them unused for days. */
	for (int i = 0; i < 5; i++) {
		char hex[65];
		snprintf(hex, sizeof(hex), "%064x", 0xa000 + i);
		raw.execute("INSERT INTO telegram_files (tg_file_id, file_type,"
			    " file_size, sha256, file_ext, on_disk, accessed_at)"
			    " VALUES (?, 'photo', 100, UNHEX(?), 'jpg', 1,"
			    " IF(?, NOW() - INTERVAL 3 DAY, NOW()))",
			    { std::string(kPrefix) + std::to_string(i),
			      std::string(hex), (int64_t)(i < 3) });
	}

	printf("one real sweep, retention and a cap that is not reached:\n");
	{
		StorageJanitor::Config jc;
		jc.storage_dir = store.string();
		jc.retention_days = 1;
		jc.max_bytes = (uint64_t)1 << 60; /* configured, never reached */
		jc.sweep_secs = 0;
		jc.dry_run = false;
		/*
		 * One call of DB::storedTotals in digest counts: a prepared
		 * statement may count more than once (prepare and execute).
		 */
		uint64_t before = totalReads(raw);
		db.storedTotals();
		const uint64_t per_call = totalReads(raw) - before;
		StorageJanitor j(&db, nullptr, jc);
		j.start();
		const uint64_t reads0 = totalReads(raw);
		j.requestSweep(false);
		bool done = false;
		for (int i = 0; i < 300 && !done; i++) {
			std::this_thread::sleep_for(std::chrono::milliseconds(100));
			auto st = j.status();
			done = !st.pending && !st.sweeping && st.last &&
			       !st.last->dry_run;
		}
		const uint64_t reads = totalReads(raw) - reads0;
		auto st = j.status();
		j.stop();
		CHECK(done && st.last->completed, "the sweep completes");
		const auto &s = *st.last;
		/* Other tests' rows share the table: count ours apart. */
		CHECK(s.retention.files >= 3 && s.retention.bytes >= 300 &&
		      s.cap.files == 0,
		      "the old files go by retention, none by the cap");
		CHECK(s.bytes_after == s.bytes_before - s.retention.bytes,
		      "bytes_after is bytes_before minus what was evicted");
		CHECK(per_call > 0 && reads == per_call,
		      "the stored total is read once, not again per phase");
		printf("  (%llu digest count(s), %llu per read)\n",
		       (unsigned long long)reads, (unsigned long long)per_call);
		auto r = raw.query("SELECT COUNT(*) FROM telegram_files"
				   " WHERE tg_file_id LIKE ? AND on_disk = 1",
				   { std::string(kPrefix) + "%" });
		CHECK(!r.empty() && r[0][0].value_or("") == "2",
		      "the two recent files stay stored");
	}

	raw.execute("DELETE FROM telegram_files WHERE tg_file_id LIKE ?",
		    { std::string(kPrefix) + "%" });
	fs::remove_all(store);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
