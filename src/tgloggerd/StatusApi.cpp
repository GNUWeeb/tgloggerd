// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#include "StatusApi.hpp"

namespace tgloggerd {

void registerStatusApi(InternalApi &api,
		       std::function<TDLib::Status()> status,
		       std::function<blob::Counters()> store)
{
	api.route("GET", "/v1/status",
		  [status = std::move(status), store = std::move(store)](
			  const InternalApi::Request &) {
		TDLib::Status st = status();
		const blob::Counters pub = store();

		InternalApi::Response r;
		r.body = {
			{ "tdlib", TDLib::stateName(st.state) },
			{ "since", st.since },
			{ "account", nullptr },
			{ "store", {
				{ "cloned", pub.cloned },
				{ "copied", pub.copied },
				{ "skipped", pub.skipped },
				{ "replaced", pub.replaced },
				{ "failed", pub.failed },
			} },
		};
		if (st.account_user_id != 0)
			r.body["account"] = { { "user_id", st.account_user_id } };
		return r;
	});
}

} /* namespace tgloggerd */
