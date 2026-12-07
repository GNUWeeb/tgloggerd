// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Ammar Faizi <ammarfaizi2@gnuweeb.org>
 */
#include <mysql/Database.hpp>

#include <cppconn/connection.h>
#include <cppconn/statement.h>
#include <cppconn/prepared_statement.h>
#include <cppconn/resultset.h>
#include <cppconn/resultset_metadata.h>
#include <cppconn/exception.h>

#include <ctime>
#include <stdexcept>
#include <thread>

namespace mysql {

namespace {

/* Combine lambdas into a single overload set for std::visit. */
template <class... Ts>
struct overloaded : Ts... { using Ts::operator()...; };
template <class... Ts>
overloaded(Ts...) -> overloaded<Ts...>;

void bind_param(sql::PreparedStatement *ps, unsigned idx, const Param &p)
{
	std::visit(overloaded{
		[&](std::monostate)        { ps->setNull(idx, 0); },
		[&](int64_t v)             { ps->setInt64(idx, v); },
		[&](uint64_t v)            { ps->setUInt64(idx, v); },
		[&](double v)              { ps->setDouble(idx, v); },
		[&](const std::string &v)  { ps->setString(idx, v); },
	}, p);
}

/*
 * Borrows a connection from the pool and returns it on scope exit.
 */
class ScopedConnection {
public:
	ScopedConnection(ConnectionPool &pool,
			 std::unique_ptr<sql::Connection> conn)
		: pool_(pool)
		, conn_(std::move(conn))
	{
	}

	~ScopedConnection(void)
	{
		if (conn_)
			pool_.release(std::move(conn_));
	}

	sql::Connection *get(void) const { return conn_.get(); }

	/*
	 * Give the connection up as dead instead of returning it to the pool.
	 * After this the destructor releases nothing.
	 */
	void discard(void)
	{
		if (conn_)
			pool_.discard(std::move(conn_));
	}

private:
	ConnectionPool			&pool_;
	std::unique_ptr<sql::Connection> conn_;
};

/*
 * Translate a JDBC SQLException into an Error, keeping its error number and
 * SQLSTATE, and throw it. A lost connection (Error::connectionLost()) is told
 * apart from a rejected statement by the callers below: an ordinary error
 * leaves a good connection that goes back to the pool, a lost one must be
 * discarded so a dead connection never circulates.
 */
[[noreturn]] void rethrow_sql(const char *ctx, const sql::SQLException &e)
{
	std::string msg = std::string(ctx) + e.what();
	if (e.getErrorCode() == 1062) /* ER_DUP_ENTRY */
		throw DuplicateKey(msg, e.getErrorCode(), e.getSQLState());
	throw Error(msg, e.getErrorCode(), e.getSQLState());
}

uint64_t do_execute(sql::Connection *conn, const std::string &sql,
		    const std::vector<Param> &params)
{
	try {
		std::unique_ptr<sql::PreparedStatement> ps(
			conn->prepareStatement(sql));
		for (size_t i = 0; i < params.size(); i++)
			bind_param(ps.get(), (unsigned)(i + 1), params[i]);
		return (uint64_t)ps->executeUpdate();
	} catch (sql::SQLException &e) {
		rethrow_sql("MySQL execute failed: ", e);
	}
}

uint64_t do_insert(sql::Connection *conn, const std::string &sql,
		   const std::vector<Param> &params)
{
	try {
		std::unique_ptr<sql::PreparedStatement> ps(
			conn->prepareStatement(sql));
		for (size_t i = 0; i < params.size(); i++)
			bind_param(ps.get(), (unsigned)(i + 1), params[i]);
		ps->executeUpdate();

		std::unique_ptr<sql::Statement> st(conn->createStatement());
		std::unique_ptr<sql::ResultSet> rs(
			st->executeQuery("SELECT LAST_INSERT_ID()"));
		if (rs->next())
			return rs->getUInt64(1);
		return 0;
	} catch (sql::SQLException &e) {
		rethrow_sql("MySQL insert failed: ", e);
	}
}

std::vector<Row> do_query(sql::Connection *conn, const std::string &sql,
			  const std::vector<Param> &params)
{
	try {
		std::unique_ptr<sql::PreparedStatement> ps(
			conn->prepareStatement(sql));
		for (size_t i = 0; i < params.size(); i++)
			bind_param(ps.get(), (unsigned)(i + 1), params[i]);

		std::unique_ptr<sql::ResultSet> rs(ps->executeQuery());
		unsigned cols = rs->getMetaData()->getColumnCount();

		std::vector<Row> out;
		while (rs->next()) {
			Row row;
			row.reserve(cols);
			for (unsigned c = 1; c <= cols; c++) {
				if (rs->isNull(c))
					row.emplace_back(std::nullopt);
				else
					row.emplace_back(rs->getString(c));
			}
			out.push_back(std::move(row));
		}
		return out;
	} catch (sql::SQLException &e) {
		rethrow_sql("MySQL query failed: ", e);
	}
}

} /* namespace */

Database::Database(const Config &cfg)
	: pool_(cfg)
{
}

Database::~Database(void) = default;

void Database::setRetryPolicy(RetryPolicy policy)
{
	policy_ = std::move(policy);
}

Database::RetryStats Database::retryStats(void) const
{
	RetryStats s;
	s.retries = retries_.load();
	s.given_up = given_up_.load();
	s.failing_since = failing_since_.load();
	return s;
}

/*
 * A call's retries nest (a whole transaction re-run around a connection that
 * waits to open): count a call that gave up once, at whichever level gave up
 * first.
 */
namespace {
thread_local bool t_gave_up = false;
thread_local int t_depth = 0;

struct CallDepth {
	CallDepth(void)
	{
		if (t_depth++ == 0)
			t_gave_up = false;
	}
	~CallDepth(void) { t_depth--; }
};
} /* namespace */

/*
 * Before a retry: count it, report it, and sleep the backoff, in 100 ms steps
 * so give_up can end the wait. False when give_up says to stop, in which
 * case the caller throws the error it has.
 */
bool Database::waitBeforeRetry(const Error &e, unsigned attempt,
			       std::chrono::steady_clock::time_point start,
			       std::chrono::milliseconds &backoff)
{
	using namespace std::chrono;
	if (policy_.give_up && policy_.give_up()) {
		if (!t_gave_up)
			given_up_++;
		t_gave_up = true;
		return false;
	}
	retries_++;
	int64_t none = 0;
	failing_since_.compare_exchange_strong(none, (int64_t)time(nullptr));
	if (policy_.on_retry)
		policy_.on_retry(e, attempt, duration_cast<milliseconds>(
						     steady_clock::now() - start));
	const auto until = steady_clock::now() + backoff;
	while (steady_clock::now() < until) {
		if (policy_.give_up && policy_.give_up()) {
			if (!t_gave_up)
				given_up_++;
			t_gave_up = true;
			return false;
		}
		std::this_thread::sleep_for(std::min<milliseconds>(
			milliseconds(100), duration_cast<milliseconds>(
				until - steady_clock::now()) + milliseconds(1)));
	}
	backoff = std::min(backoff * 2, policy_.max_backoff);
	return true;
}

/*
 * Borrow a connection. With a retry policy, a failure to open one is
 * retried: nothing was sent, so nothing can apply twice.
 */
std::unique_ptr<sql::Connection> Database::acquire(void)
{
	CallDepth depth;
	const auto start = std::chrono::steady_clock::now();
	auto backoff = policy_.first_backoff;
	for (unsigned attempt = 1;; attempt++) {
		try {
			auto c = pool_.acquire();
			if (attempt > 1)
				failing_since_ = 0;
			return c;
		} catch (const Error &e) {
			if (!policy_.enabled || !e.transient() ||
			    !waitBeforeRetry(e, attempt, start, backoff))
				throw;
		}
	}
}

/*
 * Run @fn, re-running all of it on a transient error when the policy is on.
 * For reads and whole transactions only (see RetryPolicy).
 */
template <class F>
auto Database::retrying(bool whole, F &&fn) -> decltype(fn())
{
	CallDepth depth;
	const auto start = std::chrono::steady_clock::now();
	auto backoff = policy_.first_backoff;
	for (unsigned attempt = 1;; attempt++) {
		try {
			auto r = fn();
			if (attempt > 1)
				failing_since_ = 0;
			return r;
		} catch (const Error &e) {
			if (!whole || !policy_.enabled || !e.transient() ||
			    !waitBeforeRetry(e, attempt, start, backoff))
				throw;
		}
	}
}

uint64_t Database::execute(const std::string &sql,
			   const std::vector<Param> &params)
{
	/*
	 * A write is not retried automatically. A lost-connection error means
	 * this statement never committed, but retrying still risks a double
	 * apply in the rare case the commit landed and only its acknowledgement
	 * was lost. So the dead connection is discarded -- never handed back to
	 * the pool -- and the error surfaced; the caller's next write runs on a
	 * healthy connection acquire() has validated.
	 */
	ScopedConnection conn(pool_, acquire());
	try {
		return do_execute(conn.get(), sql, params);
	} catch (const Error &e) {
		if (e.connectionLost())
			conn.discard();
		throw;
	}
}

uint64_t Database::insert(const std::string &sql,
			  const std::vector<Param> &params)
{
	/* Same reasoning as execute(): discard on loss, do not re-run a write. */
	ScopedConnection conn(pool_, acquire());
	try {
		return do_insert(conn.get(), sql, params);
	} catch (const Error &e) {
		if (e.connectionLost())
			conn.discard();
		throw;
	}
}

std::vector<Row> Database::query(const std::string &sql,
				 const std::vector<Param> &params)
{
	/*
	 * A read is idempotent, so a lost connection is retried once on a fresh
	 * one. acquire() has already validated the connection it hands out, so a
	 * failure here means it died in the narrow window during the query
	 * itself; the retry gets a healthy connection, and a second loss is
	 * surfaced rather than looped on.
	 */
	return retrying(true, [&] {
		for (int attempt = 0; ; attempt++) {
			ScopedConnection conn(pool_, acquire());
			try {
				return do_query(conn.get(), sql, params);
			} catch (const Error &e) {
				if (!e.connectionLost())
					throw;
				conn.discard();
				if (attempt >= 1)
					throw;
			}
		}
	});
}

void Database::transaction(const std::function<void(Transaction &)> &fn)
{
	/* Re-run as a whole on a transient error, with a retry policy. */
	retrying(true, [&] {
		transactionOnce(fn);
		return 0;
	});
}

void Database::transactionOnce(const std::function<void(Transaction &)> &fn)
{
	ScopedConnection conn(pool_, acquire());
	sql::Connection *c = conn.get();

	/* Roll back after a failure; a connection in an unknown state goes. */
	auto rollback = [&] {
		try {
			c->rollback();
			c->setAutoCommit(true);
		} catch (...) {
			/*
			 * The cleanup itself failed, so the connection's state
			 * is unknown: dead (a loss the error code did not
			 * betray), or alive with autocommit still off -- and a
			 * pooled connection with autocommit off makes every
			 * later write on it silently non-durable. Either way
			 * it must not be pooled. The original failure is what
			 * gets reported.
			 */
			conn.discard();
		}
	};

	/* 1. The statements. Nothing is committed if this fails. */
	try {
		c->setAutoCommit(false);
		Transaction txn(c);
		fn(txn);
	} catch (const Error &e) {
		if (e.connectionLost()) {
			/*
			 * The connection dropped mid-transaction; the server
			 * has already rolled the transaction back, and
			 * rollback() here would only fail again. Discard the
			 * dead connection rather than pool it.
			 */
			conn.discard();
			throw;
		}
		rollback();
		throw;
	} catch (sql::SQLException &e) {
		/* From setAutoCommit(false) itself. */
		const Error err(std::string("MySQL transaction failed: ") +
				e.what(), e.getErrorCode(), e.getSQLState());
		if (err.connectionLost())
			conn.discard();
		else
			rollback();
		throw err;
	} catch (...) {
		rollback();
		throw;
	}

	/*
	 * 2. The commit. A refusal (the server rolled it back) is an ordinary
	 * error. A lost connection is in doubt: the commit may have become
	 * durable before the answer was lost, so it is never retried.
	 */
	try {
		c->commit();
	} catch (sql::SQLException &e) {
		const std::string msg = std::string("MySQL commit failed: ") +
					e.what();
		const Error err(msg, e.getErrorCode(), e.getSQLState());
		if (err.connectionLost()) {
			conn.discard();
			throw CommitInDoubt("MySQL commit outcome unknown (the"
					    " connection was lost during COMMIT;"
					    " not retried): " +
					    std::string(e.what()),
					    e.getErrorCode(), e.getSQLState());
		}
		rollback();
		throw err;
	}

	/*
	 * 3. Committed. A failure to restore autocommit changes nothing about
	 * that, so it is not an error to the caller; the connection, in an
	 * unknown state, is not pooled.
	 */
	try {
		c->setAutoCommit(true);
	} catch (...) {
		conn.discard();
	}
}

uint64_t Transaction::execute(const std::string &sql,
			      const std::vector<Param> &params)
{
	return do_execute(conn_, sql, params);
}

uint64_t Transaction::insert(const std::string &sql,
			     const std::vector<Param> &params)
{
	return do_insert(conn_, sql, params);
}

std::vector<Row> Transaction::query(const std::string &sql,
				    const std::vector<Param> &params)
{
	return do_query(conn_, sql, params);
}

} /* namespace mysql */
