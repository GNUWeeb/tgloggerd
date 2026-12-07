// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * animated_emoji_db_test -- a message that is one custom emoji keeps its
 * custom_emoji entity across copies and content updates, against a
 * throwaway MySQL with every migration applied (TGL_TEST_MYSQL_*).
 * Skipped (exit 77) when TGL_TEST_MYSQL_HOST is unset.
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

static const int64_t kGroup = -4242019;
static const char *kFire = "\xf0\x9f\x94\xa5";
static const char *kEntity =
	R"([{"offset":0,"length":2,"type":"custom_emoji","custom_emoji_id":77}])";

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

static models::GroupMessage msg(int64_t id, const std::string &text,
				const char *tdlib_type, bool entity)
{
	models::GroupMessage m;
	m.chat_id = kGroup;
	m.message_id = id;
	m.date = 1700000000 + id;
	m.content.content_type = models::MessageContentType::Text;
	m.content.text = text;
	m.content.tdlib_type = std::string(tdlib_type);
	if (entity)
		m.content.entities = std::string(kEntity);
	return m;
}

/* "<has entity> <versions>" for message @id. */
static std::string state(mysql::Database &raw, int64_t id)
{
	auto r = raw.query(
		"SELECT CONCAT(m.entities IS NOT NULL, ' ',"
		" (SELECT COUNT(*) FROM telegram_group_message_edits e"
		"  WHERE e.group_message_id = m.id))"
		" FROM telegram_group_messages m"
		" WHERE m.chat_id = ? AND m.message_id = ?", { kGroup, id });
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
	g.title = "animated emoji test";
	db.upsertGroup(g);

	printf("a re-read before TDLib has the custom emoji's sticker:\n");
	{
		db.upsertGroupMessage(msg(1, kFire, "messageAnimatedEmoji", true));
		CHECK(state(raw, 1) == "1 0", "stored with its entity");
		db.upsertGroupMessage(msg(1, kFire, "messageAnimatedEmoji", false));
		CHECK(state(raw, 1) == "1 0",
		      "a copy without the entity keeps it");
		db.upsertGroupMessage(msg(1, "x", "messageAnimatedEmoji", false));
		/* Another text at edit_date 0 is an edit the server hid: the
		 * entity goes with the old text, which becomes a version. */
		CHECK(state(raw, 1) == "0 1",
		      "a copy with another text does not keep it");
	}

	printf("the entity arriving with a content update:\n");
	{
		db.upsertGroupMessage(msg(2, kFire, "messageAnimatedEmoji", false));
		auto c = msg(2, kFire, "messageAnimatedEmoji", true).content;
		bool recorded = db.recordMessageContentVersion(kGroup, 2, c, true);
		CHECK(!recorded && state(raw, 2) == "1 0",
		      "the row gains it without a version or an edit");
	}

	printf("an ordinary text gaining an entity:\n");
	{
		db.upsertGroupMessage(msg(3, kFire, "messageText", false));
		auto c = msg(3, kFire, "messageText", true).content;
		bool recorded = db.recordMessageContentVersion(kGroup, 3, c, true);
		CHECK(recorded && state(raw, 3) == "1 1",
		      "is still an edit, with a version");
	}

	printf("the one-off repair's selection:\n");
	{
		db.upsertGroupMessage(msg(10, kFire, "messageAnimatedEmoji",
					  false));	/* lost its id */
		db.upsertGroupMessage(msg(11, kFire, "messageAnimatedEmoji",
					  true));	/* has it */
		db.upsertGroupMessage(msg(12, kFire, "messageAnimatedEmoji",
					  false));
		models::GroupMessage d;
		d.chat_id = kGroup;
		d.message_id = 12;
		d.is_deleted = true;
		db.upsertGroupMessage(d);		/* deleted */
		db.upsertGroupMessage(msg(13, "plain", "messageText", false));
		auto ours = [](const std::vector<std::pair<int64_t, int64_t>> &v) {
			std::string out;
			for (const auto &m : v)
				if (m.first == kGroup && m.second >= 10)
					out += (out.empty() ? "" : ",") +
					       std::to_string(m.second);
			return out;
		};
		size_t g = 0, pv = 0;
		auto later = db.listEmojiToRepair("2100-01-01 00:00:00", &g, &pv);
		CHECK(ours(later) == "10",
		      "a live one-emoji message without an entity");
		CHECK(g + pv == later.size(), "counted per table");
		CHECK(ours(db.listEmojiToRepair("2000-01-01 00:00:00")).empty(),
		      "none stored after the bound");
		for (bool is_group : { true, false }) {
			auto rows = raw.query("EXPLAIN FORMAT=TRADITIONAL " +
					      DB::emojiRepairSql(is_group),
					      { std::string("2100-01-01 00:00:00") });
			bool scan = !rows.empty() && rows[0].size() >= 7 &&
				    !rows[0][6].has_value() &&
				    rows[0][4].value_or("") == "ALL";
			CHECK(scan, "one table scan, not the deleted_at key");
		}
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
