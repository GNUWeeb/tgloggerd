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
	/*
	 * The size the source is known to have, 0 if unknown. When the
	 * source is gone (TDLib's copy pruned after it was hashed) but the
	 * destination is already a regular file of this size, there is
	 * nothing to do: the publish is Skipped, with source_missing set,
	 * not failed.
	 */
	uint64_t expected_size = 0;
};

enum class How {
	Cloned,		/* the blob shares the source's extents */
	Copied,		/* the bytes were copied */
	Skipped,	/* a blob of the source's size was there already */
};

struct Result {
	bool ok = false;
	How how = How::Skipped;
	/* A blob of another size was there and this one replaced it. */
	bool replaced = false;
	/* Skipped because the source was gone and the blob was already
	 * there at Options::expected_size. */
	bool source_missing = false;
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

/*
 * How publish() has stored blobs since the process started, so a
 * deployment can tell whether its blobs are clones or copies: one count
 * per outcome (How), plus the publishes that replaced a blob of another
 * size (also counted as cloned or copied) and those that failed.
 */
struct Counters {
	uint64_t cloned = 0;
	uint64_t copied = 0;
	uint64_t skipped = 0;
	uint64_t replaced = 0;
	uint64_t failed = 0;
};
Counters counters(void);

/* The outcome's name: "cloned", "copied" or "skipped". */
const char *howName(How how);

/* True for a name publish() uses for its temporary files. */
bool isTempName(const std::string &name);

/*
 * Whether the blob at @path can stand for its row: a regular file, not
 * 0 bytes unless @sha256_hex is the digest of empty content, and not
 * smaller than @expected_size when that is above 0. A blob that fails is
 * treated as missing, so the file is fetched and published again, which
 * replaces it (publish() replaces a blob of another size). "Smaller",
 * not "different": a row's file_size is the size Telegram gave when the
 * row was first written. A stat error other than "not found" counts as
 * missing too, with @ec set.
 */
bool blobUsable(const std::filesystem::path &path,
		const std::string &sha256_hex, uint64_t expected_size,
		std::error_code &ec);

/* fsync the directory @dir; false with @ec set when that fails. */
bool syncDir(const std::filesystem::path &dir, std::error_code &ec);

/*
 * Give the blob stored as <sha256>[.from_ext] the name <sha256>[.to_ext]
 * that its telegram_files row gives it: the bytes are stored under the
 * extension of the local path they came from, which can differ from the
 * one the row already had (a row recorded metadata-only first, or the
 * same bytes stored before under another extension). The row is the one
 * of those bytes (sha256 is unique), so nothing else uses the old name.
 *
 * When the new name exists already it is kept only if its size equals
 * the old copy's, and the old copy is removed; otherwise (a blob cut
 * short) the old copy is renamed over it. The directory is fsynced
 * afterwards. Returns true when the blob is under the new name
 * afterwards; @ec says why not otherwise. A concurrent store of the same
 * bytes may move or remove the old copy first; that is not an error.
 */
bool renameBlob(const std::string &storage_dir, const std::string &sha256_hex,
		const std::string &from_ext, const std::string &to_ext,
		std::error_code &ec);

} /* namespace blob */

using blob::renameBlob;

} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__BLOB_PUBLISH_HPP */
