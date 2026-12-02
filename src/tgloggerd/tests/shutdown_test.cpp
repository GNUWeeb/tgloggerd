// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * shutdown_test -- the order and the bounds of the daemon's stop
 * (runShutdown), over a fake TDLib whose answers arrive only through
 * pump(), as TDLib's do through TDLib::loop().
 */
#include <tgloggerd/Shutdown.hpp>

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdio>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

using namespace tgloggerd;
using namespace std::chrono_literals;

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

/*
 * A stand-in for TDLib: a request is answered by the pump() call after it
 * was made, and fails at once after close(). closed() turns true a few
 * pumps after close(), unless never_closes.
 */
struct FakeTd {
	std::mutex			mu;
	std::condition_variable		cv;
	int				pending = 0;
	int				answered = 0;
	bool				is_closing = false;
	int				pumps_after_close = 0;
	int				pumps = 0;
	bool				never_closes = false;
	bool				never_answers = false;
	std::vector<std::string>	log;

	void note(const std::string &s)
	{
		std::lock_guard<std::mutex> lk(mu);
		if (log.empty() || log.back() != s)
			log.push_back(s);
	}

	/* A TDLib call from another thread: true when answered. */
	bool request(void)
	{
		std::unique_lock<std::mutex> lk(mu);
		if (is_closing)
			return false;
		pending++;
		const int want = answered + pending;
		cv.wait(lk, [&] { return answered >= want || is_closing; });
		pending--;
		return answered >= want;
	}

	void pump(void)
	{
		std::this_thread::sleep_for(5ms);
		std::lock_guard<std::mutex> lk(mu);
		pumps++;
		if (!never_answers)
			answered += pending;
		if (is_closing)
			pumps_after_close++;
		cv.notify_all();
		if (log.empty() || log.back() != "pump")
			log.push_back("pump");
	}

	void close(void)
	{
		std::lock_guard<std::mutex> lk(mu);
		is_closing = true;
		cv.notify_all();
		log.push_back("close");
	}

	bool closed(void)
	{
		std::lock_guard<std::mutex> lk(mu);
		return is_closing && !never_closes && pumps_after_close >= 3;
	}
};

static size_t indexOf(const std::vector<std::string> &v, const std::string &s)
{
	for (size_t i = 0; i < v.size(); i++)
		if (v[i] == s)
			return i;
	return (size_t)-1;
}

static ShutdownSteps steps(FakeTd &td, std::function<void()> users,
			   int *closes)
{
	ShutdownSteps s;
	s.pump = [&td] { td.pump(); };
	s.stop_users = std::move(users);
	s.close = [&td, closes] {
		(*closes)++;
		td.close();
	};
	s.closed = [&td] { return td.closed(); };
	s.flush = [&td] { td.note("flush"); };
	s.drain = [&td] { td.note("drain"); };
	return s;
}

int main(void)
{
	printf("stopping users whose calls need TDLib's answers:\n");
	{
		FakeTd td;
		int closes = 0;
		bool readded = false;
		auto s = steps(td, [&] {
			/* A lookup re-adding its contact, then the API. */
			readded = td.request() && td.request();
			td.note("users stopped");
		}, &closes);
		ShutdownBounds b;
		b.users = 5000ms;
		b.close = 5000ms;
		auto r = runShutdown(s, b);
		CHECK(readded, "their calls are answered while they stop");
		CHECK(!r.users_cut && closes == 1,
		      "within the bound, TDLib is closed once, afterwards");
		const auto &l = td.log;
		CHECK(indexOf(l, "users stopped") < indexOf(l, "close") &&
		      indexOf(l, "close") < indexOf(l, "flush") &&
		      indexOf(l, "flush") < indexOf(l, "drain"),
		      "users, close, flush, drain, in that order");
		CHECK(td.pumps_after_close >= 3 && !r.close_timed_out,
		      "TDLib is pumped until it reports closed");
	}

	printf("users that stay stuck on TDLib:\n");
	{
		FakeTd td;
		td.never_answers = true;
		int closes = 0;
		bool answered = true;
		auto s = steps(td, [&] { answered = td.request(); }, &closes);
		ShutdownBounds b;
		b.users = 200ms;
		b.close = 5000ms;
		const auto t0 = std::chrono::steady_clock::now();
		auto r = runShutdown(s, b);
		const auto ms = std::chrono::duration_cast<
			std::chrono::milliseconds>(
				std::chrono::steady_clock::now() - t0).count();
		CHECK(r.users_cut && !answered,
		      "past the bound, TDLib is closed under them and"
		      " their call fails");
		CHECK(closes == 1, "and it is not closed a second time");
		CHECK(r.users.count() >= 200 && ms < 3000,
		      "the stop still ends");
		CHECK(indexOf(td.log, "drain") != (size_t)-1,
		      "and the pools are drained");
	}

	printf("TDLib that never reports closed:\n");
	{
		FakeTd td;
		td.never_closes = true;
		int closes = 0;
		auto s = steps(td, [] {}, &closes);
		ShutdownBounds b;
		b.users = 1000ms;
		b.close = 200ms;
		auto r = runShutdown(s, b);
		CHECK(r.close_timed_out && r.close.count() >= 200 &&
		      r.close.count() < 2000,
		      "the close pump gives up at its bound");
		CHECK(indexOf(td.log, "flush") < indexOf(td.log, "drain") &&
		      indexOf(td.log, "drain") != (size_t)-1,
		      "and the interactions and pools are still flushed");
	}

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
