// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * blob_publish_test -- how a blob gets into the file store
 * (BlobPublish): a clone shares the source's extents, a copy across
 * mounts is complete, a write cut short leaves neither a blob nor a
 * temporary file behind, an existing blob is kept only when its size is
 * the source's, and concurrent stores of the same bytes all succeed;
 * renameBlob keeps the row's name only when its size is the other
 * copy's.
 *
 * TGL_TEST_STORE_DIR names the store's scratch directory; for the clone
 * check it must be on a filesystem with reflinks (btrfs, XFS).
 * TGL_TEST_XDEV_DIR names a directory on another mount, for the copy
 * across mounts (in the container: /tmp, with TGL_TEST_STORE_DIR on a
 * bind mount). Either check is skipped when its variable is unset.
 *
 *   cmake --build build --target blob_publish_test && build/blob_publish_test
 */
#include <tgloggerd/BlobPublish.hpp>
#include <tgloggerd/StoragePath.hpp>

#include <cerrno>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <iterator>
#include <string>
#include <thread>
#include <vector>

#include <fcntl.h>
#include <linux/fiemap.h>
#include <linux/fs.h>
#include <sys/ioctl.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <unistd.h>

using namespace tgloggerd;
namespace fs = std::filesystem;

static int g_failures;

#define CHECK(cond, what)                                                     \
	do {                                                                  \
		if (!(cond)) {                                                \
			printf("  FAIL: %s\n", (what));                       \
			g_failures++;                                         \
		} else {                                                      \
			printf("  ok: %s\n", (what));                         \
		}                                                             \
	} while (0)

static std::string bytes(size_t n, unsigned seed)
{
	std::string s(n, '\0');
	uint32_t x = seed * 2654435761u + 1;
	for (size_t i = 0; i < n; i++) {
		x ^= x << 13;
		x ^= x >> 17;
		x ^= x << 5;
		s[i] = (char)(x & 0xff);
	}
	return s;
}

static void writeFile(const fs::path &p, const std::string &data)
{
	fs::create_directories(p.parent_path());
	std::ofstream(p, std::ios::binary | std::ios::trunc) << data;
}

static std::string readFile(const fs::path &p)
{
	std::ifstream in(p, std::ios::binary);
	return std::string(std::istreambuf_iterator<char>(in), {});
}

/* How the publish counters moved since @before. */
static blob::Counters since(const blob::Counters &before)
{
	blob::Counters now = blob::counters(), d;
	d.cloned = now.cloned - before.cloned;
	d.copied = now.copied - before.copied;
	d.skipped = now.skipped - before.skipped;
	d.replaced = now.replaced - before.replaced;
	d.failed = now.failed - before.failed;
	return d;
}

static bool moved(const blob::Counters &d, uint64_t cloned, uint64_t copied,
		  uint64_t skipped, uint64_t replaced, uint64_t failed)
{
	return d.cloned == cloned && d.copied == copied &&
	       d.skipped == skipped && d.replaced == replaced &&
	       d.failed == failed;
}

/* Files in @dir whose names are publish()'s temporary names. */
static size_t temps(const fs::path &dir)
{
	size_t n = 0;
	std::error_code ec;
	for (auto &e : fs::directory_iterator(dir, ec))
		if (blob::isTempName(e.path().filename().string()))
			n++;
	return n;
}

/*
 * Every extent of @p is flagged FIEMAP_EXTENT_SHARED; false when it has
 * none or one is not shared.
 */
static bool allExtentsShared(const fs::path &p, unsigned *count)
{
	int fd = open(p.c_str(), O_RDONLY);
	if (fd < 0)
		return false;
	const unsigned max = 512;
	std::vector<char> buf(sizeof(struct fiemap) +
			      max * sizeof(struct fiemap_extent));
	auto *fm = reinterpret_cast<struct fiemap *>(buf.data());
	fm->fm_start = 0;
	fm->fm_length = FIEMAP_MAX_OFFSET;
	fm->fm_flags = FIEMAP_FLAG_SYNC;
	fm->fm_extent_count = max;
	int r = ioctl(fd, FS_IOC_FIEMAP, fm);
	close(fd);
	if (r != 0)
		return false;
	*count = fm->fm_mapped_extents;
	if (fm->fm_mapped_extents == 0)
		return false;
	for (unsigned i = 0; i < fm->fm_mapped_extents; i++)
		if (!(fm->fm_extents[i].fe_flags & FIEMAP_EXTENT_SHARED))
			return false;
	return true;
}

int main(void)
{
	const char *store_env = getenv("TGL_TEST_STORE_DIR");
	const char *xdev_env = getenv("TGL_TEST_XDEV_DIR");
	const fs::path base = fs::path(store_env && *store_env
					       ? store_env
					       : fs::temp_directory_path().c_str()) /
			      ("blob_publish_test." + std::to_string(getpid()));
	fs::remove_all(base);
	fs::create_directories(base);
	const fs::path store = base / "store";
	const fs::path dest = store / "0a" / "53" / "0a53.jpg";
	const fs::path leaf = dest.parent_path();

	printf("temporary names:\n");
	{
		CHECK(blob::isTempName(".0a53.jpg.tmp.12.0"), "a temp name");
		CHECK(blob::isTempName(".0a53.tmp.1.99"), "without extension");
		CHECK(!blob::isTempName("0a53.jpg"), "a blob is not");
		CHECK(!blob::isTempName(".0a53.jpg.tmp.12"), "no counter");
		CHECK(!blob::isTempName(".tmp.1.2"), "no blob name");
		CHECK(!blob::isTempName(".0a53.jpg.tmp.x.2"), "pid not digits");
	}

	printf("a new blob, copied:\n");
	{
		const fs::path src = base / "src1.jpg";
		const std::string data = bytes(300000, 1);
		writeFile(src, data);
		fs::permissions(src, fs::perms(0640));
		blob::Options o;
		o.clone = false;
		const blob::Counters c0 = blob::counters();
		auto r = blob::publish(src, dest, o);
		CHECK(r.ok && r.how == blob::How::Copied, "published by copy");
		CHECK(!r.replaced && moved(since(c0), 0, 1, 0, 0, 0),
		      "counted as copied");
		CHECK(readFile(dest) == data, "the blob holds the bytes");
		CHECK(fs::exists(src), "the source stays");
		CHECK((fs::status(dest).permissions() & fs::perms::all) ==
			      fs::perms(0640),
		      "the blob has the source's mode");
		CHECK(temps(leaf) == 0, "no temporary file is left");
	}

	printf("a source that is gone:\n");
	{
		const fs::path gone = base / "gone.jpg"; /* never written */
		const fs::path d = store / "6a" / "6a.jpg";
		writeFile(d, bytes(4096, 6));
		blob::Options o;
		o.expected_size = 4096;
		const blob::Counters c0 = blob::counters();
		auto r = blob::publish(gone, d, o);
		CHECK(r.ok && r.how == blob::How::Skipped && r.source_missing,
		      "the blob is there at its size: skipped, not failed");
		CHECK(moved(since(c0), 0, 0, 1, 0, 0), "and counted as skipped");
		o.expected_size = 4097;
		r = blob::publish(gone, d, o);
		CHECK(!r.ok && r.step == "open source",
		      "a blob of another size is still an error");
		o.expected_size = 0;
		r = blob::publish(gone, d, o);
		CHECK(!r.ok, "so is an unknown size");
		o.expected_size = 4096;
		r = blob::publish(gone, store / "6b" / "6b.jpg", o);
		CHECK(!r.ok, "and no blob at all");
	}

	printf("an existing blob of the source's size is kept:\n");
	{
		const fs::path src = base / "src2.jpg";
		/* Same size, other bytes: shows the blob was not touched. */
		writeFile(src, bytes(300000, 2));
		auto before = readFile(dest);
		const blob::Counters c0 = blob::counters();
		auto r = blob::publish(src, dest);
		CHECK(r.ok && r.how == blob::How::Skipped, "skipped");
		CHECK(!r.replaced && moved(since(c0), 0, 0, 1, 0, 0),
		      "counted as skipped");
		CHECK(readFile(dest) == before, "the blob is unchanged");
	}

	printf("an existing blob of another size is replaced:\n");
	{
		const fs::path src = base / "src3.jpg";
		const std::string data = bytes(300000, 3);
		writeFile(src, data);
		writeFile(dest, data.substr(0, 65536)); /* cut short */
		blob::Options o;
		o.clone = false;
		const blob::Counters c0 = blob::counters();
		auto r = blob::publish(src, dest, o);
		CHECK(r.ok && r.how != blob::How::Skipped, "replaced");
		CHECK(r.replaced && moved(since(c0), 0, 1, 0, 1, 0),
		      "counted as copied and replaced");
		CHECK(readFile(dest) == data, "the blob is complete");
		writeFile(dest, ""); /* empty */
		r = blob::publish(src, dest);
		CHECK(r.ok && readFile(dest) == data,
		      "an empty blob is replaced too");
		CHECK(temps(leaf) == 0, "no temporary file is left");
	}

	printf("a write failing halfway leaves nothing:\n");
	{
		const fs::path src = base / "src4.bin";
		const fs::path d = store / "1b" / "1b.bin";
		const std::string data = bytes(3 << 20, 4);
		writeFile(src, data);
		size_t written = 0;
		blob::Options o;
		o.clone = false;
		o.write = [&](int fd, const void *buf, size_t n) -> ssize_t {
			if (written >= data.size() / 2) {
				errno = ENOSPC;
				return -1;
			}
			/* Short writes on the way, to exercise the retry. */
			if (n > 4096)
				n = 4096 + (written % 3);
			ssize_t w = write(fd, buf, n);
			if (w > 0)
				written += (size_t)w;
			return w;
		};
		const blob::Counters c0 = blob::counters();
		auto r = blob::publish(src, d, o);
		CHECK(!r.ok && r.ec.value() == ENOSPC && r.step == "copy",
		      "the publish fails with the write's error");
		CHECK(moved(since(c0), 0, 0, 0, 0, 1), "counted as failed");
		CHECK(!fs::exists(d), "nothing under the final name");
		CHECK(temps(d.parent_path()) == 0, "no temporary file is left");
		o.write = nullptr;
		r = blob::publish(src, d, o);
		CHECK(r.ok && readFile(d) == data, "a later publish succeeds");
	}

	printf("a write cut short by RLIMIT_FSIZE leaves nothing:\n");
	{
		const fs::path src = base / "src5.bin";
		const fs::path d = store / "2c" / "2c.bin";
		const std::string data = bytes(1 << 20, 5);
		writeFile(src, data);
		signal(SIGXFSZ, SIG_IGN);
		struct rlimit old;
		getrlimit(RLIMIT_FSIZE, &old);
		struct rlimit lim = old;
		lim.rlim_cur = 65536;
		setrlimit(RLIMIT_FSIZE, &lim);
		blob::Options o;
		o.clone = false;
		auto r = blob::publish(src, d, o);
		setrlimit(RLIMIT_FSIZE, &old);
		CHECK(!r.ok && r.ec.value() == EFBIG, "the publish fails (EFBIG)");
		CHECK(!fs::exists(d), "nothing under the final name");
		CHECK(temps(d.parent_path()) == 0, "no temporary file is left");
		r = blob::publish(src, d, o);
		CHECK(r.ok && readFile(d) == data, "a later publish succeeds");
	}

	printf("concurrent stores of the same bytes:\n");
	{
		const fs::path src = base / "src6.bin";
		const fs::path d = store / "3d" / "3d.bin";
		const std::string data = bytes(2 << 20, 6);
		writeFile(src, data);
		std::vector<std::thread> th;
		std::vector<int> ok(8, 0);
		for (int i = 0; i < 8; i++)
			th.emplace_back([&, i] {
				blob::Options o;
				o.clone = (i % 2) == 0;
				ok[i] = blob::publish(src, d, o).ok;
			});
		for (auto &t : th)
			t.join();
		bool all = true;
		for (int v : ok)
			all = all && v;
		CHECK(all, "every store succeeds");
		CHECK(readFile(d) == data, "the blob is complete");
		CHECK(temps(d.parent_path()) == 0, "no temporary file is left");
	}

	printf("renameBlob keeps the row's name only at the right size:\n");
	{
		const std::string rs = (base / "rstore").string();
		const std::string h(64, 'e');
		auto put = [&](const std::string &ext, const std::string &d) {
			writeFile(blobPath(rs, h, ext), d);
		};
		auto get = [&](const std::string &ext) {
			return readFile(blobPath(rs, h, ext));
		};
		auto has = [&](const std::string &ext) {
			return fs::exists(blobPath(rs, h, ext));
		};
		const std::string full = bytes(100000, 9);
		std::error_code ec;

		put("tgs", full.substr(0, 4096)); /* cut short */
		put("jpg", full);
		CHECK(renameBlob(rs, h, "jpg", "tgs", ec) && !ec,
		      "renamed over a short blob");
		CHECK(get("tgs") == full && !has("jpg"),
		      "the complete copy replaces the short one");

		put("tgs", "");
		put("png", full);
		CHECK(renameBlob(rs, h, "png", "tgs", ec) && get("tgs") == full,
		      "an empty blob is replaced too");

		put("webp", bytes(100000, 10)); /* same size */
		CHECK(renameBlob(rs, h, "webp", "tgs", ec) && !ec,
		      "a copy of the same size");
		CHECK(get("tgs") == full && !has("webp"),
		      "the row's name is kept, the copy removed");

		CHECK(renameBlob(rs, h, "gif", "tgs", ec) && !ec,
		      "a copy moved away by another store is no error");
		CHECK(!renameBlob(rs, h, "gif", "bmp", ec) && ec,
		      "no copy under either name is an error");
	}

	{
		printf("blobUsable treats a short or empty blob as missing:\n");
		const std::string empty_sha =
			"e3b0c44298fc1c149afbf4c8996fb924"
			"27ae41e4649b934ca495991b7852b855";
		const std::string h(64, 'a');
		const fs::path u = base / "usable";
		std::error_code ec;
		writeFile(u / "full.bin", bytes(1000, 11));
		writeFile(u / "empty.bin", "");
		fs::create_directories(u / "dir.bin");
		CHECK(blob::blobUsable(u / "full.bin", h, 1000, ec) && !ec,
		      "a blob of the row's size");
		CHECK(blob::blobUsable(u / "full.bin", h, 0, ec),
		      "a blob of a row whose size is unknown");
		CHECK(blob::blobUsable(u / "full.bin", h, 900, ec),
		      "a blob larger than the row's size");
		CHECK(!blob::blobUsable(u / "full.bin", h, 1001, ec) && !ec,
		      "a blob smaller than the row's size");
		CHECK(!blob::blobUsable(u / "empty.bin", h, 0, ec),
		      "an empty blob of non-empty content, size unknown");
		CHECK(!blob::blobUsable(u / "empty.bin", h, 5, ec),
		      "an empty blob of a row with a size");
		CHECK(blob::blobUsable(u / "empty.bin", empty_sha, 0, ec),
		      "an empty blob of empty content");
		CHECK(!blob::blobUsable(u / "none.bin", h, 0, ec) && !ec,
		      "a missing blob, with no error");
		CHECK(!blob::blobUsable(u / "dir.bin", h, 0, ec),
		      "a directory");
	}

	if (store_env && *store_env) {
		printf("a clone shares the source's extents:\n");
		const fs::path src = base / "src7.mp4";
		const fs::path d = store / "4e" / "4e.mp4";
		const std::string data = bytes(5 << 20, 7);
		writeFile(src, data);
		const blob::Counters c0 = blob::counters();
		auto r = blob::publish(src, d);
		CHECK(r.ok && r.how == blob::How::Cloned, "published by clone");
		CHECK(!r.replaced && moved(since(c0), 1, 0, 0, 0, 0),
		      "counted as cloned");
		CHECK(std::string(blob::howName(r.how)) == "cloned",
		      "named \"cloned\"");
		CHECK(readFile(d) == data, "the blob holds the bytes");
		unsigned n = 0;
		CHECK(allExtentsShared(d, &n), "every extent of the blob is shared");
		printf("  (%u extent(s))\n", n);
		CHECK(temps(d.parent_path()) == 0, "no temporary file is left");
	} else {
		printf("clone check skipped: TGL_TEST_STORE_DIR is not set\n");
	}

	if (xdev_env && *xdev_env) {
		printf("a copy across mounts:\n");
		const fs::path xbase = fs::path(xdev_env) /
			("blob_publish_test." + std::to_string(getpid()));
		fs::create_directories(xbase);
		const fs::path src = xbase / "src8.webm";
		const fs::path d = store / "5f" / "5f.webm";
		const std::string data = bytes((4 << 20) + 123, 8);
		writeFile(src, data);
		auto r = blob::publish(src, d);
		CHECK(r.ok && r.how == blob::How::Copied,
		      "the clone falls back to a copy");
		CHECK(readFile(d) == data, "the blob is a complete copy");
		CHECK(temps(d.parent_path()) == 0, "no temporary file is left");
		fs::remove_all(xbase);
	} else {
		printf("cross-mount check skipped: TGL_TEST_XDEV_DIR is not"
		       " set\n");
	}

	fs::remove_all(base);
	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
