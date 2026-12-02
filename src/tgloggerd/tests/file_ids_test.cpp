// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * file_ids_test -- the document a TDLib remote or unique id names
 * (FileIds.hpp), over ids built here the way TDLib builds them.
 */
#include <tgloggerd/FileIds.hpp>
#include "file_id_encode.hpp"

#include <cstdio>
#include <string>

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
	const int64_t A = 6086727222670926916LL, B = 6086727222670927020LL;

	printf("remote ids:\n");
	CHECK(remoteDocId(remote(3, A)) == A, "without a file reference");
	bool all = true;
	for (int len : { 0, 1, 2, 3, 4, 5, 37, 252, 253, 254, 255, 300 })
		all = all && remoteDocId(remote(4, B, len)) == B;
	CHECK(all, "with a file reference of any length and padding");
	CHECK(remoteDocId(remote(1, 0x100000000LL, 10)) == 0x100000000LL,
	      "an id with runs of zero bytes");
	CHECK(remoteDocId(remote(1, -5, 10)) == -5, "a negative id");
	CHECK(!remoteDocId(remote(3, A, 10, true)), "a web location has none");
	CHECK(!remoteDocId("") && !remoteDocId("x") &&
	      !remoteDocId("file_ext_db_test:a") && !remoteDocId("AAAA"),
	      "garbage has none");

	printf("unique ids:\n");
	CHECK(uniqueDocId(unique(2, A)) == A, "a document");
	CHECK(uniqueDocId(unique(1, B)) == B, "a photo");
	CHECK(!uniqueDocId(unique(7, A)), "another type has none");
	CHECK(!uniqueDocId("") && !uniqueDocId("not base64!"),
	      "garbage has none");

	printf("one file object's two ids:\n");
	CHECK(!fileIdsDisagree(remote(3, A, 20), unique(2, A)),
	      "the same document agree");
	CHECK(fileIdsDisagree(remote(3, B, 20), unique(2, A)),
	      "another document's unique id disagrees");
	CHECK(!fileIdsDisagree("x", unique(2, A)) &&
	      !fileIdsDisagree(remote(3, A), "y"),
	      "an unreadable id is no evidence");

	printf("a row found only by unique id:\n");
	const std::string uA = unique(2, A);
	CHECK(uniqueMatchHolds(remote(3, A, 30), uA, 0, A, 0),
	      "the same document under a new remote id, sizes unknown");
	CHECK(!uniqueMatchHolds(remote(3, B, 30), uA, 1000, A, 1000),
	      "another document carrying its unique id, even at equal size");
	CHECK(!uniqueMatchHolds(remote(3, A, 30), uA, 1000, B, 1000),
	      "a row whose unique id is another document's");
	CHECK(uniqueMatchHolds("x", "u", 1000, std::nullopt, 1000) &&
	      uniqueMatchHolds(remote(3, A), "u", 1000, std::nullopt, 1000),
	      "unreadable ids: equal known sizes");
	CHECK(!uniqueMatchHolds("x", "u", 1000, std::nullopt, 999),
	      "unreadable ids: other sizes");
	CHECK(!uniqueMatchHolds("x", "u", 0, std::nullopt, 1000) &&
	      !uniqueMatchHolds("x", "u", 1000, std::nullopt, 0),
	      "unreadable ids: a size unknown on either side");

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
