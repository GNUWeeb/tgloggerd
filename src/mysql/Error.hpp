// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef MYSQL__ERROR_HPP
#define MYSQL__ERROR_HPP

#include <stdexcept>
#include <string>

namespace mysql {

/*
 * A failure reported by the server or the client library, with its MySQL
 * error number and SQLSTATE kept, so a caller can tell a passing condition
 * (the server restarting, a deadlock) from a rejected statement. Thrown by
 * Database, Transaction and ConnectionPool::acquire(). Derives from
 * runtime_error, so callers that catch std::exception see it as before.
 */
class Error : public std::runtime_error {
public:
	Error(const std::string &msg, int code, std::string sqlstate)
		: std::runtime_error(msg), code_(code),
		  sqlstate_(std::move(sqlstate))
	{
	}

	int code(void) const { return code_; }
	const std::string &sqlstate(void) const { return sqlstate_; }

	/*
	 * The connection this statement ran on is gone: the server closed it
	 * or dropped it mid-statement. An autocommit statement that fails this
	 * way did not commit, unless only its acknowledgement was lost.
	 */
	bool connectionLost(void) const
	{
		switch (code_) {
		case 2006: /* CR_SERVER_GONE_ERROR */
		case 2013: /* CR_SERVER_LOST */
		case 2055: /* CR_SERVER_LOST_EXTENDED */
		case 4031: /* ER_CLIENT_INTERACTION_TIMEOUT */
			return true;
		default:
			break;
		}
		/* SQLSTATE class "08" is "connection exception". */
		return sqlstate_.size() >= 2 && sqlstate_[0] == '0' &&
		       sqlstate_[1] == '8';
	}

	/*
	 * Worth trying again unchanged: the server is unreachable, restarting
	 * or overloaded, the connection was lost, or the statement lost a
	 * deadlock or a lock wait. A rejected statement (syntax, a constraint,
	 * a duplicate key) is not.
	 */
	bool transient(void) const
	{
		if (in_doubt_)
			return false;
		if (connectionLost())
			return true;
		switch (code_) {
		case 2002: /* CR_CONNECTION_ERROR: no socket */
		case 2003: /* CR_CONN_HOST_ERROR: refused, unreachable */
		case 2005: /* CR_UNKNOWN_HOST: the name does not resolve yet */
		case 1040: /* ER_CON_COUNT_ERROR: too many connections */
		case 1053: /* ER_SERVER_SHUTDOWN */
		case 1205: /* ER_LOCK_WAIT_TIMEOUT */
		case 1213: /* ER_LOCK_DEADLOCK */
			return true;
		default:
			return false;
		}
	}

	/* See CommitInDoubt. */
	bool inDoubt(void) const { return in_doubt_; }

protected:
	bool		in_doubt_ = false;

private:
	int		code_;
	std::string	sqlstate_;
};

/*
 * The connection was lost while a COMMIT was on its way: the server may
 * have made the transaction durable and gone before its answer arrived.
 * Running the transaction again could apply it twice, so this is never
 * transient() and no retry policy re-runs it; the caller learns that one
 * write may be lost, never that it may be doubled.
 */
class CommitInDoubt : public Error {
public:
	CommitInDoubt(const std::string &msg, int code, std::string sqlstate)
		: Error(msg, code, std::move(sqlstate))
	{
		in_doubt_ = true;
	}
};

/*
 * A statement was rejected because it would duplicate a value of a unique
 * key (ER_DUP_ENTRY, 1062). A caller that can resolve the conflict,
 * typically by looking the row up again and retrying, can catch it apart
 * from other errors.
 */
class DuplicateKey : public Error {
public:
	using Error::Error;
};

} /* namespace mysql */

#endif /* #ifndef MYSQL__ERROR_HPP */
