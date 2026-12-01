// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD__BLOB_PUBLISH_HPP
#define TGLOGGERD__BLOB_PUBLISH_HPP

#include <cstdint>
#include <filesystem>
#include <functional>
#include <string>
#include <system_error>
#include <sys/types.h>

namespace tgloggerd {
namespace blob {

/*
 * Writes @n bytes of @buf to @fd, like write(2): the bytes written, or -1
 * with errno set. Short counts are retried by the caller. Injectable so a
 * test can make a write fail halfway.
 */
using WriteFn = std::function<ssize_t(int fd, const void *buf, size_t n)>;

struct Options {
	/* Try ioctl(FICLONE) before copying the bytes. */
	bool clone = true;
	/* The write step of the copy; write(2) when empty. */
	WriteFn write;
};

enum class How {
	Cloned,		/* the blob shares the source's extents */
	Copied,		/* the bytes were copied */
	Skipped,	/* a blob of the source's size was there already */
};

struct Result {
	bool ok = false;
	How how = How::Skipped;
	/* Why it failed, and in which step ("open source", "rename", ...). */
	std::error_code ec;
	std::string step;
};

/*
 * Put the bytes of @src at @dest, creating the directories above @dest.
 *
 * The blob only ever appears complete: it is cloned (FICLONE) or, where
 * the filesystem cannot clone (another mount or filesystem, or no reflink
 * support), copied into a temporary file in @dest's directory, named
 * .<name>.tmp.<pid>.<counter>; that file is fsynced, its size checked
 * against @src's, and renamed onto @dest. Then @dest's directory and the
 * parent of every directory created here are fsynced, so the name and
 * its bytes survive a crash. On any error the temporary file is removed
 * and @dest is left as it was.
 *
 * An existing @dest of @src's size is kept (Skipped); one of another size,
 * such as a blob cut short before this code wrote blobs this way, is
 * replaced. @src is never moved or changed. The blob gets @src's
 * permission bits, as std::filesystem::copy_file would give it.
 */
Result publish(const std::filesystem::path &src,
	       const std::filesystem::path &dest, const Options &opt = {});

/* True for a name publish() uses for its temporary files. */
bool isTempName(const std::string &name);

/* fsync the directory @dir; false with @ec set when that fails. */
bool syncDir(const std::filesystem::path &dir, std::error_code &ec);

} /* namespace blob */
} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__BLOB_PUBLISH_HPP */
