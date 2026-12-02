// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * Tests only: TDLib remote and unique file ids built the way TDLib builds
 * them (see FileIds.hpp), for ids no real file has.
 */
#ifndef TGLOGGERD__TESTS__FILE_ID_ENCODE_HPP
#define TGLOGGERD__TESTS__FILE_ID_ENCODE_HPP

#include <cstdint>
#include <string>

static inline void put32(std::string &b, uint32_t v)
{
	for (int i = 0; i < 4; i++)
		b.push_back((char)((v >> (8 * i)) & 0xff));
}

static inline void put64(std::string &b, uint64_t v)
{
	for (int i = 0; i < 8; i++)
		b.push_back((char)((v >> (8 * i)) & 0xff));
}

static inline std::string zero_encode(const std::string &s)
{
	std::string out;
	for (size_t i = 0; i < s.size(); i++) {
		if (s[i] != 0) {
			out.push_back(s[i]);
			continue;
		}
		size_t n = 1;
		while (i + n < s.size() && s[i + n] == 0 && n < 250)
			n++;
		out.push_back('\0');
		out.push_back((char)n);
		i += n - 1;
	}
	return out;
}

static inline std::string b64url(const std::string &s)
{
	static const char *a = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
			       "0123456789-_";
	std::string out;
	uint32_t acc = 0;
	int bits = 0;
	for (unsigned char c : s) {
		acc = (acc << 8) | c;
		bits += 8;
		while (bits >= 6) {
			bits -= 6;
			out.push_back(a[(acc >> bits) & 63]);
		}
	}
	if (bits > 0)
		out.push_back(a[(acc << (6 - bits)) & 63]);
	return out;
}

/* A remote id as TDLib writes it (FileManager::get_persistent_id). */
static inline std::string remote(uint32_t type, int64_t id, int ref_len = -1,
			  bool web = false)
{
	std::string b;
	uint32_t t = type;
	if (ref_len >= 0)
		t |= 1u << 25;
	if (web)
		t |= 1u << 24;
	put32(b, t);
	put32(b, 2);			/* dc id */
	if (ref_len >= 0) {
		size_t head;
		if (ref_len < 254) {
			b.push_back((char)ref_len);
			head = 1;
		} else {
			b.push_back((char)254);
			b.push_back((char)(ref_len & 0xff));
			b.push_back((char)((ref_len >> 8) & 0xff));
			b.push_back((char)((ref_len >> 16) & 0xff));
			head = 4;
		}
		for (int i = 0; i < ref_len; i++)
			b.push_back((char)(i % 3 == 0 ? 0 : 0x41 + i % 26));
		for (size_t p = (head + ref_len) % 4; p && p < 4; p++)
			b.push_back('\0');
	}
	put64(b, (uint64_t)id);
	put64(b, 0x1122334455667788ull);	/* access hash */
	std::string enc = zero_encode(b);
	enc.push_back((char)55);		/* TDLib version */
	enc.push_back((char)4);			/* persistent id version */
	return b64url(enc);
}

static inline std::string unique(int32_t type, int64_t id)
{
	std::string b;
	put32(b, (uint32_t)type);
	put64(b, (uint64_t)id);
	return b64url(zero_encode(b));
}

#endif /* #ifndef TGLOGGERD__TESTS__FILE_ID_ENCODE_HPP */
