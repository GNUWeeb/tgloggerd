// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * storage_path_test -- the extension a stored file gets (storeExt) and
 * where its blob lives (blobPath): the extension must be what the web's
 * SafeExt makes of it, and fit telegram_files.file_ext (VARCHAR(10)).
 */
#include <tgloggerd/StoragePath.hpp>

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

/* What webapi/internal/media.SafeExt makes of @e, for comparison. */
static std::string safe_ext(const std::string &e)
{
	std::string b;
	for (size_t i = 0; i < e.size() && b.size() < 10; i++) {
		char c = e[i];
		if ((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9'))
			b.push_back(c);
		else if (c >= 'A' && c <= 'Z')
			b.push_back((char)(c + 'a' - 'A'));
	}
	return b;
}

int main(void)
{
	printf("storeExt:\n");
	CHECK(storeExt("/tdlib/documents/report.PDF") == "pdf",
	      "a path's extension, lower-cased");
	CHECK(storeExt("archive.tar.gz") == "gz", "only the last one");
	CHECK(storeExt("README").empty() && storeExt("").empty() &&
	      storeExt("/a/b/c").empty(), "none where the name has none");
	CHECK(storeExt("x.octet-stream") == "octetstrea",
	      "a longer one is cut at 10, without its '-'");
	CHECK(storeExt("x.114-02048-g723fe") == "11402048g7",
	      "TDLib's longest (16) too");
	CHECK(storeExt("x.abcdefghij") == "abcdefghij" &&
	      storeExt("x.abcdefghijk") == "abcdefghij",
	      "10 characters stay, 11 are cut");
	CHECK(storeExt("linux.1+tuxonice") == "1tuxonice" &&
	      storeExt("main.cpp;") == "cpp",
	      "'+' and ';' are dropped");
	CHECK(storeExt("doc.\xd1\x82\xd0\xb5\xd0\xba\xd1\x81\xd1\x82").empty(),
	      "a Cyrillic extension gives none");
	CHECK(storeExt("a.b c") == "bc", "a space is dropped");

	printf("the web finds what the daemon stores:\n");
	bool same = true;
	for (const char *n : { "x.octet-stream", "linux.1+tuxonice", "a.b c",
			       "main.cpp;", "x.PDF", "x.webm", "x.abcdefghijk",
			       "y.114-02048-g723fe" }) {
		std::string e = storeExt(n);
		same = same && safe_ext(e) == e && e.size() <= 10;
	}
	CHECK(same, "SafeExt(storeExt(x)) == storeExt(x), at most 10");

	printf("blobPath:\n");
	const std::string sha(64, 'a');
	CHECK(blobPath("/s", "0a533d97ed" + sha.substr(10), "pdf").string() ==
	      "/s/0a/53/3d/97/ed/0a533d97ed" + sha.substr(10) + ".pdf",
	      "five levels, then <sha256>.<ext>");
	CHECK(blobPath("/s", sha, "").filename() == sha, "no dot without one");

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
