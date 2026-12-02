// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * contact_backfill_db_test -- which users DB::listContactBackfillUsers
 * lists for a contact-state lookup, and in what order, against a throwaway
 * MySQL with every migration applied (TGL_TEST_MYSQL_*). Skipped (exit 77)
 * when TGL_TEST_MYSQL_HOST is unset.
 */
#include <tgloggerd/DB.hpp>

#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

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

static const int64_t kGroup = -4242031;
static const int64_t kBase = 4242031000; /* our users: kBase + 1..6 */

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

static void cleanup(mysql::Database &raw)
{
	raw.execute("DELETE FROM telegram_group_messages WHERE chat_id = ?",
		    { kGroup });
	raw.execute("DELETE FROM telegram_public_groups WHERE group_id = ?",
		    { kGroup });
	raw.execute("DELETE FROM `telegram_groups` WHERE id = ?", { kGroup });
	raw.execute("DELETE FROM telegram_users WHERE id BETWEEN ? AND ?",
		    { kBase, kBase + 9 });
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

	DB db(cfg);
	mysql::Database raw(cfg);
	cleanup(raw);

	/* 1, 2, 3: never reported; 4: no contact; 5: a contact; 6: never
	 * reported, and a sender in the exposed group, like 3 and 4. */
	const char *state[] = { nullptr, "NULL", "NULL", "NULL", "0", "1",
				"NULL" };
	for (int i = 1; i <= 6; i++)
		raw.execute(std::string("INSERT INTO telegram_users (id,"
			    " first_name, is_contact) VALUES (?, 'u', ") +
			    state[i] + ")", { kBase + i });
	models::Group g;
	g.id = kGroup;
	g.title = "contact backfill test";
	db.upsertGroup(g);
	raw.execute("INSERT INTO telegram_public_groups (group_id) VALUES (?)",
		    { kGroup });
	int64_t mid = 1;
	for (int i : { 6, 3, 4, 6 }) {
		models::GroupMessage m;
		m.chat_id = kGroup;
		m.message_id = mid++;
		m.date = 1700000000 + mid;
		m.sender_user_id = kBase + i;
		m.content.content_type = models::MessageContentType::Text;
		m.content.text = "hello";
		db.upsertGroupMessage(m);
	}

	printf("the users to look up:\n");
	{
		size_t exposed = 0;
		auto all = db.listContactBackfillUsers(&exposed);
		std::string ours;
		for (int64_t u : all)
			if (u > kBase && u <= kBase + 9)
				ours += (ours.empty() ? "" : ",") +
					std::to_string(u - kBase);
		CHECK(ours == "3,6,1,2",
		      "exposed senders first (3, 6), then the rest by id (1, 2)");
		printf("  (%s)\n", ours.c_str());
		CHECK(exposed >= 2, "the exposed ones are counted");
		size_t n = 0;
		for (int64_t u : all)
			n += (u == kBase + 6);
		CHECK(n == 1, "each user once");
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
