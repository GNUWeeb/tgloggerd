// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * poll_db_test -- which poll messages DB::listPollRereads picks to read
 * again, and its plan, against a throwaway MySQL with every migration
 * applied (TGL_TEST_MYSQL_*). Skipped (exit 77) when TGL_TEST_MYSQL_HOST is
 * unset.
 */
#include <tgloggerd/DB.hpp>

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <ctime>
#include <map>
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

static const int64_t kGroup = -4242023;
static const int64_t kPollBase = 4242023000;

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
	raw.execute("DELETE FROM telegram_polls WHERE id BETWEEN ? AND ?",
		    { kPollBase, kPollBase + 99 });
}

/* Poll message @n of the test group: its poll is kPollBase + n. */
static void pollMessage(DB &db, mysql::Database &raw, int64_t n, int64_t date,
			int64_t close_date, bool closed, bool deleted = false)
{
	raw.execute("INSERT INTO telegram_polls (id, question, close_date,"
		    " is_closed) VALUES (?, 'q', ?, ?)",
		    { kPollBase + n, close_date, (int64_t)(closed ? 1 : 0) });
	models::GroupMessage m;
	m.chat_id = kGroup;
	m.message_id = n;
	m.date = date;
	m.content.content_type = models::MessageContentType::Poll;
	m.content.content_extra = "{\"poll_id\":\"" +
		std::to_string(kPollBase + n) + "\"}";
	db.upsertGroupMessage(m);
	if (deleted) {
		models::GroupMessage d;
		d.chat_id = kGroup;
		d.message_id = n;
		d.is_deleted = true;
		db.upsertGroupMessage(d);
	}
}

static std::string ids(const std::vector<std::pair<int64_t, int64_t>> &v)
{
	std::vector<int64_t> x;
	for (const auto &p : v)
		if (p.first == kGroup)
			x.push_back(p.second);
	std::sort(x.begin(), x.end());
	std::string s;
	for (int64_t i : x)
		s += (s.empty() ? "" : ",") + std::to_string(i);
	return s;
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
	g.title = "poll test";
	db.upsertGroup(g);

	const int64_t now = (int64_t)time(nullptr);
	const int64_t from = now - 600;
	pollMessage(db, raw, 1, now - 3600 - 100, 0, false);  /* 1 h old */
	pollMessage(db, raw, 2, now - 7200, 0, false);        /* no age */
	pollMessage(db, raw, 3, now - 50000, now - 300, false); /* just closed */
	pollMessage(db, raw, 4, now - 3600 - 100, 0, true);   /* stored closed */
	pollMessage(db, raw, 5, now - 3600 - 100, 0, false, true); /* deleted */
	pollMessage(db, raw, 6, now - 86400 - 10, 0, false);  /* 1 day old */
	pollMessage(db, raw, 7, now - 3600 + 100, 0, false);  /* not 1 h yet */

	printf("the polls due in the last ten minutes:\n");
	{
		auto due = db.listPollRereads(from, now);
		CHECK(ids(due) == "1,3,6",
		      "an hour and a day old, and one past its close date");
		printf("  (%s)\n", ids(due).c_str());
		CHECK(ids(db.listPollRereads(now, now)).empty(),
		      "an empty span picks none");
		CHECK(ids(db.listPollRereads(now - 1200, now - 600)).empty(),
		      "nor a span before they were due");
	}

	printf("every live poll message, for the one-off re-read:\n");
	{
		size_t g = 0, pv = 0;
		auto all = db.listPollMessages(&g, &pv);
		CHECK(ids(all) == "1,2,3,4,6,7",
		      "all of them, open or closed, but not the deleted one");
		CHECK(g >= 6 && g + pv == all.size(),
		      "counted per table");
		bool ordered = std::is_sorted(all.begin(), all.end());
		CHECK(ordered, "in (chat, message) order");
		for (bool is_group : { true, false }) {
			auto rows = raw.query("EXPLAIN FORMAT=TRADITIONAL " +
					      DB::pollMessagesSql(is_group));
			const std::string key = std::string("idx_") +
				(is_group ? "group" : "private") +
				"_messages_ctype_date";
			bool ok = !rows.empty() && rows[0].size() >= 7 &&
				  rows[0][6].value_or("") == key;
			CHECK(ok, is_group ? "group polls read off the"
					     " content-type index"
					   : "private polls read off the"
					     " content-type index");
		}
	}

	printf("plan:\n");
	{
		auto rows = raw.query("EXPLAIN FORMAT=TRADITIONAL " +
				      DB::pollRereadsSql(),
				      std::vector<mysql::Param>(20, (int64_t)0));
		std::map<std::string, std::set<std::string>> by;
		for (const auto &r : rows)
			if (r.size() >= 7)
				by[r[2].value_or("NULL")].insert(
					r[6].value_or("NULL") + "/" +
					r[4].value_or("NULL"));
		for (const auto &[tab, ps] : by)
			for (const auto &p : ps)
				printf("  %s: %s\n", tab.c_str(), p.c_str());
		bool m = by["m"].count("idx_group_messages_ctype_date/ref") +
			 by["m"].count("idx_group_messages_ctype_date/range");
		bool m2 = by["m"].count("idx_private_messages_ctype_date/ref") +
			  by["m"].count("idx_private_messages_ctype_date/range");
		CHECK(m && m2, "poll messages read off the content-type index");
		CHECK(by["p"] == std::set<std::string>({ "PRIMARY/eq_ref" }),
		      "each poll by its primary key");
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
