// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * shared_file_db_test -- which messages DB::listMessagesSharingAnotherFile
 * lists: those linked to an earlier message's file although their own
 * duration or width and height say they are another file. Against a MySQL
 * with every migration applied. It writes rows under ids no real chat or
 * file has and deletes them after; run it only against a throwaway
 * database:
 *
 *   TGL_TEST_MYSQL_HOST=127.0.0.1 TGL_TEST_MYSQL_PORT=3306
 *   TGL_TEST_MYSQL_USER=root TGL_TEST_MYSQL_PASSWORD=...
 *   TGL_TEST_MYSQL_DB=tgloggerd build/shared_file_db_test
 *
 * Without TGL_TEST_MYSQL_HOST it does nothing and exits 77 (skipped).
 */
#include <tgloggerd/DB.hpp>

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <map>
#include <set>
#include <string>
#include <vector>

using namespace tgloggerd;
using CT = models::MessageContentType;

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

/* Ids no real chat has: a basic group's chat id is minus its id, and no
 * real user id is this small. */
static const int64_t kGroup = -4242007;
static const int64_t kUser = 4247;
static const char *kFilePrefix = "shared_file_db_test:";

static std::string env(const char *k, const char *def = "")
{
	const char *v = std::getenv(k);
	return v ? v : def;
}

static void cleanup(mysql::Database &raw)
{
	raw.execute("DELETE FROM telegram_group_messages WHERE chat_id = ?", { kGroup });
	raw.execute("DELETE FROM telegram_private_messages WHERE chat_id = ?", { kUser });
	raw.execute("DELETE FROM `telegram_groups` WHERE id = ?", { kGroup });
	raw.execute("DELETE FROM telegram_users WHERE id = ?", { kUser });
	raw.execute("DELETE FROM telegram_files WHERE tg_file_id LIKE ?",
		    { std::string(kFilePrefix) + "%" });
}

static uint64_t file(mysql::Database &raw, const std::string &name)
{
	return raw.insert("INSERT INTO telegram_files (tg_file_id, file_type)"
			  " VALUES (?, 'voice')",
			  { std::string(kFilePrefix) + name });
}

static void groupMessage(DB &db, mysql::Database &raw, int64_t id, CT type,
			 const char *extra, uint64_t file_id,
			 bool deleted = false)
{
	models::GroupMessage m;
	m.chat_id = kGroup;
	m.message_id = id;
	m.date = 1700000000 + id;
	m.content.content_type = type;
	if (extra)
		m.content.content_extra = std::string(extra);
	db.upsertGroupMessage(m);
	raw.execute("UPDATE telegram_group_messages SET file_id = ?"
		    " WHERE chat_id = ? AND message_id = ?",
		    { file_id, kGroup, id });
	if (deleted) {
		models::GroupMessage d;
		d.chat_id = kGroup;
		d.message_id = id;
		d.is_deleted = true;
		db.upsertGroupMessage(d);
	}
}

static void privateMessage(DB &db, mysql::Database &raw, int64_t id,
			   const char *extra, uint64_t file_id)
{
	models::PrivateMessage m;
	m.chat_id = kUser;
	m.message_id = id;
	m.date = 1700000000 + id;
	m.content.content_type = CT::Voice;
	m.content.content_extra = std::string(extra);
	db.upsertPrivateMessage(m);
	raw.execute("UPDATE telegram_private_messages SET file_id = ?"
		    " WHERE chat_id = ? AND message_id = ?",
		    { file_id, kUser, id });
}

/* Our chats' listed messages, as "g<id>" and "p<id>", sorted. */
static std::string ours(const std::vector<DB::SharedFileMessage> &v)
{
	std::vector<std::string> s;
	for (const auto &m : v) {
		if (m.chat_id == kGroup)
			s.push_back("g" + std::to_string(m.message_id));
		else if (m.chat_id == kUser)
			s.push_back("p" + std::to_string(m.message_id));
	}
	std::sort(s.begin(), s.end());
	std::string out;
	for (const auto &x : s)
		out += (out.empty() ? "" : ",") + x;
	return out;
}

/*
 * The key and access type EXPLAIN reports for each table a statement
 * reads, as "table: key/type".
 */
static std::set<std::string> plan(mysql::Database &raw, const std::string &sql)
{
	std::set<std::string> out;
	auto rows = raw.query("EXPLAIN FORMAT=TRADITIONAL " + sql);
	for (const auto &r : rows)
		out.insert(r[2].value_or("") + ": " + r[6].value_or("NULL") +
			   "/" + r[4].value_or(""));
	return out;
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

	models::Group g;
	g.id = kGroup;
	g.title = "shared file test";
	db.upsertGroup(g);
	models::User u;
	u.id = kUser;
	u.first_name = "shared file test";
	db.upsertUser(u);

	const uint64_t voice = file(raw, "voice"), same = file(raw, "same");
	const uint64_t photo = file(raw, "photo"), gaps = file(raw, "gaps");
	const uint64_t pv = file(raw, "private");

	/* A voice message's file linked from another one of another
	 * length: 2 is listed, and 3, linked after it, too. */
	groupMessage(db, raw, 1, CT::Voice, R"({"duration": 4})", voice);
	groupMessage(db, raw, 2, CT::Voice, R"({"duration": 9})", voice);
	groupMessage(db, raw, 3, CT::Voice, R"({"duration": 4})", voice);
	/* The same file re-sent: nothing listed. */
	groupMessage(db, raw, 4, CT::Voice, R"({"duration": 7})", same);
	groupMessage(db, raw, 5, CT::Voice, R"({"duration": 7})", same);
	/* Photos of other sizes: 7 listed; deleted 8 not. */
	groupMessage(db, raw, 6, CT::Photo, R"({"width": 800, "height": 600})",
		     photo);
	groupMessage(db, raw, 7, CT::Photo, R"({"width": 640, "height": 600})",
		     photo);
	groupMessage(db, raw, 8, CT::Photo, R"({"width": 1, "height": 1})",
		     photo, true);
	/* Detail missing from one message is not compared. */
	groupMessage(db, raw, 9, CT::Video, R"({"duration": 30})", gaps);
	groupMessage(db, raw, 10, CT::Video, "{}", gaps);
	groupMessage(db, raw, 11, CT::Video, nullptr, gaps);
	/* Private messages are listed too. */
	privateMessage(db, raw, 1, R"({"duration": 3})", pv);
	privateMessage(db, raw, 2, R"({"duration": 5})", pv);

	printf("selection:\n");
	auto list = db.listMessagesSharingAnotherFile();
	CHECK(ours(list) == "g2,g3,g7,p2",
	      "the later messages of files whose messages disagree");
	std::map<std::string, std::string> kinds;
	for (const auto &m : list)
		if (m.chat_id == kGroup || m.chat_id == kUser)
			kinds[(m.chat_id == kGroup ? "g" : "p") +
			      std::to_string(m.message_id)] =
				std::string(m.table) + " " + m.content_type;
	CHECK(kinds["g2"] == "group voice" && kinds["g7"] == "group photo" &&
	      kinds["p2"] == "private voice",
	      "each with its table and kind");

	printf("once each message is linked to its own file:\n");
	{
		const uint64_t own2 = file(raw, "own2"), own7 = file(raw, "own7");
		const uint64_t ownp = file(raw, "ownp");
		raw.execute("UPDATE telegram_group_messages SET file_id = ?"
			    " WHERE chat_id = ? AND message_id = 2",
			    { own2, kGroup });
		raw.execute("UPDATE telegram_group_messages SET file_id = ?"
			    " WHERE chat_id = ? AND message_id = 7",
			    { own7, kGroup });
		raw.execute("UPDATE telegram_private_messages SET file_id = ?"
			    " WHERE chat_id = ? AND message_id = 2",
			    { ownp, kUser });
		CHECK(ours(db.listMessagesSharingAnotherFile()).empty(),
		      "nothing is listed again");
	}

	printf("plan:\n");
	for (bool is_group : { true, false }) {
		auto p = plan(raw, DB::sharedFileSql(is_group));
		for (const auto &x : p)
			printf("  %s\n", x.c_str());
		const std::string pre = is_group ? "group" : "private";
		CHECK(p.count("m: fk_" + pre + "_messages_file/ref") == 1,
		      "the later messages are read through the file key");
	}

	cleanup(raw);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
