// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * discordd_webhook_ids_db_test -- which webhook ids DB::
 * loadForwarderWebhookIds reports as the Telegram -> Discord forwarder's:
 * those of the configured webhooks and of the endpoints it posted to,
 * nothing for a URL of another shape. Against a MySQL with every migration
 * applied; it writes rows under URLs no real webhook has and deletes them
 * after, so run it only against a throwaway database:
 *
 *   TGL_TEST_MYSQL_HOST=127.0.0.1 TGL_TEST_MYSQL_PORT=3306
 *   TGL_TEST_MYSQL_USER=root TGL_TEST_MYSQL_PASSWORD=...
 *   TGL_TEST_MYSQL_DB=tgloggerd build/discordd_webhook_ids_db_test
 *
 * Without TGL_TEST_MYSQL_HOST it does nothing and exits 77 (skipped).
 */
#include "../DB.hpp"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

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

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

static const char *kPrefix = "https://test.invalid/webhook-ids-test/";

static void cleanup(mysql::Database &raw)
{
	raw.execute("DELETE FROM telegram_discord_webhooks WHERE webhook_url LIKE ?",
		    { std::string(kPrefix) + "%" });
	raw.execute("DELETE FROM discord_endpoints WHERE webhook_url LIKE ?",
		    { std::string(kPrefix) + "%" });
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
	cfg.pool_size = 2;
	discordd::DB db(cfg);
	mysql::Database raw(cfg);
	cleanup(raw);

	const std::string p = kPrefix;
	raw.execute("INSERT INTO telegram_discord_webhooks (telegram_chat_id, telegram_chat_type,"
		    " webhook_url) VALUES (-4242040, 'group', ?)",
		    { p + "api/webhooks/9000000000000001/sekrit" });
	raw.execute("INSERT INTO discord_endpoints (webhook_url) VALUES (?)",
		    { p + "api/webhooks/9000000000000002/sekrit" });
	raw.execute("INSERT INTO discord_endpoints (webhook_url) VALUES (?)",
		    { p + "not-a-webhook" });

	auto ids = db.loadForwarderWebhookIds();
	auto has = [&](uint64_t id) {
		return std::find(ids.begin(), ids.end(), id) != ids.end();
	};
	printf("forwarder webhook ids:\n");
	CHECK(has(9000000000000001ull), "a configured webhook's id");
	CHECK(has(9000000000000002ull),
	      "an endpoint's, whose configuration may be gone");
	CHECK(!has(0), "nothing for a URL of another shape");

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
