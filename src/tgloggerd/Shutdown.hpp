// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD__SHUTDOWN_HPP
#define TGLOGGERD__SHUTDOWN_HPP

#include <chrono>
#include <functional>

namespace tgloggerd {

/*
 * The steps of the daemon's stop, in the order runShutdown() takes them.
 * TDLib's answers and updates reach the process only through pump() (one
 * TDLib::loop() call), which must keep running on the calling thread while
 * anything still waits for TDLib:
 *
 *  1. stop_users, on a helper thread, stops everything that calls TDLib
 *     (contact lookups, the internal API, the fetcher, the janitor, the
 *     stills worker) while this thread keeps pumping, so their calls are
 *     answered: a running lookup re-adds its contact, a handler gets its
 *     reply. If they are not done within the users bound, close() is
 *     called early, which fails every pending TDLib request at once.
 *  2. close() closes TDLib; pumping goes on until closed() (TDLib's
 *     authorizationStateClosed), within the close bound, so the updates
 *     TDLib still delivers while closing (new messages, deletions) are
 *     processed rather than discarded.
 *  3. flush() writes the coalesced interaction counts held for the next
 *     periodic flush.
 *  4. drain() drains the worker pools (files, then serial, then the rest).
 */
struct ShutdownSteps {
	std::function<void()>	pump;
	std::function<void()>	stop_users;
	std::function<void()>	close;
	std::function<bool()>	closed;
	std::function<void()>	flush;
	std::function<void()>	drain;
};

struct ShutdownBounds {
	std::chrono::milliseconds	users{ 20000 };
	std::chrono::milliseconds	close{ 15000 };
};

/* What the stop took, for the log line that ends it. */
struct ShutdownReport {
	std::chrono::milliseconds	users{ 0 };
	std::chrono::milliseconds	close{ 0 };
	std::chrono::milliseconds	flush_drain{ 0 };
	/* The users bound passed: TDLib was closed under them. */
	bool				users_cut = false;
	/* TDLib did not report closed within the close bound. */
	bool				close_timed_out = false;
};

ShutdownReport runShutdown(const ShutdownSteps &s, const ShutdownBounds &b);

} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__SHUTDOWN_HPP */
