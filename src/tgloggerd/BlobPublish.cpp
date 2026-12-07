// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#include "BlobPublish.hpp"
#include "StoragePath.hpp"

#include <atomic>
#include <cerrno>
#include <cstring>
#include <memory>
#include <vector>

#include <fcntl.h>
#include <linux/fs.h>
#include <sys/ioctl.h>
#include <sys/stat.h>
#include <unistd.h>

namespace tgloggerd {
namespace blob {

namespace fs = std::filesystem;

namespace {

std::atomic<uint64_t> g_counter{ 0 };

std::error_code errnoCode(int e)
{
	return std::error_code(e, std::generic_category());
}

/* A file descriptor closed when it goes out of scope. */
struct Fd {
	int fd = -1;
	explicit Fd(int f = -1) : fd(f) {}
	~Fd() { reset(); }
	Fd(const Fd &) = delete;
	Fd &operator=(const Fd &) = delete;
	void reset(void)
	{
		if (fd >= 0)
			::close(fd);
		fd = -1;
	}
};

Result fail(const char *step, int e)
{
	Result r;
	r.ok = false;
	r.ec = errnoCode(e);
	r.step = step;
	return r;
}

/*
 * Create @dir and the missing directories above it. @created gets each
 * directory made here, outermost first; one another thread made first is
 * not ours to sync. 0 or an errno.
 */
int makeDirs(const fs::path &dir, std::vector<fs::path> &created)
{
	std::vector<fs::path> missing;
	fs::path p = dir;
	struct stat st;

	while (!p.empty()) {
		if (::stat(p.c_str(), &st) == 0) {
			if (!S_ISDIR(st.st_mode))
				return ENOTDIR;
			break;
		}
		if (errno != ENOENT)
			return errno;
		missing.push_back(p);
		fs::path up = p.parent_path();
		if (up == p)
			break;
		p = up;
	}
	for (auto it = missing.rbegin(); it != missing.rend(); ++it) {
		if (::mkdir(it->c_str(), 0777) == 0)
			created.push_back(*it);
		else if (errno != EEXIST)
			return errno;
	}
	return 0;
}

bool cloneFallsBack(int e)
{
	return e == EXDEV || e == EOPNOTSUPP || e == EINVAL || e == ENOTTY ||
	       e == ENOSYS;
}

/* Copy @in to @out from the start through @wr; 0 or an errno. */
int copyBytes(int in, int out, const WriteFn &wr, uint64_t &copied)
{
	constexpr size_t kBuf = 1u << 20;
	std::unique_ptr<char[]> buf(new char[kBuf]);

	copied = 0;
	for (;;) {
		ssize_t n = ::read(in, buf.get(), kBuf);
		if (n < 0) {
			if (errno == EINTR)
				continue;
			return errno;
		}
		if (n == 0)
			return 0;
		size_t off = 0;
		while (off < (size_t)n) {
			ssize_t w = wr ? wr(out, buf.get() + off, (size_t)n - off)
				       : ::write(out, buf.get() + off,
						 (size_t)n - off);
			if (w < 0) {
				if (errno == EINTR)
					continue;
				return errno;
			}
			if (w == 0)
				return EIO;
			off += (size_t)w;
		}
		copied += (uint64_t)n;
	}
}

} /* namespace */

bool blobUsable(const std::filesystem::path &path,
		const std::string &sha256_hex, uint64_t expected_size,
		std::error_code &ec)
{
	static const char kEmptySha256[] =
		"e3b0c44298fc1c149afbf4c8996fb924"
		"27ae41e4649b934ca495991b7852b855";
	ec.clear();
	struct stat st;
	if (::stat(path.c_str(), &st) != 0) {
		if (errno != ENOENT)
			ec.assign(errno, std::generic_category());
		return false;
	}
	if (!S_ISREG(st.st_mode))
		return false;
	const uint64_t size = (uint64_t)st.st_size;
	if (size == 0 && sha256_hex != kEmptySha256)
		return false;
	if (expected_size > 0 && size < expected_size)
		return false;
	return true;
}

bool isTempName(const std::string &name)
{
	/* .<name>.tmp.<pid>.<counter> */
	if (name.size() < 2 || name[0] != '.')
		return false;
	size_t dot2 = name.rfind('.');
	if (dot2 == std::string::npos || dot2 + 1 == name.size())
		return false;
	size_t dot1 = name.rfind('.', dot2 - 1);
	if (dot1 == std::string::npos || dot1 + 1 == dot2)
		return false;
	auto digits = [&](size_t from, size_t to) {
		for (size_t i = from; i < to; i++)
			if (name[i] < '0' || name[i] > '9')
				return false;
		return true;
	};
	if (!digits(dot1 + 1, dot2) || !digits(dot2 + 1, name.size()))
		return false;
	static const std::string kTmp = ".tmp";
	return dot1 > kTmp.size() &&
	       name.compare(dot1 - kTmp.size(), kTmp.size(), kTmp) == 0;
}

bool syncDir(const fs::path &dir, std::error_code &ec)
{
	Fd d(::open(dir.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC));
	if (d.fd < 0) {
		ec = errnoCode(errno);
		return false;
	}
	if (::fsync(d.fd) != 0) {
		ec = errnoCode(errno);
		return false;
	}
	ec.clear();
	return true;
}

namespace {

std::atomic<uint64_t> g_cloned{ 0 }, g_copied{ 0 }, g_skipped{ 0 },
	g_replaced{ 0 }, g_failed{ 0 };

Result publishOnce(const fs::path &src, const fs::path &dest,
		   const Options &opt);

} /* namespace */

Counters counters(void)
{
	Counters c;
	c.cloned = g_cloned.load(std::memory_order_relaxed);
	c.copied = g_copied.load(std::memory_order_relaxed);
	c.skipped = g_skipped.load(std::memory_order_relaxed);
	c.replaced = g_replaced.load(std::memory_order_relaxed);
	c.failed = g_failed.load(std::memory_order_relaxed);
	return c;
}

const char *howName(How how)
{
	switch (how) {
	case How::Cloned:
		return "cloned";
	case How::Copied:
		return "copied";
	case How::Skipped:
		return "skipped";
	}
	return "?";
}

Result publish(const fs::path &src, const fs::path &dest, const Options &opt)
{
	Result r = publishOnce(src, dest, opt);
	if (!r.ok) {
		g_failed.fetch_add(1, std::memory_order_relaxed);
		return r;
	}
	switch (r.how) {
	case How::Cloned:
		g_cloned.fetch_add(1, std::memory_order_relaxed);
		break;
	case How::Copied:
		g_copied.fetch_add(1, std::memory_order_relaxed);
		break;
	case How::Skipped:
		g_skipped.fetch_add(1, std::memory_order_relaxed);
		break;
	}
	if (r.replaced)
		g_replaced.fetch_add(1, std::memory_order_relaxed);
	return r;
}

namespace {

Result publishOnce(const fs::path &src, const fs::path &dest,
		   const Options &opt)
{
	Fd in(::open(src.c_str(), O_RDONLY | O_CLOEXEC));
	if (in.fd < 0) {
		const int e = errno;
		/*
		 * The source went away (TDLib's copy pruned once stored), but
		 * the bytes are already in the store at the size they have:
		 * nothing is lost. An unknown size cannot rule out a short
		 * blob, so that stays an error.
		 */
		struct stat dst;
		if (e == ENOENT && opt.expected_size > 0 &&
		    ::lstat(dest.c_str(), &dst) == 0 && S_ISREG(dst.st_mode) &&
		    (uint64_t)dst.st_size == opt.expected_size) {
			Result r;
			r.ok = true;
			r.how = How::Skipped;
			r.source_missing = true;
			return r;
		}
		return fail("open source", e);
	}
	struct stat sst;
	if (::fstat(in.fd, &sst) != 0)
		return fail("stat source", errno);
	if (!S_ISREG(sst.st_mode))
		return fail("stat source", EINVAL);
	const uint64_t size = (uint64_t)sst.st_size;

	struct stat dst;
	bool replacing = false;
	if (::lstat(dest.c_str(), &dst) == 0) {
		if (!S_ISREG(dst.st_mode))
			return fail("stat destination", EEXIST);
		if ((uint64_t)dst.st_size == size) {
			Result r;
			r.ok = true;
			r.how = How::Skipped;
			return r;
		}
		/* Cut short (or longer): replaced through the temp file. */
		replacing = true;
	} else if (errno != ENOENT) {
		return fail("stat destination", errno);
	}

	const fs::path dir = dest.parent_path();
	std::vector<fs::path> created;
	if (int e = makeDirs(dir, created))
		return fail("create directories", e);

	fs::path tmp;
	Fd out;
	for (int tries = 0; tries < 100; tries++) {
		tmp = dir / ("." + dest.filename().string() + ".tmp." +
			     std::to_string((long)::getpid()) + "." +
			     std::to_string(g_counter.fetch_add(1)));
		out.fd = ::open(tmp.c_str(),
				O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0600);
		if (out.fd >= 0 || errno != EEXIST)
			break;
	}
	if (out.fd < 0)
		return fail("create temporary file", errno);

	/* From here on, every failure removes the temporary file. */
	auto drop = [&](const char *step, int e) {
		out.reset();
		::unlink(tmp.c_str());
		return fail(step, e);
	};

	How how = How::Copied;
	bool cloned = false;
	if (opt.clone) {
		if (::ioctl(out.fd, FICLONE, in.fd) == 0)
			cloned = true;
		else if (!cloneFallsBack(errno))
			return drop("clone", errno);
	}
	if (cloned) {
		how = How::Cloned;
	} else {
		uint64_t copied = 0;
		if (int e = copyBytes(in.fd, out.fd, opt.write, copied))
			return drop("copy", e);
		if (copied != size)
			return drop("copy", EIO);
	}
	if (::fchmod(out.fd, sst.st_mode & 0777) != 0)
		return drop("chmod", errno);
	if (::fsync(out.fd) != 0)
		return drop("fsync", errno);
	struct stat tst;
	if (::fstat(out.fd, &tst) != 0)
		return drop("stat temporary file", errno);
	if ((uint64_t)tst.st_size != size)
		return drop("size check", EIO);
	if (::close(out.fd) != 0) {
		out.fd = -1;
		return drop("close", errno);
	}
	out.fd = -1;

	if (::rename(tmp.c_str(), dest.c_str()) != 0)
		return drop("rename", errno);

	std::error_code ec;
	if (!syncDir(dir, ec))
		return fail("fsync directory", ec.value());
	for (const auto &c : created) {
		if (!syncDir(c.parent_path(), ec))
			return fail("fsync directory", ec.value());
	}

	Result r;
	r.ok = true;
	r.how = how;
	r.replaced = replacing;
	return r;
}

} /* namespace */

bool renameBlob(const std::string &storage_dir, const std::string &sha256_hex,
		const std::string &from_ext, const std::string &to_ext,
		std::error_code &ec)
{
	const fs::path from = blobPath(storage_dir, sha256_hex, from_ext);
	const fs::path to = blobPath(storage_dir, sha256_hex, to_ext);
	struct stat fst, tst;

	ec.clear();
	if (from == to)
		return fs::exists(to, ec);
	if (::lstat(from.c_str(), &fst) != 0) {
		int e = errno;
		/* Moved or removed by a concurrent store of the bytes. */
		if (e == ENOENT && ::lstat(to.c_str(), &tst) == 0)
			return true;
		ec = errnoCode(e);
		return false;
	}
	if (::lstat(to.c_str(), &tst) == 0 && S_ISREG(tst.st_mode) &&
	    tst.st_size == fst.st_size) {
		/* The same bytes under the row's name: drop the copy. */
		::unlink(from.c_str());
	} else if (::rename(from.c_str(), to.c_str()) != 0) {
		int e = errno;
		if (e == ENOENT && ::lstat(to.c_str(), &tst) == 0)
			return true;
		ec = errnoCode(e);
		return false;
	}
	std::error_code sec;
	if (!syncDir(to.parent_path(), sec)) {
		ec = sec;
		return false;
	}
	return true;
}

} /* namespace blob */
} /* namespace tgloggerd */
