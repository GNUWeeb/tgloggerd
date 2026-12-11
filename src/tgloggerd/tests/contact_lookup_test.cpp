// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * contact_lookup_test -- ContactLookup over a fake Telegram and a fake
 * journal: a removal that fails on the daemon's side but still lands at
 * Telegram must never lose the contact.
 */
#include <tgloggerd/ContactLookup.hpp>

#include <atomic>
#include <chrono>
#include <cstdio>
#include <map>
#include <mutex>
#include <string>
#include <vector>

using namespace tgloggerd;
using namespace std::chrono_literals;
using Kind = ContactError::Kind;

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
 * Telegram as TDLib shows it. With timeout_remove, removeContact throws
 * Timeout but the removal still lands, after land_after more getUser
 * calls, as a query TDLib kept running does.
 */
struct FakeTelegram : ContactTelegram {
	std::mutex	mu;
	bool		is_contact = true;
	bool		timeout_remove = false;
	int		land_after = -1;	/* getUser calls until it lands */
	int		adds = 0;
	int		shared = 0;	/* adds that shared the number */
	std::vector<std::string> calls;

	ContactUserState getUser(int64_t) override
	{
		std::lock_guard<std::mutex> lk(mu);
		calls.push_back("getUser");
		if (land_after >= 0 && land_after-- == 0)
			is_contact = false; /* the delayed removal lands */
		ContactUserState s;
		s.is_contact = is_contact;
		s.first_name = is_contact ? "Saved" : "Own";
		s.last_name = is_contact ? "Label" : "Name";
		s.phone_number = "123";
		return s;
	}
	/* As TDLib answers for a contact: the exception is never needed. */
	FullInfo getFullInfo(int64_t) override { return FullInfo{}; }
	void removeContact(int64_t) override
	{
		std::lock_guard<std::mutex> lk(mu);
		calls.push_back("remove");
		if (timeout_remove)
			throw ContactError(Kind::Timeout,
					   "504 TDLib request timed out");
		is_contact = false;
	}
	void addContact(const ContactRecord &c) override
	{
		std::lock_guard<std::mutex> lk(mu);
		calls.push_back("add");
		adds++;
		if (c.share_phone_number)
			shared++;
		is_contact = true;
	}
};

struct FakeJournal : ContactJournal {
	std::mutex			mu;
	std::map<int64_t, ContactRecord> rows;
	std::vector<std::string>	*calls = nullptr;

	void insert(const ContactRecord &c) override
	{
		std::lock_guard<std::mutex> lk(mu);
		rows[c.user_id] = c;
	}
	void markRemoved(int64_t) override {}
	void noteFailure(int64_t, const std::string &) override {}
	void erase(int64_t id) override
	{
		std::lock_guard<std::mutex> lk(mu);
		rows.erase(id);
		if (calls)
			calls->push_back("erase");
	}
	std::vector<ContactRecord> pending(void) override
	{
		std::lock_guard<std::mutex> lk(mu);
		std::vector<ContactRecord> v;
		for (auto &kv : rows)
			v.push_back(kv.second);
		return v;
	}
};

static ContactLookup::Config fastConfig(void)
{
	ContactLookup::Config cfg;
	cfg.min_interval = 0s;
	cfg.name_wait = 500ms;
	cfg.name_poll = 10ms;
	cfg.removal_settle = 2000ms;
	return cfg;
}

static size_t lastIndex(const std::vector<std::string> &v,
			const std::string &s)
{
	size_t at = (size_t)-1;
	for (size_t i = 0; i < v.size(); i++)
		if (v[i] == s)
			at = i;
	return at;
}

int main(void)
{
	printf("a normal lookup:\n");
	{
		FakeTelegram tg;
		FakeJournal j;
		std::optional<models::Name> stored;
		ContactLookup lu(tg, j, [&](int64_t, const models::Name &n) {
			stored = n;
		}, fastConfig(), nullptr);
		auto r = lu.lookup(7);
		CHECK(r.own_name.first == "Own" && stored.has_value(),
		      "the own name is looked up and stored");
		CHECK(tg.is_contact && tg.adds == 1 && j.rows.empty(),
		      "the contact is back and the journal row is gone");
		CHECK(tg.shared == 0,
		      "the re-add does not share the account's phone number");
	}

	printf("a journal row from before, asking to share the number:\n");
	{
		FakeTelegram tg;
		tg.is_contact = false;
		FakeJournal j;
		ContactRecord old;
		old.user_id = 9;
		old.share_phone_number = true;
		j.rows[9] = old;
		ContactLookup lu(tg, j, [](int64_t, const models::Name &) {},
				 fastConfig(), nullptr);
		lu.restorePending();
		CHECK(tg.adds == 1 && tg.shared == 0,
		      "the restore re-adds it without sharing the number");
	}

	printf("a removal that times out but still lands:\n");
	{
		FakeTelegram tg;
		tg.timeout_remove = true;
		FakeJournal j;
		j.calls = &tg.calls;
		ContactLookup lu(tg, j, [](int64_t, const models::Name &) {},
				 fastConfig(), nullptr);
		/*
		 * The first getUser is the lookup's own check; the removal
		 * then lands on the third one after the failure.
		 */
		bool threw = false;
		{
			std::lock_guard<std::mutex> lk(tg.mu);
			tg.land_after = 3;
		}
		try {
			lu.lookup(7);
		} catch (const ContactError &e) {
			threw = true;
			printf("  (threw: %s)\n", e.what());
		}
		CHECK(threw, "the lookup reports the failed removal");
		CHECK(tg.is_contact, "the contact is there at the end");
		CHECK(tg.adds == 1 &&
		      lastIndex(tg.calls, "add") > lastIndex(tg.calls, "remove"),
		      "it was added back after the removal landed");
		CHECK(j.rows.empty() &&
		      lastIndex(tg.calls, "erase") > lastIndex(tg.calls, "add"),
		      "the journal row went only after the re-add");
	}

	printf("a removal that times out and is not seen to land:\n");
	{
		FakeTelegram tg;
		tg.timeout_remove = true; /* never lands within the settle */
		FakeJournal j;
		auto cfg = fastConfig();
		cfg.removal_settle = 200ms;
		ContactLookup lu(tg, j, [](int64_t, const models::Name &) {},
				 cfg, nullptr);
		try {
			lu.lookup(7);
		} catch (const ContactError &) {
		}
		CHECK(tg.is_contact && tg.adds == 1,
		      "after the settle time it is added back anyway");
		CHECK(j.rows.empty(), "and the row goes");
	}

	printf("a stop while waiting for the removal to land:\n");
	{
		FakeTelegram tg;
		tg.timeout_remove = true;
		FakeJournal j;
		auto cfg = fastConfig();
		cfg.removal_settle = 60000ms;
		ContactLookup lu(tg, j, [](int64_t, const models::Name &) {},
				 cfg, nullptr);
		std::thread stopper([&] {
			std::this_thread::sleep_for(200ms);
			lu.stop();
		});
		const auto t0 = std::chrono::steady_clock::now();
		try {
			lu.lookup(7);
		} catch (const ContactError &) {
		}
		stopper.join();
		const auto ms = std::chrono::duration_cast<
			std::chrono::milliseconds>(
				std::chrono::steady_clock::now() - t0).count();
		CHECK(ms < 5000, "the lookup ends soon after the stop");
		CHECK(tg.adds == 1 && j.rows.size() == 1,
		      "it re-adds, and keeps the row for the restore at start");
	}

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
