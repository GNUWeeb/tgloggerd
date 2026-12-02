// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * animated_emoji_test -- what a message that is one emoji is stored as,
 * over hand-built TDLib objects: a custom emoji keeps its id as a
 * custom_emoji entity, as on any text message.
 */
#include <tgloggerd/MessageExtract.hpp>
#include <td/telegram/td_api.hpp>

#include <cstdio>
#include <string>

using namespace tgloggerd;
namespace td_api = td::td_api;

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

/* An animated emoji; with @custom_id set, its sticker is that custom emoji;
 * with @regular, a sticker of TDLib's animated-emoji set; else none. */
static td_api::object_ptr<td_api::messageAnimatedEmoji>
emoji(const std::string &text, int64_t custom_id, bool regular)
{
	auto ae = td_api::make_object<td_api::animatedEmoji>();
	if (custom_id || regular) {
		auto st = td_api::make_object<td_api::sticker>();
		if (custom_id)
			st->full_type_ = td_api::make_object<
				td_api::stickerFullTypeCustomEmoji>(custom_id,
								    false);
		else
			st->full_type_ = td_api::make_object<
				td_api::stickerFullTypeRegular>();
		ae->sticker_ = std::move(st);
	}
	ae->is_regular_emoji_ = regular;
	return td_api::make_object<td_api::messageAnimatedEmoji>(std::move(ae),
								 text);
}

int main(void)
{
	const std::string fire = "\xf0\x9f\x94\xa5"; /* U+1F525, 2 UTF-16 units */

	printf("a custom emoji whose sticker TDLib has:\n");
	{
		auto c = emoji(fire, 5368324170671202286LL, false);
		models::MessageContent out;
		extract_message_content(*c, out);
		CHECK(out.text == fire, "the fallback emoji is the text");
		CHECK(out.entities.has_value() &&
		      out.entities->find("\"custom_emoji\"") != std::string::npos &&
		      out.entities->find("5368324170671202286") != std::string::npos,
		      "a custom_emoji entity carries its id");
		CHECK(out.entities &&
		      out.entities->find("\"length\":2") != std::string::npos &&
		      out.entities->find("\"offset\":0") != std::string::npos,
		      "over the whole text, in UTF-16 units");
		printf("  (%s)\n", out.entities ? out.entities->c_str() : "none");
	}

	printf("a custom emoji whose sticker TDLib has not loaded yet:\n");
	{
		auto c = emoji(fire, 0, false);
		models::MessageContent out;
		extract_message_content(*c, out);
		CHECK(out.text == fire && !out.entities,
		      "the text only; the upserts keep a stored entity");
	}

	printf("a regular emoji:\n");
	{
		auto c = emoji(fire, 0, true);
		models::MessageContent out;
		extract_message_content(*c, out);
		CHECK(out.text == fire && !out.entities, "the text, no entity");
	}

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
