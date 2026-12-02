// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#include "Shutdown.hpp"

#include <atomic>
#include <thread>

namespace tgloggerd {

namespace {

std::chrono::milliseconds since(std::chrono::steady_clock::time_point t)
{
	return std::chrono::duration_cast<std::chrono::milliseconds>(
		std::chrono::steady_clock::now() - t);
}

} /* namespace */

ShutdownReport runShutdown(const ShutdownSteps &s, const ShutdownBounds &b)
{
	using clock = std::chrono::steady_clock;
	ShutdownReport r;

	/*
	 * 1. Stop the TDLib users while answers keep coming. Past the bound,
	 * close TDLib under them: their pending requests fail at once and the
	 * stops can finish (their other waits, such as a database that is
	 * down, are bounded on their own).
	 */
	auto t = clock::now();
	std::atomic<bool> users_done{ false };
	std::thread users([&] {
		s.stop_users();
		users_done = true;
	});
	bool closed_early = false;
	while (!users_done) {
		if (!closed_early && since(t) >= b.users) {
			s.close();
			closed_early = true;
			r.users_cut = true;
		}
		s.pump();
	}
	users.join();
	r.users = since(t);

	/* 2. Close, and process what TDLib delivers until it is closed. */
	t = clock::now();
	if (!closed_early)
		s.close();
	while (!s.closed() && since(t) < b.close)
		s.pump();
	r.close_timed_out = !s.closed();
	r.close = since(t);

	/* 3 and 4. */
	t = clock::now();
	s.flush();
	s.drain();
	r.flush_drain = since(t);
	return r;
}

} /* namespace tgloggerd */
