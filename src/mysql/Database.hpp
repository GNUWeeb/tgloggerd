// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Ammar Faizi <ammarfaizi2@gnuweeb.org>
 */
#ifndef MYSQL__DATABASE_HPP
#define MYSQL__DATABASE_HPP

#include <mysql/ConnectionPool.hpp>

#include <string>
#include <vector>
#include <cstdint>
#include <variant>
#include <optional>
#include <atomic>
#include <chrono>
#include <functional>
#include <stdexcept>

#include <mysql/Error.hpp>

namespace sql {
class Connection;
} /* namespace sql */

namespace mysql {

/*
 * A bound query parameter. std::monostate represents SQL NULL. Strings
 * carry both text and binary values (e.g. a BINARY(32) digest).
 */
using Param = std::variant<std::monostate, int64_t, uint64_t, double, std::string>;

/*
 * A single result row: one nullable string per column. Callers convert
 * the textual values to the types they expect.
 */
using Row = std::vector<std::optional<std::string>>;

/*
 * A handle to statements running inside a single transaction, on one
 * connection. Obtained through Database::transaction(). The methods
 * mirror Database's, but all run on the transaction's connection so a
 * group of dependent statements is atomic.
 */
class Transaction {
public:
	uint64_t execute(const std::string &sql,
			 const std::vector<Param> &params = {});
	uint64_t insert(const std::string &sql,
			const std::vector<Param> &params = {});
	std::vector<Row> query(const std::string &sql,
			       const std::vector<Param> &params = {});

private:
	friend class Database;
	explicit Transaction(sql::Connection *conn) : conn_(conn) {}

	sql::Connection *conn_;
};

/*
 * Executes SQL statements against a MySQL server using a ConnectionPool.
 *
 * All statements are prepared and their parameters bound, so callers must
 * never interpolate untrusted values into the SQL text. Errors are
 * reported as std::runtime_error, hiding the underlying JDBC exception
 * type from callers.
 */
/*
 * How a Database rides out a server that is briefly gone (a restart, a
 * deploy): off by default, so a caller that does not ask keeps the old
 * behaviour of surfacing the first error.
 *
 * When enabled, a transient mysql::Error (Error::transient()) is retried
 * with a backoff from first_backoff doubling up to max_backoff, for as long
 * as it takes, unless give_up returns true:
 *
 *  - opening a connection is always retried: nothing was sent yet, so a
 *    retry cannot apply anything twice;
 *  - query() and transaction() are re-run as a whole; a transaction that
 *    failed this way was rolled back by the server, so the caller's fn must
 *    only be safe to run again (an upsert, not a counter it bumps blindly).
 *    A connection lost during COMMIT is not retried: the commit may have
 *    become durable, so it is thrown as CommitInDoubt (Error.hpp);
 *  - execute() and insert() are not re-sent once the statement reached the
 *    server: with a lost connection it may have applied, and an INSERT with
 *    no unique key would be doubled.
 *
 * The retry holds the calling thread, so a single writer thread keeps its
 * order. give_up is checked before every wait and while waiting (every
 * 100 ms), so a process that is stopping can end the wait: the error is
 * then thrown as usual. on_retry is called before each wait, for logging.
 */
struct RetryPolicy {
	bool				enabled = false;
	std::chrono::milliseconds	first_backoff{ 500 };
	std::chrono::milliseconds	max_backoff{ 5000 };
	std::function<bool()>		give_up;
	/* The error, the attempt (1 = the first retry), time waited so far. */
	std::function<void(const Error &, unsigned,
			   std::chrono::milliseconds)> on_retry;
};

class Database {
public:
	explicit Database(const Config &cfg);
	~Database(void);

	/* Set before the Database is used by more than one thread. */
	void setRetryPolicy(RetryPolicy policy);

	struct RetryStats {
		uint64_t	retries = 0;	/* waits so far */
		uint64_t	given_up = 0;	/* errors thrown on give_up */
		/* Unix time a call first waited in the current spell of
		 * failures; 0 when the last call succeeded. */
		int64_t		failing_since = 0;
	};
	RetryStats retryStats(void) const;

	Database(const Database &) = delete;
	Database &operator=(const Database &) = delete;

	/* Run an INSERT/UPDATE/DELETE/DDL; returns the affected row count. */
	uint64_t execute(const std::string &sql,
			 const std::vector<Param> &params = {});

	/* Run an INSERT; returns the generated AUTO_INCREMENT id. */
	uint64_t insert(const std::string &sql,
			const std::vector<Param> &params = {});

	/* Run a SELECT; returns all rows. */
	std::vector<Row> query(const std::string &sql,
			       const std::vector<Param> &params = {});

	/*
	 * Run a group of dependent statements atomically. fn receives a
	 * Transaction bound to a single connection; the transaction is
	 * committed if fn returns normally and rolled back (and the error
	 * rethrown) if fn throws. With a retry policy, a transient failure
	 * runs fn again from the start (see RetryPolicy).
	 */
	void transaction(const std::function<void(Transaction &)> &fn);

private:
	std::unique_ptr<sql::Connection> acquire(void);
	void transactionOnce(const std::function<void(Transaction &)> &fn);
	template <class F> auto retrying(bool whole, F &&fn) -> decltype(fn());
	bool waitBeforeRetry(const Error &e, unsigned attempt,
			     std::chrono::steady_clock::time_point start,
			     std::chrono::milliseconds &backoff);

	ConnectionPool		pool_;
	RetryPolicy		policy_;
	std::atomic<uint64_t>	retries_{ 0 };
	std::atomic<uint64_t>	given_up_{ 0 };
	std::atomic<int64_t>	failing_since_{ 0 };
};

} /* namespace mysql */

#endif /* #ifndef MYSQL__DATABASE_HPP */
