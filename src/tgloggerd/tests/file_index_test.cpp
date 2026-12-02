// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * file_index_test -- which recorded row the in-memory file index
 * (FileIndex.hpp) hands the loop thread for a file, so a message or a
 * photo is linked to it instead of downloaded. A row found only by unique
 * id must be the same document.
 */
#include <tgloggerd/FileIndex.hpp>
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

static models::KnownFile row(uint64_t id, uint64_t size, bool meta = false)
{
	models::KnownFile k{ id, meta };
	k.file_size = size;
	return k;
}

static bool is(const std::optional<models::KnownFile> &k, uint64_t id)
{
	return k.has_value() && k->id == id;
}

int main(void)
{
	const int64_t A = 6086727222670926916LL, B = 6086727222670927020LL;
	const std::string uA = unique(2, A);
	/* Document A in its first message; a re-send of it (new file
	 * reference); document B carrying A's unique id. */
	const std::string rA1 = remote(3, A, 40), rA2 = remote(3, A, 41);
	const std::string rB = remote(3, B, 40);

	printf("recorded in this run (put):\n");
	{
		FileIndex ix;
		ix.put(rA1, uA, row(1, 1000));
		CHECK(is(ix.find(rA2, uA, 1000), 1),
		      "a re-send of the document links to its row");
		CHECK(is(ix.find(rA2, uA, 0), 1),
		      "also with its size unknown");
		CHECK(!ix.find(rB, uA, 1000),
		      "another document carrying its unique id does not,"
		      " even at the same size");
		/* B is downloaded and stored as its own row. */
		ix.put(rB, uA, row(2, 1200));
		CHECK(is(ix.find(rB, uA, 1200), 2) &&
		      is(ix.find(rA2, uA, 1000), 1),
		      "both documents then link to their own rows");
	}

	printf("seeded from the database (load):\n");
	{
		FileIndex::Map by_file, by_unique;
		models::KnownFile a = row(1, 1000);
		a.doc_id = A;
		by_file[rA1] = a;
		by_unique[uA] = a;
		FileIndex ix;
		ix.load(by_file, by_unique);
		CHECK(is(ix.find(rA2, uA, 1000), 1), "a re-send links");
		CHECK(!ix.find(rB, uA, 1000), "another document does not");
	}

	printf("a row recorded with another document's unique id:\n");
	{
		/* The row is document B, its unique id is A's. */
		FileIndex::Map by_file, by_unique;
		models::KnownFile b = row(2, 1000);
		b.doc_id = B;
		by_file[rB] = b;
		by_unique[uA] = b;
		FileIndex ix;
		ix.load(by_file, by_unique);
		CHECK(!ix.find(rA1, uA, 1000),
		      "document A does not link to it");
		CHECK(is(ix.find(rB, uA, 1000), 2),
		      "its own remote id still does");
	}

	printf("ids that cannot be read:\n");
	{
		FileIndex ix;
		ix.put("r1", "u", row(1, 1000));
		CHECK(is(ix.find("r2", "u", 1000), 1), "equal sizes link");
		CHECK(!ix.find("r2", "u", 999), "other sizes do not");
		CHECK(!ix.find("r2", "u", 0), "an unknown size does not");
		ix.put("r3", "v", row(3, 0));
		CHECK(!ix.find("r4", "v", 1000),
		      "nor does a row of unknown size");
	}

	printf("a file object whose two ids disagree:\n");
	{
		FileIndex ix;
		ix.put(rB, uA, row(2, 1200));
		ix.put(rA1, unique(2, B), row(1, 1000));
		CHECK(!ix.find(remote(3, A, 50), uA, 1200) &&
		      !ix.find(remote(3, B, 50), unique(2, B), 1000),
		      "its unique id is not recorded");
		CHECK(is(ix.find(rB, uA, 1200), 2),
		      "its remote id is");
	}

	printf("a metadata-only row by remote id:\n");
	{
		FileIndex ix;
		ix.put(rA1, uA, row(1, 1000));
		ix.put(rA2, "", row(5, 1000, true));
		CHECK(is(ix.find(rA2, uA, 1000), 1),
		      "the stored row by unique id is preferred");
		CHECK(is(ix.find(rA2, "", 1000), 5),
		      "else the metadata-only row");
	}

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
