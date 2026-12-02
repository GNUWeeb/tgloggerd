// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * mysql_db_test -- the MySQL wrapper's error classes against a real
 * server: TGL_TEST_MYSQL_HOST, _PORT, _USER, _PASSWORD and _DB name a
 * throwaway database (the test creates and drops its own table). Skipped
 * (exit 77) when TGL_TEST_MYSQL_HOST is unset.
 */
#include <mysql/Database.hpp>

#include <cstdio>
#include <cstdlib>
#include <string>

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

static mysql::Config config(void)
{
	mysql::Config cfg;
	cfg.host = env("TGL_TEST_MYSQL_HOST");
	cfg.port = (uint16_t)std::atoi(env("TGL_TEST_MYSQL_PORT", "3306").c_str());
	cfg.user = env("TGL_TEST_MYSQL_USER", "root");
	cfg.password = env("TGL_TEST_MYSQL_PASSWORD");
	cfg.database = env("TGL_TEST_MYSQL_DB", "tgloggerd");
	cfg.pool_size = 2;
	return cfg;
}

/* Run @fn and return the mysql::Error it throws, if any. */
template <class F>
static bool throwsError(F &&fn, int *code, bool *transient, bool *lost,
			bool *dup)
{
	try {
		fn();
	} catch (const mysql::DuplicateKey &e) {
		*code = e.code();
		*transient = e.transient();
		*lost = e.connectionLost();
		*dup = true;
		return true;
	} catch (const mysql::Error &e) {
		*code = e.code();
		*transient = e.transient();
		*lost = e.connectionLost();
		*dup = false;
		return true;
	} catch (const std::exception &e) {
		printf("  (threw a plain exception: %s)\n", e.what());
		return false;
	}
	return false;
}

int main(void)
{
	if (env("TGL_TEST_MYSQL_HOST").empty()) {
		printf("TGL_TEST_MYSQL_HOST unset: skipped\n");
		return 77;
	}

	printf("the classifier:\n");
	{
		CHECK(mysql::Error("x", 2003, "HY000").transient() &&
		      !mysql::Error("x", 2003, "HY000").connectionLost(),
		      "2003 (refused) is transient, not a lost connection");
		CHECK(mysql::Error("x", 2013, "HY000").connectionLost(),
		      "2013 is a lost connection");
		CHECK(mysql::Error("x", 1158, "08S01").connectionLost(),
		      "SQLSTATE class 08 is a lost connection");
		CHECK(mysql::Error("x", 1213, "40001").transient() &&
		      mysql::Error("x", 1205, "HY000").transient(),
		      "a deadlock and a lock wait timeout are transient");
		CHECK(!mysql::Error("x", 1064, "42000").transient() &&
		      !mysql::DuplicateKey("x", 1062, "23000").transient(),
		      "a syntax error and a duplicate key are not");
	}

	printf("a server that is not there:\n");
	{
		mysql::Config cfg = config();
		cfg.host = "127.0.0.1";
		cfg.port = 1; /* nothing listens on port 1 */
		mysql::Database db(cfg);
		int code = 0;
		bool tr = false, lost = false, dup = false;
		CHECK(throwsError([&] { db.query("SELECT 1"); }, &code, &tr,
				  &lost, &dup) && tr && !dup,
		      "a refused connect is a transient mysql::Error");
		printf("  (code %d)\n", code);
	}

	mysql::Config cfg = config();
	mysql::Database db(cfg);
	mysql::Database other(cfg);
	db.execute("DROP TABLE IF EXISTS mysql_db_test");
	db.execute("CREATE TABLE mysql_db_test (id INT PRIMARY KEY,"
		   " v INT NOT NULL)");

	printf("rejected statements:\n");
	{
		int code = 0;
		bool tr = false, lost = false, dup = false;
		db.execute("INSERT INTO mysql_db_test VALUES (1, 1)");
		CHECK(throwsError([&] {
			db.execute("INSERT INTO mysql_db_test VALUES (1, 2)");
		}, &code, &tr, &lost, &dup) && dup && code == 1062 && !tr,
		      "a duplicate is a DuplicateKey, not transient");
		CHECK(throwsError([&] { db.query("SELEC 1"); }, &code, &tr,
				  &lost, &dup) && !dup && code == 1064 && !tr,
		      "a syntax error is not transient");
		CHECK(throwsError([&] {
			db.transaction([&](mysql::Transaction &tx) {
				tx.execute("INSERT INTO mysql_db_test"
					   " VALUES (1, 3)");
			});
		}, &code, &tr, &lost, &dup) && dup,
		      "a transaction keeps the DuplicateKey");
		auto r = db.query("SELECT v FROM mysql_db_test WHERE id = 1");
		CHECK(!r.empty() && r[0][0].value_or("") == "1",
		      "and nothing of it applied");
	}

	printf("a connection killed in a transaction:\n");
	{
		int code = 0;
		bool tr = false, lost = false, dup = false;
		CHECK(throwsError([&] {
			db.transaction([&](mysql::Transaction &tx) {
				auto id = tx.query("SELECT CONNECTION_ID()");
				tx.execute("INSERT INTO mysql_db_test"
					   " VALUES (2, 2)");
				other.execute("KILL CONNECTION " +
					      id.at(0).at(0).value_or("0"));
				tx.execute("INSERT INTO mysql_db_test"
					   " VALUES (3, 3)");
			});
		}, &code, &tr, &lost, &dup) && lost && tr,
		      "it is a lost connection, kept as mysql::Error");
		printf("  (code %d)\n", code);
		auto r = db.query("SELECT COUNT(*) FROM mysql_db_test"
				  " WHERE id IN (2, 3)");
		CHECK(!r.empty() && r[0][0].value_or("") == "0",
		      "the server rolled it back");
		CHECK(db.query("SELECT 1").size() == 1,
		      "the next call gets a healthy connection");
	}

	db.execute("DROP TABLE IF EXISTS mysql_db_test");
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
