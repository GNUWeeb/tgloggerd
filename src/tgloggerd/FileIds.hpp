// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD__FILE_IDS_HPP
#define TGLOGGERD__FILE_IDS_HPP

#include <cstdint>
#include <cstring>
#include <optional>
#include <string>

namespace tgloggerd {

/*
 * The Telegram document (or photo) a TDLib file id names.
 *
 * Both of TDLib's persistent ids are base64url, over a serialization in
 * which every run of zero bytes is written as a zero and the run length:
 *
 *  - the remote id (td_api::remoteFile::id_, tg_file_id) is
 *    int32 type | flags, int32 dc id, the file reference as a TL string
 *    when flag 1 << 25 is set, then the document's or photo's int64 id,
 *    followed (after the zero encoding) by two version bytes. A web
 *    location (flag 1 << 24) has no such id.
 *  - the unique id (td_api::remoteFile::unique_id_, tg_unique_id) is
 *    int32 type, then that int64 id for a photo (type 1) or a document
 *    (type 2).
 *
 * The two ids of one file object name the same document. A remote id
 * changes between messages (the file reference does), the document id in
 * it does not, so it tells whether two remote ids are the same file
 * without trusting the unique id that came with them.
 *
 * Every helper returns nothing for an id it cannot read; the caller then
 * has no evidence either way.
 */
namespace file_ids {

inline std::optional<std::string> base64url_decode(const std::string &s)
{
	std::string out;
	uint32_t acc = 0;
	int bits = 0;
	for (char ch : s) {
		int v;
		if (ch >= 'A' && ch <= 'Z')
			v = ch - 'A';
		else if (ch >= 'a' && ch <= 'z')
			v = ch - 'a' + 26;
		else if (ch >= '0' && ch <= '9')
			v = ch - '0' + 52;
		else if (ch == '-')
			v = 62;
		else if (ch == '_')
			v = 63;
		else if (ch == '=')
			break;
		else
			return std::nullopt;
		acc = (acc << 6) | (uint32_t)v;
		bits += 6;
		if (bits >= 8) {
			bits -= 8;
			out.push_back((char)((acc >> bits) & 0xff));
		}
	}
	return out;
}

inline std::string zero_decode(const std::string &s)
{
	std::string out;
	for (size_t i = 0; i < s.size(); i++) {
		if (s[i] == 0 && i + 1 < s.size()) {
			out.append((size_t)(unsigned char)s[i + 1], '\0');
			i++;
		} else {
			out.push_back(s[i]);
		}
	}
	return out;
}

template <typename T>
inline bool read_le(const std::string &b, size_t off, T &v)
{
	if (off + sizeof(T) > b.size())
		return false;
	unsigned char buf[sizeof(T)];
	std::memcpy(buf, b.data() + off, sizeof(T));
	uint64_t u = 0;
	for (size_t i = sizeof(T); i-- > 0;)
		u = (u << 8) | buf[i];
	v = (T)u;
	return true;
}

} /* namespace file_ids */

/* The id of the document or photo remote id @remote names. */
inline std::optional<int64_t> remoteDocId(const std::string &remote)
{
	using namespace file_ids;
	constexpr uint32_t kWebLocation = 1u << 24;
	constexpr uint32_t kFileReference = 1u << 25;

	auto raw = base64url_decode(remote);
	if (!raw || raw->size() < 3)
		return std::nullopt;
	/* The two version bytes follow the zero-encoded part. */
	std::string b = zero_decode(raw->substr(0, raw->size() - 2));
	uint32_t type;
	if (!read_le(b, 0, type) || (type & kWebLocation))
		return std::nullopt;
	size_t off = 8;		/* type, dc id */
	if (type & kFileReference) {
		/* A TL string: a 1-byte length below 254, else 254 and a
		 * 3-byte length; padded to 4 bytes with its length. */
		if (off >= b.size())
			return std::nullopt;
		size_t len = (unsigned char)b[off], head = 1;
		if (len >= 254) {
			if (off + 4 > b.size())
				return std::nullopt;
			len = (size_t)(unsigned char)b[off + 1] |
			      (size_t)(unsigned char)b[off + 2] << 8 |
			      (size_t)(unsigned char)b[off + 3] << 16;
			head = 4;
		}
		off += head + len;
		off += (4 - (head + len) % 4) % 4;
	}
	int64_t id;
	if (!read_le(b, off, id))
		return std::nullopt;
	return id;
}

/* The id of the document or photo unique id @unique names. */
inline std::optional<int64_t> uniqueDocId(const std::string &unique)
{
	using namespace file_ids;
	auto raw = base64url_decode(unique);
	if (!raw)
		return std::nullopt;
	std::string b = zero_decode(*raw);
	int32_t type;
	int64_t id;
	if (!read_le(b, 0, type) || (type != 1 && type != 2) ||
	    !read_le(b, 4, id))
		return std::nullopt;
	return id;
}

/*
 * Whether a file object's remote id and unique id name different
 * documents. TDLib has been seen to hand over a file object with another
 * file's unique id; such a unique id must not be recorded or matched.
 */
inline bool fileIdsDisagree(const std::string &remote,
			    const std::string &unique)
{
	auto a = remoteDocId(remote);
	auto b = uniqueDocId(unique);
	return a && b && *a != *b;
}

/*
 * Whether a recorded row found only by unique id may be taken as the file
 * with remote id @remote, unique id @unique and size @size (0: unknown).
 * The row's own remote id names document @row_doc (if it could be read)
 * and its size is @row_size (0: unknown).
 *
 * The unique id alone is not enough: TDLib has handed over file objects
 * carrying another file's unique id, and rows have had such a unique id
 * recorded. So the documents the remote ids name must agree; where either
 * cannot be read, the sizes must be known and agree. Anything else is
 * taken as another file: a second copy of the same bytes costs a download
 * and a row, a wrong match links a message to another file.
 */
inline bool uniqueMatchHolds(const std::string &remote,
			     const std::string &unique, uint64_t size,
			     std::optional<int64_t> row_doc, uint64_t row_size)
{
	if (fileIdsDisagree(remote, unique))
		return false;
	auto doc = remoteDocId(remote);
	if (doc && row_doc)
		return *doc == *row_doc;
	return size > 0 && row_size > 0 && size == row_size;
}

} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__FILE_IDS_HPP */
