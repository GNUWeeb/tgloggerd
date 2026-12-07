// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD__STATUS_API_HPP
#define TGLOGGERD__STATUS_API_HPP

#include "BlobPublish.hpp"
#include "InternalApi.hpp"
#include "TDLib.hpp"

#include <functional>

namespace tgloggerd {

/* The database side of the status: how the writers ride out outages. */
struct DbStatus {
	uint64_t	retries = 0;	/* waits for the server since start */
	uint64_t	given_up = 0;	/* calls that gave up (at a stop) */
	int64_t		failing_since = 0; /* unix time; 0 when healthy */
	size_t		serial_queue = 0; /* write jobs queued, not started */
};

/*
 * Register GET /v1/status (docs/internal-api.md): the TDLib client's
 * state and since when, how blobs were published (store), and the
 * database writers (db). The callbacks run on a handler thread for every
 * request, so they must be cheap and thread-safe (TDLib::status(),
 * blob::counters() and the DB's retry counters are); they must outlive
 * the API.
 */
void registerStatusApi(InternalApi &api,
		       std::function<TDLib::Status()> status,
		       std::function<blob::Counters()> store,
		       std::function<DbStatus()> db);

} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__STATUS_API_HPP */
