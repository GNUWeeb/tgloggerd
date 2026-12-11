// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * recent_deletes_test -- the Discord forwarder's set of recently deleted
 * messages (RecentDeletes.hpp): a message stays in it for kTtl seconds.
 */
#include <tgloggerd/RecentDeletes.hpp>

#include <cstdio>

using namespace tgloggerd;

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

int main(void)
{
	const int64_t t = 1800000000;
	RecentDeletes rd;
	rd.mark(-100, 5, t);
	CHECK(rd.contains(-100, 5, t + 1), "a deleted message is in it");
	CHECK(!rd.contains(-100, 6, t + 1) && !rd.contains(-101, 5, t + 1),
	      "another message or chat is not");
	CHECK(rd.contains(-100, 5, t + RecentDeletes::kTtl - 1) &&
	      !rd.contains(-100, 5, t + RecentDeletes::kTtl),
	      "it stays for kTtl seconds");
	rd.mark(-100, 7, t + RecentDeletes::kTtl + 1);
	CHECK(rd.size() == 1, "expired ones are swept when another is marked");
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
