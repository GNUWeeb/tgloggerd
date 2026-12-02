// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * hidden_edit_db_test -- an edit the server hid (edit_date 0 before and
 * after) keeps the content it replaced as a version, and the copies that
 * only look like one do not, against a throwaway MySQL with every
 * migration applied (TGL_TEST_MYSQL_*). Skipped (exit 77) when
 * TGL_TEST_MYSQL_HOST is unset.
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

static const int64_t kGroup = -4242029;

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

static models::GroupMessage copy(int64_t id, const char *text,
				 const char *tdlib_type = "messageText",
				 models::MessageContentType ct =
					 models::MessageContentType::Text)
{
	models::GroupMessage m;
	m.chat_id = kGroup;
	m.message_id = id;
	m.date = 1700000000 + id;
	m.content.content_type = ct;
	m.content.text = std::string(text);
	if (tdlib_type)
		m.content.tdlib_type = std::string(tdlib_type);
	return m;
}

/* "<live text> | <versions oldest first>" for message @id. */
static std::string history(mysql::Database &raw, int64_t id)
{
	auto r = raw.query(
		"SELECT CONCAT(m.text, ' |', COALESCE((SELECT GROUP_CONCAT(' ',"
		" e.text ORDER BY e.id SEPARATOR '') FROM"
		" telegram_group_message_edits e WHERE e.group_message_id = m.id),"
		" ''))"
		" FROM telegram_group_messages m WHERE m.chat_id = ? AND"
		" m.message_id = ?", { kGroup, id });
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
	g.title = "hidden edit test";
	db.upsertGroup(g);

	printf("an edit the server hid:\n");
	{
		db.upsertGroupMessage(copy(1, "original"));
		auto r = db.upsertGroupMessage(copy(1, "hidden edit"));
		CHECK(history(raw, 1) == "hidden edit | original",
		      "the replaced content is kept as a version");
		CHECK(r.change == MsgChange::Edited, "and it reads as edited");
		r = db.upsertGroupMessage(copy(1, "hidden edit"));
		CHECK(history(raw, 1) == "hidden edit | original" &&
		      r.change == MsgChange::None,
		      "the same copy again changes nothing");
		db.upsertGroupMessage(copy(1, "original"));
		CHECK(history(raw, 1) == "original | original",
		      "a stale copy of the replaced content is not a version");
	}

	printf("copies that only look like an edit:\n");
	{
		db.upsertGroupMessage(copy(2, "partial"));
		auto m = copy(2, "full text");
		m.reread = true;
		db.upsertGroupMessage(m);
		CHECK(history(raw, 2) == "full text |",
		      "a deliberate re-read is not an edit");

		db.upsertGroupMessage(copy(3, "old row", nullptr));
		db.upsertGroupMessage(copy(3, "classified again"));
		CHECK(history(raw, 3) == "classified again |",
		      "a row stored before tdlib_type is not an edit");

		db.upsertGroupMessage(copy(4, "rich a", "messageRichMessage",
					   models::MessageContentType::Rich));
		db.upsertGroupMessage(copy(4, "rich b", "messageRichMessage",
					   models::MessageContentType::Rich));
		CHECK(history(raw, 4) == "rich b |", "nor a rich message");

		auto e0 = copy(5, "same");
		db.upsertGroupMessage(e0);
		auto e1 = copy(5, "same");
		e1.content.entities = R"([{"offset":0,"length":4,"type":"bold"}])";
		db.upsertGroupMessage(e1);
		CHECK(history(raw, 5) == "same |", "nor entities alone");
	}

	printf("a visible edit, as before:\n");
	{
		db.upsertGroupMessage(copy(6, "v0"));
		auto m = copy(6, "v1");
		m.edit_date = 1700001000;
		auto r = db.upsertGroupMessage(m);
		CHECK(history(raw, 6) == "v1 | v0" &&
		      r.change == MsgChange::Edited,
		      "keeps its version and reads as edited");
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
