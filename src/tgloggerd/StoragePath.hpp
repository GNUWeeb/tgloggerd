// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD__STORAGE_PATH_HPP
#define TGLOGGERD__STORAGE_PATH_HPP

#include <string>
#include <filesystem>

namespace tgloggerd {

/*
 * The extension a stored file gets, from a file name or path ("x.PDF",
 * "/a/b.tar.GZ"; none for "README"): the web's SafeExt rule
 * (webapi/internal/media), so the web finds the blob under the name the
 * daemon gave it. ASCII
 * letters lower-cased, digits kept, everything else dropped, at most 10
 * characters, which is also what telegram_files.file_ext (VARCHAR(10))
 * holds. TDLib keeps extensions of up to 16 characters with '+', '-',
 * '_' and ';' in them; stored as they were, a longer one failed the
 * row's insert after the blob was copied, and one with those characters
 * named a blob the web never looked for.
 */
inline std::string storeExt(const std::string &name)
{
	std::string ext = std::filesystem::path(name).extension().string();
	std::string out;
	for (char ch : ext) {
		if (out.size() >= 10)
			break;
		if (ch >= 'a' && ch <= 'z')
			out.push_back(ch);
		else if (ch >= '0' && ch <= '9')
			out.push_back(ch);
		else if (ch >= 'A' && ch <= 'Z')
			out.push_back((char)(ch - 'A' + 'a'));
	}
	return out;
}

/*
 * Where a blob lives in the content-addressed store: 5 levels of two-hex-digit
 * directories from the first 5 octets of the digest, then <sha256>[.ext]. For
 * 0a533d97ed... that is <storage_dir>/0a/53/3d/97/ed/0a533d97ed...[.ext].
 *
 * The one definition of the layout in the daemon: storeDownloadedFile writes
 * here and the StorageJanitor unlinks here. The web builds the same path
 * (webapi/internal/media: StorePath, with the extension through SafeExt).
 * sha256_hex must be 64 hex digits; ext is a storeExt() result: lowercase
 * without the dot, or empty.
 */
inline std::filesystem::path blobPath(const std::string &storage_dir,
				      const std::string &sha256_hex,
				      const std::string &ext)
{
	std::filesystem::path p = storage_dir;
	for (size_t i = 0; i < 5; i++)
		p /= sha256_hex.substr(i * 2, 2);
	std::string name = sha256_hex;
	if (!ext.empty())
		name += "." + ext;
	return p / name;
}

} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__STORAGE_PATH_HPP */
