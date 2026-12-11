// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD__FILE_TOUCHES_HPP
#define TGLOGGERD__FILE_TOUCHES_HPP

#include <cstddef>
#include <cstdint>
#include <ctime>
#include <mutex>
#include <unordered_map>
#include <utility>
#include <vector>

namespace tgloggerd {

/*
 * The files that messages or photos were linked to without a download
 * (an index hit), waiting to have their accessed_at raised
 * (DB::touchFilesAt). A link counts as a use of the file as of the
 * message's own date, so a re-post keeps a file from eviction while a
 * backfill of old messages does not pin files that nobody posts any
 * more. Each file keeps only its newest date, and the set is flushed as
 * one statement once it holds kFlushAt files or kFlushSecs have passed
 * since the last flush, and at stop.
 *
 * Thread-safe; add() is called on the serial worker.
 */
class FileTouches {
public:
	static constexpr size_t kFlushAt = 1000;
	static constexpr time_t kFlushSecs = 60;

	explicit FileTouches(time_t now = std::time(nullptr))
		: last_flush_(now) {}

	/*
	 * Record that file @file_id was used as of @ts (a Unix time; 0 or
	 * later than @now means @now). Returns whether a flush is due.
	 */
	bool add(uint64_t file_id, int64_t ts, time_t now)
	{
		if (file_id == 0)
			return false;
		if (ts <= 0 || ts > (int64_t)now)
			ts = (int64_t)now;
		std::lock_guard<std::mutex> lk(mtx_);
		int64_t &have = pending_[file_id];
		if (ts > have)
			have = ts;
		return pending_.size() >= kFlushAt ||
		       now - last_flush_ >= kFlushSecs;
	}

	/* Take everything pending, as (file id, newest use) pairs. */
	std::vector<std::pair<uint64_t, int64_t>> take(time_t now)
	{
		std::lock_guard<std::mutex> lk(mtx_);
		std::vector<std::pair<uint64_t, int64_t>> out(pending_.begin(),
							      pending_.end());
		pending_.clear();
		last_flush_ = now;
		return out;
	}

	size_t size(void) const
	{
		std::lock_guard<std::mutex> lk(mtx_);
		return pending_.size();
	}

private:
	mutable std::mutex				mtx_;
	std::unordered_map<uint64_t, int64_t>	pending_;
	time_t						last_flush_;
};

} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__FILE_TOUCHES_HPP */
