// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * mysql_db_test -- the MySQL wrapper's error classes and its retry policy
 * against a real server: TGL_TEST_MYSQL_HOST, _PORT, _USER, _PASSWORD and
 * _DB name a throwaway database (the test creates and drops its own
 * table). A server restart is played by a TCP forwarder on loopback that
 * refuses connections for a while and drops the ones it carries. Skipped
 * (exit 77) when TGL_TEST_MYSQL_HOST is unset.
 */
#include <mysql/Database.hpp>

#include <cppconn/connection.h>
#include <cppconn/resultset.h>
#include <cppconn/statement.h>

#include <atomic>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include <arpa/inet.h>
#include <netdb.h>
#include <netinet/in.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>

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

/*
 * A TCP forwarder from 127.0.0.1:<port> to the test server. start() listens
 * on the same port every time; stop() closes the listener and every
 * connection it carries, as a server restart does. While stopped, a
 * connect is refused.
 */
class Forwarder {
public:
	Forwarder(const std::string &host, uint16_t port)
	{
		addrinfo hints{}, *res = nullptr;
		hints.ai_family = AF_INET;
		hints.ai_socktype = SOCK_STREAM;
		if (getaddrinfo(host.c_str(), std::to_string(port).c_str(),
				&hints, &res) == 0 && res) {
			std::memcpy(&up_, res->ai_addr, sizeof(up_));
			freeaddrinfo(res);
		}
		/* Pick a free port once and keep it. */
		int s = socket(AF_INET, SOCK_STREAM, 0);
		sockaddr_in a{};
		a.sin_family = AF_INET;
		a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
		bind(s, (sockaddr *)&a, sizeof(a));
		socklen_t len = sizeof(a);
		getsockname(s, (sockaddr *)&a, &len);
		port_ = ntohs(a.sin_port);
		close(s);
	}
	~Forwarder(void) { stop(); }

	uint16_t port(void) const { return port_; }

	void start(void)
	{
		lfd_ = socket(AF_INET, SOCK_STREAM, 0);
		int one = 1;
		setsockopt(lfd_, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));
		sockaddr_in a{};
		a.sin_family = AF_INET;
		a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
		a.sin_port = htons(port_);
		if (bind(lfd_, (sockaddr *)&a, sizeof(a)) != 0 ||
		    listen(lfd_, 16) != 0)
			printf("  (forwarder: cannot listen: %s)\n",
			       strerror(errno));
		running_ = true;
		acceptor_ = std::thread([this] { acceptLoop(); });
	}

	void stop(void)
	{
		if (!running_)
			return;
		running_ = false;
		shutdown(lfd_, SHUT_RDWR);
		close(lfd_);
		acceptor_.join();
		{
			std::lock_guard<std::mutex> lk(mu_);
			for (int fd : fds_)
				shutdown(fd, SHUT_RDWR);
		}
		for (auto &t : pipes_)
			t.join();
		pipes_.clear();
		for (int fd : fds_)
			close(fd);
		fds_.clear();
	}

private:
	void acceptLoop(void)
	{
		while (running_) {
			int c = accept(lfd_, nullptr, nullptr);
			if (c < 0)
				return;
			int u = socket(AF_INET, SOCK_STREAM, 0);
			if (connect(u, (sockaddr *)&up_, sizeof(up_)) != 0) {
				close(c);
				close(u);
				continue;
			}
			std::lock_guard<std::mutex> lk(mu_);
			fds_.push_back(c);
			fds_.push_back(u);
			pipes_.emplace_back([this, c, u] { pump(c, u); });
		}
	}

public:
	/*
	 * Cut the connection right after carrying the client's next write to
	 * the server. The connection is TLS, so the COMMIT cannot be seen by
	 * its bytes: a test arms this when the next thing the client sends is
	 * the COMMIT, which the server then gets while its answer is lost.
	 */
	std::atomic<bool>	cut_after_next_write{ false };
	std::atomic<int>	cuts{ 0 };

private:
	void pump(int a, int b)
	{
		char buf[16384];
		pollfd p[2] = { { a, POLLIN, 0 }, { b, POLLIN, 0 } };
		for (;;) {
			if (poll(p, 2, 200) < 0)
				return;
			for (int i = 0; i < 2; i++) {
				if (!(p[i].revents & (POLLIN | POLLHUP | POLLERR)))
					continue;
				ssize_t n = read(p[i].fd, buf, sizeof(buf));
				if (n <= 0 ||
				    write(p[1 - i].fd, buf, (size_t)n) != n) {
					shutdown(a, SHUT_RDWR);
					shutdown(b, SHUT_RDWR);
					return;
				}
				/* i == 0: from the client to the server. */
				if (i == 0 && cut_after_next_write.exchange(false)) {
					cuts++;
					/* Let the server read it first. */
					std::this_thread::sleep_for(
						std::chrono::milliseconds(200));
					shutdown(a, SHUT_RDWR);
					shutdown(b, SHUT_RDWR);
					return;
				}
			}
		}
	}

	sockaddr_in			up_{};
	uint16_t			port_ = 0;
	int				lfd_ = -1;
	std::atomic<bool>		running_{ false };
	std::thread			acceptor_;
	std::mutex			mu_;
	std::vector<int>		fds_;
	std::vector<std::thread>	pipes_;
};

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

	printf("the pool hands out the connection returned last:\n");
	{
		mysql::ConnectionPool pool(cfg);
		auto connId = [](sql::Connection *c) {
			std::unique_ptr<sql::Statement> st(c->createStatement());
			std::unique_ptr<sql::ResultSet> rs(
				st->executeQuery("SELECT CONNECTION_ID()"));
			return rs->next() ? rs->getUInt64(1) : 0;
		};
		auto a = pool.acquire();
		auto b = pool.acquire();
		const uint64_t ida = connId(a.get()), idb = connId(b.get());
		pool.release(std::move(a));
		pool.release(std::move(b));
		auto c = pool.acquire();
		CHECK(ida != idb && connId(c.get()) == idb,
		      "B, released after A, is reused first (no idle ping)");
		pool.release(std::move(c));
	}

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

	printf("no retry policy: the first error is thrown:\n");
	{
		Forwarder fwd(cfg.host, cfg.port);
		mysql::Config c = cfg;
		c.host = "127.0.0.1";
		c.port = fwd.port();
		mysql::Database d(c);
		int code = 0;
		bool tr = false, lost = false, dup = false;
		CHECK(throwsError([&] { d.query("SELECT 1"); }, &code, &tr,
				  &lost, &dup) && tr,
		      "a server that is down fails the call at once");
		CHECK(d.retryStats().retries == 0, "and nothing was retried");
	}

	printf("a retry policy rides out a restart:\n");
	{
		Forwarder fwd(cfg.host, cfg.port);
		mysql::Config c = cfg;
		c.host = "127.0.0.1";
		c.port = fwd.port();
		mysql::Database d(c);
		std::atomic<unsigned> waits{ 0 };
		mysql::RetryPolicy rp;
		rp.enabled = true;
		rp.first_backoff = std::chrono::milliseconds(200);
		rp.max_backoff = std::chrono::milliseconds(400);
		rp.on_retry = [&](const mysql::Error &, unsigned,
				  std::chrono::milliseconds) { waits++; };
		d.setRetryPolicy(rp);

		/* Down at first: the transaction waits, then commits. */
		std::thread up([&] {
			std::this_thread::sleep_for(std::chrono::milliseconds(1200));
			fwd.start();
		});
		bool ok = true;
		try {
			d.transaction([&](mysql::Transaction &tx) {
				tx.execute("INSERT INTO mysql_db_test VALUES (10, 10)"
					   " ON DUPLICATE KEY UPDATE v = v + 1");
			});
		} catch (const std::exception &e) {
			ok = false;
			printf("  (threw: %s)\n", e.what());
		}
		up.join();
		CHECK(ok && waits >= 2,
		      "a transaction started while the server is down commits"
		      " once it is back");
		auto r = db.query("SELECT v FROM mysql_db_test WHERE id = 10");
		CHECK(!r.empty() && r[0][0].value_or("") == "10",
		      "exactly once");
		CHECK(d.retryStats().failing_since == 0,
		      "and the spell of failures is over");

		/* A restart under a pooled connection: an autocommit write. */
		fwd.stop();
		waits = 0;
		std::thread back([&] {
			std::this_thread::sleep_for(std::chrono::milliseconds(1500));
			fwd.start();
		});
		std::this_thread::sleep_for(std::chrono::milliseconds(1100));
		ok = true;
		try {
			d.execute("INSERT INTO mysql_db_test VALUES (11, 11)");
		} catch (const std::exception &e) {
			ok = false;
			printf("  (threw: %s)\n", e.what());
		}
		back.join();
		CHECK(ok && waits >= 1,
		      "a write after the restart waits for a new connection");
		r = db.query("SELECT COUNT(*) FROM mysql_db_test WHERE id = 11");
		CHECK(!r.empty() && r[0][0].value_or("") == "1", "and lands once");
		fwd.stop();
	}

	printf("a retry policy re-runs a transaction that lost its connection:\n");
	{
		mysql::Database d(cfg);
		mysql::RetryPolicy rp;
		rp.enabled = true;
		rp.first_backoff = std::chrono::milliseconds(100);
		d.setRetryPolicy(rp);
		int runs = 0;
		bool ok = true;
		try {
			d.transaction([&](mysql::Transaction &tx) {
				runs++;
				tx.execute("INSERT INTO mysql_db_test VALUES (12, 12)");
				if (runs == 1) {
					auto id = tx.query("SELECT CONNECTION_ID()");
					other.execute("KILL CONNECTION " +
						      id.at(0).at(0).value_or("0"));
				}
				tx.execute("INSERT INTO mysql_db_test VALUES (13, 13)");
			});
		} catch (const std::exception &e) {
			ok = false;
			printf("  (threw: %s)\n", e.what());
		}
		CHECK(ok && runs == 2, "it ran twice and committed");
		auto r = db.query("SELECT COUNT(*) FROM mysql_db_test"
				  " WHERE id IN (12, 13)");
		CHECK(!r.empty() && r[0][0].value_or("") == "2",
		      "with each row once");
	}

	printf("a retry policy does not re-send an autocommit write:\n");
	{
		mysql::Database d(cfg);
		mysql::RetryPolicy rp;
		rp.enabled = true;
		d.setRetryPolicy(rp);
		auto id = d.query("SELECT CONNECTION_ID()");
		/* The pooled connection dies; the write hits it unvalidated. */
		other.execute("KILL CONNECTION " + id.at(0).at(0).value_or("0"));
		int code = 0;
		bool tr = false, lost = false, dup = false;
		bool threw = throwsError([&] {
			d.execute("INSERT INTO mysql_db_test VALUES (14, 14)");
		}, &code, &tr, &lost, &dup);
		auto r = db.query("SELECT COUNT(*) FROM mysql_db_test WHERE id = 14");
		CHECK(!r.empty() && r[0][0].value_or("") == (threw ? "0" : "1"),
		      "it is sent at most once");
		printf("  (%s)\n", threw ? "the lost write was surfaced"
				    : "a fresh connection carried it");
	}

	printf("a connection lost during COMMIT is not retried:\n");
	{
		db.execute("INSERT INTO mysql_db_test VALUES (20, 0)");
		Forwarder fwd(cfg.host, cfg.port);
		fwd.start();
		mysql::Config c = cfg;
		c.host = "127.0.0.1";
		c.port = fwd.port();
		mysql::Database d(c);
		mysql::RetryPolicy rp;
		rp.enabled = true;
		rp.first_backoff = std::chrono::milliseconds(100);
		d.setRetryPolicy(rp);
		int runs = 0;
		bool in_doubt = false, transient = true;
		std::string what;
		try {
			d.transaction([&](mysql::Transaction &tx) {
				runs++;
				tx.execute("UPDATE mysql_db_test SET v = v + 1"
					   " WHERE id = 20");
				/* What the client sends next is the COMMIT.
				 * Only the first run is cut: a re-run would
				 * then commit and double the increment. */
				if (runs == 1)
					fwd.cut_after_next_write = true;
			});
		} catch (const mysql::Error &e) {
			in_doubt = e.inDoubt();
			transient = e.transient();
			what = e.what();
		}
		fwd.cut_after_next_write = false;
		printf("  (%s)\n", what.c_str());
		CHECK(fwd.cuts == 1, "the forwarder cut it after the COMMIT");
		CHECK(in_doubt && !transient,
		      "the error is CommitInDoubt, not transient");
		CHECK(runs == 1, "the transaction ran once, not again");
		auto r = db.query("SELECT v FROM mysql_db_test WHERE id = 20");
		const std::string v = r.empty() ? "" : r[0][0].value_or("");
		CHECK(v == "0" || v == "1", "so the increment applied at most once");
		printf("  (v = %s: the server %s the commit)\n", v.c_str(),
		       v == "1" ? "made" : "did not make");
		CHECK(d.query("SELECT 1").size() == 1,
		      "and the next call gets a fresh connection");
		fwd.stop();
	}

	printf("give_up ends a wait:\n");
	{
		mysql::Config c = cfg;
		c.host = "127.0.0.1";
		c.port = 1;
		mysql::Database d(c);
		std::atomic<bool> stop{ false };
		mysql::RetryPolicy rp;
		rp.enabled = true;
		rp.first_backoff = std::chrono::milliseconds(5000);
		rp.give_up = [&] { return stop.load(); };
		d.setRetryPolicy(rp);
		std::thread t([&] {
			std::this_thread::sleep_for(std::chrono::milliseconds(300));
			stop = true;
		});
		const auto t0 = std::chrono::steady_clock::now();
		int code = 0;
		bool tr = false, lost = false, dup = false;
		bool threw = throwsError([&] { d.query("SELECT 1"); }, &code,
					 &tr, &lost, &dup);
		const auto ms = std::chrono::duration_cast<
			std::chrono::milliseconds>(
				std::chrono::steady_clock::now() - t0).count();
		t.join();
		CHECK(threw && tr && ms < 1500,
		      "the call throws soon after give_up, mid-backoff");
		CHECK(d.retryStats().given_up == 1, "and it is counted");
		printf("  (%lld ms)\n", (long long)ms);
	}

	db.execute("DROP TABLE IF EXISTS mysql_db_test");
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
