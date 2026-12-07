// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * interaction_db_test -- DB::setMessageInteraction, the flush of coalesced
 * interaction totals, against a throwaway MySQL with every migration
 * applied (TGL_TEST_MYSQL_*). Skipped (exit 77) when TGL_TEST_MYSQL_HOST is
 * unset.
 */
#include <tgloggerd/DB.hpp>

#include <cstdio>
#include <cstdlib>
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

static const int64_t kGroup = -4242017;

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

static void cleanup(mysql::Database &raw)
{
	raw.execute("DELETE FROM telegram_group_messages WHERE chat_id = ?",
		    { kGroup });
	raw.execute("DELETE FROM `telegram_groups` WHERE id = ?", { kGroup });
}

static std::string stored(mysql::Database &raw, int64_t id)
{
	auto r = raw.query("SELECT CONCAT(COALESCE(view_count, 'NULL'), ' ',"
			   " COALESCE(reactions, 'NULL'))"
			   " FROM telegram_group_messages"
			   " WHERE chat_id = ? AND message_id = ?",
			   { kGroup, id });
	return r.empty() ? "(no row)" : r[0][0].value_or("NULL");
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
	models::Group g;
	g.id = kGroup;
	g.title = "interaction test";
	db.upsertGroup(g);
	for (int64_t id = 1; id <= 2; id++) {
		models::GroupMessage m;
		m.chat_id = kGroup;
		m.message_id = id;
		m.date = 1700000000 + id;
		m.content.content_type = models::MessageContentType::Text;
		m.content.text = "message " + std::to_string(id);
		db.upsertGroupMessage(m);
	}

	printf("reactions come and go:\n");
	{
		models::Interaction ia;
		ia.view_count = 10;
		ia.reactions = R"([{"emoji": "x", "count": 2}])";
		db.setMessageInteraction(kGroup, 1, true, ia);
		CHECK(stored(raw, 1) == R"(10 [{"count": 2, "emoji": "x"}])",
		      "a set is stored");

		models::Interaction counts;
		counts.view_count = 11;
		db.setMessageInteraction(kGroup, 1, true, counts);
		CHECK(stored(raw, 1) == R"(11 [{"count": 2, "emoji": "x"}])",
		      "totals without reactions keep the stored set");

		models::Interaction none;
		none.view_count = 12;
		none.reactions_none = true;
		db.setMessageInteraction(kGroup, 1, true, none);
		CHECK(stored(raw, 1) == "12 []",
		      "the last reaction withdrawn empties the set");

		models::Interaction again;
		again.reactions_none = true;
		db.setMessageInteraction(kGroup, 1, true, again);
		CHECK(stored(raw, 1) == "12 []",
		      "none again changes nothing, and keeps the counts");
	}

	printf("a message that never had reactions:\n");
	{
		models::Interaction none;
		none.reactions_none = true;
		db.setMessageInteraction(kGroup, 2, true, none);
		CHECK(stored(raw, 2) == "NULL NULL",
		      "stays NULL: never had any");
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
