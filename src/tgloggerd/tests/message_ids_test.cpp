// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * message_ids_test -- which TDLib message ids are stored, and as what
 * (MessageIds.hpp), with the id shapes seen in production.
 */
#include <tgloggerd/MessageIds.hpp>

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
	printf("server messages:\n");
	CHECK(is_server_msg_id(1149528LL << 20) &&
	      to_server_msg_id(1149528LL << 20) == 1149528,
	      "a server id is stored as id >> 20");
	CHECK(is_server_msg_id(1LL << 20) && to_server_msg_id(1LL << 20) == 1,
	      "message 1 too");

	printf("messages that exist only in TDLib:\n");
	CHECK(!is_server_msg_id(2),
	      "the first local message of an empty chat (2) is not stored");
	CHECK(!is_server_msg_id((70LL << 20) | 2) &&
	      !is_server_msg_id((1324LL << 20) | 2),
	      "local ids after a server message (s << 20 | 2) are not");
	CHECK(!is_server_msg_id((1LL << 31) | 2),
	      "nor a local id above 2^31");
	CHECK(!is_server_msg_id((5LL << 20) | 1),
	      "nor a message still being sent (a temporary id)");
	CHECK(!is_server_msg_id(0), "nor no id at all");

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
