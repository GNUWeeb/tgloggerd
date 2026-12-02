// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
/*
 * interaction_test -- what an updateMessageInteractionInfo is stored as
 * (interaction_update), over hand-built TDLib objects: in particular the
 * shapes TDLib uses when the last reaction is withdrawn.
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

static td_api::object_ptr<td_api::messageInteractionInfo>
info(bool with_reactions, bool tags = false)
{
	auto i = td_api::make_object<td_api::messageInteractionInfo>();
	i->view_count_ = 120;
	i->forward_count_ = 3;
	if (with_reactions) {
		auto r = td_api::make_object<td_api::messageReactions>();
		r->are_tags_ = tags;
		auto x = td_api::make_object<td_api::messageReaction>();
		x->type_ = td_api::make_object<td_api::reactionTypeEmoji>("\xf0\x9f\x91\x8d");
		x->total_count_ = 2;
		r->reactions_.push_back(std::move(x));
		i->reactions_ = std::move(r);
	}
	return i;
}

int main(void)
{
	printf("reactions reported:\n");
	{
		auto i = info(true);
		auto u = interaction_update(i.get());
		CHECK(u.ia.reactions.has_value() && !u.ia.reactions_none &&
		      !u.reactions_only && u.ia.view_count == 120,
		      "the set and the counts, all of them");
	}

	printf("the last reaction withdrawn, info without reactions:\n");
	{
		auto i = info(false);
		auto u = interaction_update(i.get());
		CHECK(!u.ia.reactions && u.ia.reactions_none && !u.reactions_only,
		      "none now, with the counts it carries");
		CHECK(u.ia.view_count == 120 && u.ia.forward_count == 3,
		      "the counts are kept");
	}

	printf("the last reaction withdrawn, no info at all:\n");
	{
		auto u = interaction_update(nullptr);
		CHECK(u.ia.reactions_none && u.reactions_only && !u.ia.view_count,
		      "none now, and only that: pending counts stay");
	}

	printf("Saved Messages tags:\n");
	{
		auto i = info(true, true);
		auto u = interaction_update(i.get());
		CHECK(!u.ia.reactions && !u.ia.reactions_none,
		      "the account's own labels are neither a set nor a clear");
	}

	printf("a stored copy:\n");
	{
		auto i = info(false);
		auto ia = extract_interaction(i.get());
		CHECK(ia && !ia->reactions && !ia->reactions_none,
		      "a copy never clears: it cannot tell none from unreported");
	}

	if (g_failures) {
		printf("%d check(s) failed\n", g_failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
