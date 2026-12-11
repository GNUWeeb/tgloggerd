// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#include "DiscordD.hpp"

#include "DB.hpp"
#include "DiscordBots.hpp"
#include "ForwardQueue.hpp"
#include "Render.hpp"
#include "TelegramSender.hpp"
#include "VoiceNote.hpp"

#include <gwdiscord/Gateway.hpp>

#include <atomic>
#include <chrono>
#include <cmath>
#include <condition_variable>
#include <cstdio>
#include <filesystem>
#include <optional>
#include <map>
#include <set>
#include <stdexcept>
#include <mutex>
#include <thread>
#include <vector>

namespace discordd {

enum { LOG_ERROR = 0, LOG_WARN = 1, LOG_INFO = 2, LOG_DEBUG = 3 };

static const char *lvl_name(int lvl)
{
	switch (lvl) {
	case LOG_ERROR: return "error";
	case LOG_WARN:  return "warn";
	case LOG_INFO:  return "info";
	default:        return "debug";
	}
}

struct DiscordD::Impl {
	Config				cfg;
	std::unique_ptr<DB>		db;
	std::unique_ptr<TelegramSender>	tg;
	std::unique_ptr<DiscordBots>	bots;

	/*
	 * The gateway callbacks only queue an event here; a worker per
	 * Discord bot archives and forwards it (ForwardQueue.hpp). The
	 * bound is far above any normal backlog: a full queue means
	 * something downstream is stuck.
	 */
	static constexpr size_t		kQueueCap = 10000;
	std::unique_ptr<ForwardQueue>	fwdq;
	/* Telegram allows a bot about 20 messages a minute in a group and
	 * about one a second in a private chat. */
	ChatPacer			pacer{ std::chrono::seconds(3),
					       std::chrono::seconds(1) };

	/*
	 * Route cache, reloaded periodically so web/DB edits take effect,
	 * keyed by the Discord bot that reads the route and its channel.
	 */
	using RouteKey = std::pair<uint64_t, uint64_t>;
	std::mutex				routes_mtx;
	std::map<RouteKey, std::vector<Route>>	routes_by_channel;
	/* Telegram bot user ids we send as; used to ignore our own echo. */
	std::vector<int64_t>			our_bot_user_ids;
	/* The forwarder's webhooks (is_forwarder_echo); under routes_mtx. */
	std::set<uint64_t>			forwarder_webhooks;

	/*
	 * Telegram bots, touched by the refresh thread only: the status last
	 * written for each (with the token it was about), the refusals not
	 * stored yet, and the bots logged in.
	 */
	struct TgState {
		std::string	token;
		BotStatus	status = BotStatus::Connecting;
		std::string	detail;
	};
	std::map<uint64_t, TgState>	tg_written;
	std::map<uint64_t, BotReport>	tg_refused;
	std::set<uint64_t>		tg_known;
	uint64_t			unbound_routes = 0;

	/*
	 * The transition from DISCORD_BOT_TOKEN to the bots table, read by
	 * the refresh thread: whether the table exists (migration 000040),
	 * and whether the environment's bot runs. legacy_refused is set from
	 * that bot's gateway thread when Discord refuses it; it stays set,
	 * since the environment cannot change while discordd runs.
	 */
	bool				bots_table = false;
	bool				legacy_running = false;
	std::atomic<bool>		legacy_refused{false};

	/*
	 * Where a voice message's recording waits for TDLib to upload it
	 * (absolute, as TDLib reads it), and the files written there, for
	 * unique names.
	 */
	std::string			voice_dir;
	std::atomic<uint64_t>		voice_seq{0};

	std::thread			refresh_thr;
	std::atomic<bool>		stopping{false};
	std::mutex			wake_mtx;
	std::condition_variable		wake_cv;

	void log(int lvl, const std::string &msg) const
	{
		if (lvl > cfg.log_level)
			return;
		fprintf(stderr, "[discordd/%s] %s\n", lvl_name(lvl),
			msg.c_str());
		fflush(stderr);
	}

	std::vector<Route> routes_for(uint64_t bot, uint64_t channel_id)
	{
		std::lock_guard<std::mutex> lk(routes_mtx);
		auto it = routes_by_channel.find({bot, channel_id});
		if (it == routes_by_channel.end())
			return {};
		return it->second;
	}

	bool report_discord(const BotReport &r);
	void report_telegram(const TelegramBotRow &row, BotStatus st,
			     const std::string &detail);
	void reload(void);
	void reload_discord_bots(void);
	bool reload_telegram_bots(std::set<uint64_t> &live,
				  std::vector<int64_t> &user_ids);
	void reload_routes(const std::set<uint64_t> &live,
			   std::vector<int64_t> user_ids);
	void refresh_loop(void);

	void init_voice_dir(void);
	bool fetch_voice(const gwdiscord::Attachment &a, std::string *bytes,
			 std::string *err) const;
	int64_t send_voice_note(const Route &r, const gwdiscord::Message &m,
				const gwdiscord::Attachment &a,
				const std::string &bytes, int64_t reply_to,
				std::string *err, bool *accepted);

	void on_message(uint64_t bot, const gwdiscord::Message &m, bool edited);
	void on_delete(uint64_t bot, const gwdiscord::MessageDelete &d);
};

bool DiscordD::Impl::report_discord(const BotReport &r)
{
	if (r.id == LEGACY_BOT_ID) {
		/* No row to write to; a refusal stops it for good. */
		if (r.disable) {
			legacy_refused = true;
			log(LOG_ERROR, "DISCORD_BOT_TOKEN: " + r.detail +
					       " Not retried.");
		}
		return true;
	}
	try {
		db->reportDiscordBot(r);
		return true;
	} catch (const std::exception &e) {
		log(LOG_WARN, "discord bot " + std::to_string(r.id) +
				      ": could not record its status: " +
				      e.what());
		return false;
	}
}

/* Write a Telegram bot's status, when it differs from what was written. */
void DiscordD::Impl::report_telegram(const TelegramBotRow &row, BotStatus st,
				     const std::string &detail)
{
	auto it = tg_written.find(row.id);
	if (it != tg_written.end() && it->second.token == row.token &&
	    it->second.status == st && it->second.detail == detail)
		return;
	if (!bots_table)
		return; /* before migration 000040: no status columns */
	BotReport r;
	r.id = row.id;
	r.token = row.token;
	r.status = st;
	r.detail = detail;
	try {
		db->reportTelegramBot(r);
		tg_written[row.id] = TgState{row.token, st, detail};
	} catch (const std::exception &e) {
		log(LOG_WARN, "telegram bot " + std::to_string(row.id) +
				      ": could not record its status: " +
				      e.what());
	}
}

/* Bring the Discord gateways in line with the enabled discord_bots rows. */
void DiscordD::Impl::reload_discord_bots(void)
{
	const auto loaded_at = DiscordBots::Clock::now();
	std::vector<DiscordBotRow> rows;
	try {
		bots_table = db->hasBotsTable();
		if (bots_table)
			rows = db->loadDiscordBots();
	} catch (const std::exception &e) {
		log(LOG_WARN, std::string("discord bot reload failed: ") +
				      e.what());
		return;
	}
	const auto run = bots_to_run(rows, cfg.legacy_discord_bot_token,
				     legacy_refused.load());
	const bool legacy = !run.empty() && run[0].id == LEGACY_BOT_ID;
	if (legacy && !legacy_running) {
		log(LOG_WARN, std::string("DEPRECATED: running the Discord bot of "
					  "DISCORD_BOT_TOKEN for the routes that "
					  "name no Discord bot, because ") +
				      (bots_table ? "discord_bots holds no enabled bot"
						  : "discord_bots does not exist yet") +
				      ". Run webapi import-discord-bot, then "
				      "remove the variable.");
	} else if (!legacy && legacy_running) {
		log(LOG_INFO, "a Discord bot is stored: DISCORD_BOT_TOKEN is "
			      "ignored from now on");
	}
	legacy_running = legacy;
	bots->sync(run, loaded_at);
}

/*
 * Log every enabled Telegram bot in, and record what came of it. A token
 * Telegram refuses disables its bot, so it is not tried again on every
 * reload; anything else is reported as connecting and retried. Fills `live`
 * with the bots that can send and `user_ids` with their Telegram user ids.
 * False when the bots could not be read at all.
 */
bool DiscordD::Impl::reload_telegram_bots(std::set<uint64_t> &live,
					  std::vector<int64_t> &user_ids)
{
	std::vector<TelegramBotRow> rows;
	try {
		rows = db->loadTelegramBots();
	} catch (const std::exception &e) {
		log(LOG_WARN, std::string("telegram bot reload failed: ") +
				      e.what());
		return false;
	}

	/* Refusals a database error kept from being stored, first. */
	for (auto it = tg_refused.begin(); bots_table && it != tg_refused.end();) {
		try {
			db->reportTelegramBot(it->second);
			it = tg_refused.erase(it);
		} catch (const std::exception &) {
			++it;
		}
	}

	std::set<uint64_t> seen;
	for (const auto &row : rows) {
		seen.insert(row.id);
		auto rf = tg_refused.find(row.id);
		if (rf != tg_refused.end() && rf->second.token == row.token)
			continue; /* refused; stays stopped until stored */

		std::string err;
		bool refused = false;
		tg_known.insert(row.id);
		const int64_t uid = tg->addBot(row.id, row.token, &err, &refused);
		if (!uid) {
			if (!refused) {
				log(LOG_WARN, "telegram bot " +
						      std::to_string(row.id) +
						      " unavailable, skipping its "
						      "routes: " + err);
				report_telegram(row, BotStatus::Connecting, err);
				continue;
			}
			BotReport r;
			r.id = row.id;
			r.token = row.token;
			r.status = BotStatus::TokenRefused;
			r.disable = true;
			r.detail = "Telegram refused the token (" + err +
				   "). Replace the token, then enable the bot.";
			log(LOG_ERROR, "telegram bot " + std::to_string(row.id) +
					       ": token refused; disabled");
			tg->removeBot(row.id);
			tg_known.erase(row.id);
			tg_written.erase(row.id);
			try {
				if (!bots_table)
					throw std::runtime_error("no status columns");
				db->reportTelegramBot(r);
			} catch (const std::exception &) {
				/* Stays stopped until stored, or until restart
				 * before migration 000040. */
				tg_refused[row.id] = r;
			}
			continue;
		}
		/*
		 * Record the identity on first login, when the token is
		 * repointed at a different bot, or when the username is still
		 * missing -- the last case backfills rows created before the
		 * username was captured, and rows the web inserted (it can
		 * only store the token; only a login reveals who the bot is).
		 */
		const std::string uname = tg->botUsername(row.id);
		if (row.bot_user_id != uid ||
		    (row.username.empty() && !uname.empty())) {
			try {
				db->setBotUserId(row.id, uid, uname);
			} catch (const std::exception &e) {
				log(LOG_WARN,
				    std::string("could not record bot user id: ") +
					    e.what());
			}
		}
		report_telegram(row, BotStatus::Connected, "");
		live.insert(row.id);
		user_ids.push_back(uid);
	}

	/* Disabled or removed since: close their sessions. */
	for (auto it = tg_known.begin(); it != tg_known.end();) {
		if (seen.count(*it)) {
			++it;
			continue;
		}
		tg->removeBot(*it);
		tg_written.erase(*it);
		it = tg_known.erase(it);
	}
	return true;
}

/*
 * Load every enabled route whose bots are both enabled, keeping those whose
 * Telegram bot is logged in. A bot that fails to authorize has its routes
 * dropped for this cycle rather than taking the whole daemon down: the other
 * routes still work.
 */
void DiscordD::Impl::reload_routes(const std::set<uint64_t> &live,
				   std::vector<int64_t> bot_ids)
{
	std::vector<Route> rows;
	std::set<uint64_t> hooks;
	try {
		rows = db->loadRoutes(bots_table);
		for (uint64_t id : db->loadForwarderWebhookIds())
			hooks.insert(id);
		const uint64_t unbound =
			bots_table ? db->countRoutesWithoutDiscordBot() : 0;
		if (unbound != unbound_routes && unbound && !legacy_running) {
			log(LOG_WARN, std::to_string(unbound) +
					      " enabled route(s) name no Discord "
					      "bot and are not served; run the "
					      "Discord bot import");
		}
		unbound_routes = unbound;
	} catch (const std::exception &e) {
		log(LOG_WARN, std::string("route reload failed: ") + e.what());
		return;
	}

	std::map<RouteKey, std::vector<Route>> next;
	for (auto &r : rows) {
		if (!live.count(r.telegram_bot_id))
			continue;
		next[{r.discord_bot_id, r.discord_channel_id}].push_back(r);
	}

	size_t n = 0;
	for (const auto &kv : next)
		n += kv.second.size();

	{
		std::lock_guard<std::mutex> lk(routes_mtx);
		routes_by_channel.swap(next);
		our_bot_user_ids.swap(bot_ids);
		forwarder_webhooks.swap(hooks);
	}
	log(LOG_DEBUG, "loaded " + std::to_string(n) + " route(s) across " +
			       std::to_string(routes_by_channel.size()) +
			       " bot channel(s)");
}

void DiscordD::Impl::reload(void)
{
	reload_discord_bots();
	std::set<uint64_t> live;
	std::vector<int64_t> ids;
	if (reload_telegram_bots(live, ids))
		reload_routes(live, std::move(ids));
}

void DiscordD::Impl::refresh_loop(void)
{
	while (!stopping.load()) {
		std::unique_lock<std::mutex> lk(wake_mtx);
		wake_cv.wait_for(lk,
				 std::chrono::seconds(cfg.route_refresh_secs),
				 [this] { return stopping.load(); });
		if (stopping.load())
			return;
		lk.unlock();
		reload();
	}
}

/*
 * Telegram caps a message at 4096 UTF-16 code units -- that is the unit its
 * API counts in, so a string of 4-byte emoji hits the cap at half the
 * codepoint count. Split the rendered text into chunks under the cap,
 * preferring to break on a newline so an attachment URL line is never torn
 * in half. Sent sequentially, everything arrives instead of the whole
 * message being rejected with MESSAGE_TOO_LONG and silently dropped.
 */
static std::vector<std::string> split_for_telegram(const std::string &s)
{
	static constexpr size_t MAX_UNITS = 4096;
	std::vector<std::string> out;
	size_t start = 0, i = 0, units = 0, last_nl = 0;

	while (i < s.size()) {
		const unsigned char b = (unsigned char)s[i];
		size_t len = b < 0x80 ? 1 :
			     (b >> 5) == 0x06 ? 2 :
			     (b >> 4) == 0x0E ? 3 :
			     (b >> 3) == 0x1E ? 4 : 1;
		if (i + len > s.size())
			len = 1;
		/* Astral-plane codepoints are a surrogate pair: two units. */
		const size_t cp_units = len == 4 ? 2 : 1;

		if (units + cp_units > MAX_UNITS) {
			size_t cut = last_nl > start ? last_nl : i;
			out.push_back(s.substr(start, cut - start));
			if (cut == last_nl)
				cut++; /* the newline itself is the seam */
			start = cut;
			i = cut;
			units = 0;
			last_nl = start;
			continue;
		}
		if (s[i] == '\n')
			last_nl = i;
		units += cp_units;
		i += len;
	}
	if (start < s.size())
		out.push_back(s.substr(start));
	if (out.empty())
		out.push_back(std::string());
	return out;
}

/*
 * Make the directory recordings wait in, and empty it: a file left there
 * is one TDLib never reported done with before discordd stopped.
 */
void DiscordD::Impl::init_voice_dir(void)
{
	namespace fs = std::filesystem;
	std::error_code ec;
	const fs::path dir = fs::absolute(fs::path(cfg.data_dir) / "voice-tmp",
					  ec);
	if (ec) {
		log(LOG_WARN, "voice notes off: " + ec.message());
		return;
	}
	fs::create_directories(dir, ec);
	if (ec) {
		log(LOG_WARN, "voice notes off: cannot create " +
				      dir.string() + ": " + ec.message());
		return;
	}
	for (const auto &e : fs::directory_iterator(dir, ec))
		fs::remove(e.path(), ec);
	voice_dir = dir.string();
}

/*
 * Download a voice message's recording. At once: the CDN URL is signed and
 * expires. Through gwdiscord's HTTP client, which also bounds how long each
 * step of the exchange may take.
 */
bool DiscordD::Impl::fetch_voice(const gwdiscord::Attachment &a,
				 std::string *bytes, std::string *err) const
{
	if (a.size > MAX_VOICE_NOTE_BYTES) {
		*err = "recording too large (" + std::to_string(a.size) +
		       " bytes)";
		return false;
	}
	std::string host, target;
	if (!split_https_url(a.url, &host, &target)) {
		*err = "not an https URL: " + a.url;
		return false;
	}
	auto http = gwdiscord::beast_transport().http();
	gwdiscord::HttpResponse res = http->get(host, target, {});
	if (!res.ok()) {
		*err = res.status ? "HTTP " + std::to_string(res.status)
				  : res.error;
		return false;
	}
	if (res.body.empty() || res.body.size() > MAX_VOICE_NOTE_BYTES) {
		*err = "recording of " + std::to_string(res.body.size()) +
		       " bytes";
		return false;
	}
	*bytes = std::move(res.body);
	return true;
}

/*
 * Send a voice message's recording to route @r as a Telegram voice note,
 * captioned with the author line. The sender removes the file once TDLib
 * is done uploading it. Returns the sent message's server id, or 0.
 */
int64_t DiscordD::Impl::send_voice_note(const Route &r,
					const gwdiscord::Message &m,
					const gwdiscord::Attachment &a,
					const std::string &bytes,
					int64_t reply_to, std::string *err,
					bool *accepted)
{
	*accepted = false;
	if (voice_dir.empty()) {
		*err = "no directory for recordings";
		return 0;
	}
	const std::string path = voice_dir + "/" + std::to_string(m.id) + "-" +
				 std::to_string(r.id) + "-" +
				 std::to_string(voice_seq++) + ".ogg";
	FILE *f = fopen(path.c_str(), "wb");
	if (!f) {
		*err = "cannot write " + path;
		return 0;
	}
	const bool written = fwrite(bytes.data(), 1, bytes.size(), f) ==
			     bytes.size();
	if (fclose(f) != 0 || !written) {
		std::remove(path.c_str());
		*err = "cannot write " + path;
		return 0;
	}
	pacer.wait_turn(r.telegram_chat_id);
	return tg->sendVoiceNote(r.telegram_bot_id, r.telegram_chat_id, path,
				 (int32_t)std::lround(a.duration_secs),
				 telegram_waveform(a.waveform),
				 author_handle(m) + ":", reply_to, err,
				 accepted);
}

void DiscordD::Impl::on_message(uint64_t bot, const gwdiscord::Message &m,
				 bool edited)
{
	/* Only the routes this bot reads: another bot in the guild has its
	 * own. */
	auto routes = routes_for(bot, m.channel_id);
	if (routes.empty())
		return; /* not a configured channel: nothing to log or send */

	/*
	 * The forwarder's own posts come back as gateway events in a channel
	 * that both receives Telegram messages and is a route's source. They
	 * are copies of Telegram messages archived already: neither archive
	 * nor forward them (the loop guard below would stop the forward;
	 * only this stops the archive's second copy and the author rewrite).
	 * An update without its author (id 0) for such a post would insert
	 * a row with no author, so updates without one are not archived.
	 */
	{
		std::lock_guard<std::mutex> lk(routes_mtx);
		if (is_forwarder_echo(m, forwarder_webhooks))
			return;
	}
	const bool archive = !(edited && m.author.id == 0);

	/*
	 * MESSAGE_UPDATE does not mean "a user edited this". Discord fires it
	 * for its own metadata mutations too -- a link embed resolving, a
	 * flags change -- and those carry edited_timestamp: null, since the
	 * user never touched the message. Treating them as edits stamped
	 * edited_at on messages that were never edited and pushed a no-op
	 * editText per forwarded copy. Such an event may still refresh the
	 * archive (below), but it is not an edit and must not forward.
	 *
	 * Partial update payloads can also omit content entirely; those are
	 * dropped whole rather than overwriting recorded text with "".
	 *
	 * A forward has no content of its own: the archived text is what it
	 * forwarded (archived_content()), and its attachments are archived
	 * with the forward's own.
	 */
	const std::string content = archived_content(m);
	const bool metadata_only = edited && m.edited_timestamp.empty();
	if (metadata_only) {
		if (content.empty())
			return;
		edited = false;
	}

	/* Log first, so the archive is complete even if forwarding fails. */
	if (archive) try {
		db->upsertGuild(m.guild_id, "");
		db->upsertChannel(m.channel_id, m.guild_id, "", 0);
		db->upsertUser(m.author.id, m.author.username,
			       m.author.global_name, m.author.discriminator,
			       m.author.avatar, m.author.bot);
		db->upsertMessage(m.id, m.channel_id, m.guild_id, m.author.id,
				  m.webhook_id, content,
				  m.is_reply() ? m.reference->message_id : 0,
				  gwdiscord::snowflake_created_ms(m.id), edited);
		for (const auto &a : m.attachments) {
			db->upsertAttachment(a.id, m.id, a.filename,
					     a.content_type, a.size, a.url,
					     a.width, a.height);
		}
		/*
		 * A forwarded attachment keyed by an id the archive holds
		 * already (the original's, when its channel is archived
		 * too) stays with the message it was first stored for; only
		 * its URL is refreshed.
		 */
		if (m.snapshot) {
			for (const auto &a : m.snapshot->attachments)
				db->upsertAttachment(a.id, m.id, a.filename,
						     a.content_type, a.size,
						     a.url, a.width, a.height);
		}
	} catch (const std::exception &e) {
		log(LOG_ERROR, std::string("logging failed: ") + e.what());
	}

	/*
	 * A metadata-only update is archived above and goes no further: it is
	 * neither an edit to apply nor a message to send -- forwarding here
	 * would post a pre-start message to Telegram out of order the moment
	 * one of its links unfurled.
	 */
	if (metadata_only)
		return;

	/*
	 * ECHO SUPPRESSION. Two distinct cases, and both are needed:
	 *
	 *  - webhook_id set: the message was posted by a webhook, which is how
	 *    the Telegram -> Discord forwarder writes into Discord. Sending it
	 *    back would loop forever.
	 *  - the author is one of OUR bots: not currently reachable, since
	 *    discordd never posts to Discord, but it costs nothing and closes
	 *    the hole if it ever does. A bot's own message carries bot=true
	 *    and webhook_id=0, so the first check does not cover it.
	 */
	if (m.from_webhook()) {
		log(LOG_DEBUG, "skipping webhook message " +
				       std::to_string(m.id) + " (loop guard)");
		return;
	}
	for (uint64_t uid : bots->user_ids()) {
		if (uid == m.author.id) {
			log(LOG_DEBUG, "skipping our own Discord bot's message");
			return;
		}
	}
	{
		std::lock_guard<std::mutex> lk(routes_mtx);
		for (int64_t uid : our_bot_user_ids) {
			if ((uint64_t)uid == m.author.id) {
				log(LOG_DEBUG, "skipping our own bot's message");
				return;
			}
		}
	}

	if (edited) {
		/*
		 * A voice message cannot be edited on Discord, and what went
		 * to Telegram is a voice note, whose text an edit cannot
		 * replace: edit nothing, as for any other media.
		 */
		if (m.is_voice_message())
			return;
		/*
		 * Apply the edit to what we already sent. One lookup for the
		 * whole event: the per-route filter is applied to the one
		 * result set, instead of re-running the identical query once
		 * per route as the loop below used to.
		 */
		try {
			for (const auto &f : db->getForwarded(m.id)) {
				const Route *route = nullptr;
				for (const auto &r : routes) {
					if (f.route_id == r.id) {
						route = &r;
						break;
					}
				}
				if (!route)
					continue;
				/*
				 * Rendered per route: each has its own content
				 * types. If the edit left nothing this route
				 * forwards, what was sent stays as it is.
				 */
				const std::string text =
					render_message(m, route->types);
				if (text.empty())
					continue;
				/*
				 * Only the head chunk is recorded, so only it
				 * can be edited; an edit that grew past the
				 * cap updates the head and the tail stays as
				 * originally sent.
				 */
				std::string err;
				pacer.wait_turn(f.telegram_chat_id);
				if (!tg->editText(f.telegram_bot_id,
						  f.telegram_chat_id,
						  f.telegram_message_id,
						  split_for_telegram(text)[0],
						  &err))
					log(LOG_WARN, "edit failed: " + err);
			}
		} catch (const std::exception &e) {
			log(LOG_ERROR,
			    std::string("edit fan-out failed: ") + e.what());
		}
		return;
	}

	/* A voice message's recording, once downloaded, for every route. */
	std::optional<std::string> voice_bytes;
	std::string voice_err;

	for (const auto &r : routes) {
		try {
			/* Only the content types this route forwards. */
			const std::string text = render_message(m, r.types);
			if (text.empty()) {
				log(LOG_DEBUG, "nothing in " +
						       std::to_string(m.id) +
						       " for route " +
						       std::to_string(r.id) +
						       " (content types)");
				continue;
			}

			/* A redelivered gateway event must not double-send. */
			if (db->alreadyForwarded(m.id, r.id)) {
				log(LOG_DEBUG, "already forwarded " +
						       std::to_string(m.id));
				continue;
			}

			/*
			 * If this is a reply and the replied-to message has a
			 * Telegram counterpart in the destination chat, thread
			 * the forward onto it. Otherwise send it unthreaded --
			 * better than attaching it to the wrong message.
			 */
			int64_t reply_to = 0;
			if (m.is_reply()) {
				auto t = db->resolveReply(
					m.reference->message_id,
					r.telegram_chat_id);
				if (t) {
					reply_to = t->telegram_message_id;
					log(LOG_DEBUG,
					    "reply maps to telegram message " +
						    std::to_string(reply_to));
				}
			}

			/*
			 * A voice message whose recording is all this route
			 * takes goes as a voice note. It is downloaded once,
			 * for every route; when that or the send fails, the
			 * route gets the recording's link line instead. Once
			 * TDLib has taken the voice note, an unconfirmed
			 * upload may still arrive, so no link line follows:
			 * it would post the message twice.
			 */
			const gwdiscord::Attachment *va =
				voice_note_attachment(m, r.types);
			if (va && render_message(m, r.types, va).empty()) {
				std::string err;
				int64_t sent = 0;
				bool accepted = false;
				if (!voice_bytes && voice_err.empty() &&
				    !fetch_voice(*va, &voice_bytes.emplace(),
						 &voice_err)) {
					voice_bytes.reset();
					if (voice_err.empty())
						voice_err = "download failed";
				}
				if (voice_bytes)
					sent = send_voice_note(r, m, *va,
							       *voice_bytes,
							       reply_to, &err,
							       &accepted);
				else
					err = voice_err;
				if (sent) {
					db->recordForwarded(m.id, r.id,
							    r.telegram_chat_id,
							    sent);
					log(LOG_INFO,
					    "forwarded discord voice message " +
						    std::to_string(m.id) +
						    " -> telegram " +
						    std::to_string(
							    r.telegram_chat_id) +
						    "/" + std::to_string(sent));
					continue;
				}
				if (accepted) {
					log(LOG_WARN,
					    "voice note to chat " +
						    std::to_string(
							    r.telegram_chat_id) +
						    " not confirmed in time; "
						    "not sending its link: " +
						    err);
					continue;
				}
				log(LOG_WARN, "voice note to chat " +
						      std::to_string(
							      r.telegram_chat_id) +
						      " failed, sending its "
						      "link: " + err);
			}

			/*
			 * A rendered message can exceed Telegram's limit --
			 * 4000 chars of content plus an attachment line per
			 * file adds up. Send it in chunks rather than letting
			 * the whole forward fail; the first chunk is the one
			 * recorded, so edits and deletes keep pointing at the
			 * head of the message.
			 */
			const auto chunks = split_for_telegram(text);
			std::string err;
			pacer.wait_turn(r.telegram_chat_id);
			const int64_t sent = tg->sendText(r.telegram_bot_id,
							  r.telegram_chat_id,
							  chunks[0], reply_to,
							  &err);
			if (!sent) {
				log(LOG_WARN, "forward to chat " +
						      std::to_string(r.telegram_chat_id) +
						      " failed: " + err);
				continue;
			}
			db->recordForwarded(m.id, r.id, r.telegram_chat_id,
					    sent);
			for (size_t ci = 1; ci < chunks.size(); ci++) {
				pacer.wait_turn(r.telegram_chat_id);
				if (!tg->sendText(r.telegram_bot_id,
						  r.telegram_chat_id,
						  chunks[ci], sent, &err))
					log(LOG_WARN, "continuation " +
						std::to_string(ci) +
						" failed: " + err);
			}
			log(LOG_INFO, "forwarded discord " +
					      std::to_string(m.id) +
					      " -> telegram " +
					      std::to_string(r.telegram_chat_id) +
					      "/" + std::to_string(sent));
		} catch (const std::exception &e) {
			log(LOG_ERROR,
			    std::string("forward failed: ") + e.what());
		}
	}
}

void DiscordD::Impl::on_delete(uint64_t bot, const gwdiscord::MessageDelete &d)
{
	const auto routes = routes_for(bot, d.channel_id);
	if (routes.empty())
		return;
	std::set<uint64_t> mine;
	for (const auto &r : routes)
		mine.insert(r.id);

	try {
		db->markMessageDeleted(d.id);
		/*
		 * Telegram bots may only delete their own messages, and only
		 * within a limited window, so tombstone the text instead --
		 * the same choice the Telegram -> Discord direction makes.
		 */
		for (const auto &f : db->getForwarded(d.id)) {
			if (!mine.count(f.route_id))
				continue; /* another bot's route */
			std::string err;
			pacer.wait_turn(f.telegram_chat_id);
			/* A voice note has a caption instead of a text. */
			std::string cap_err;
			if (!tg->editText(f.telegram_bot_id, f.telegram_chat_id,
					  f.telegram_message_id,
					  "(deleted on Discord)", &err) &&
			    !tg->editCaption(f.telegram_bot_id,
					     f.telegram_chat_id,
					     f.telegram_message_id,
					     "(deleted on Discord)", &cap_err)) {
				log(LOG_WARN, "tombstone failed: " + err);
			}
		}
		log(LOG_INFO, "tombstoned deleted discord message " +
				      std::to_string(d.id));
	} catch (const std::exception &e) {
		log(LOG_ERROR, std::string("delete handling failed: ") +
				       e.what());
	}
}

DiscordD::DiscordD(Config cfg) : impl_(new Impl())
{
	impl_->cfg = std::move(cfg);
}

DiscordD::~DiscordD(void)
{
	stop();
	if (impl_->refresh_thr.joinable())
		impl_->refresh_thr.join();
	if (impl_->bots)
		impl_->bots->stop_all();
	if (impl_->fwdq)
		impl_->fwdq->stop();
}

void DiscordD::stop(void)
{
	{
		std::lock_guard<std::mutex> lk(impl_->wake_mtx);
		impl_->stopping = true;
	}
	impl_->wake_cv.notify_all();
}

int DiscordD::run(void)
{
	Impl &m = *impl_;

	try {
		m.db = std::make_unique<DB>(m.cfg.db);
		m.db->ping();
	} catch (const std::exception &e) {
		m.log(LOG_ERROR, std::string("database unavailable: ") +
					 e.what());
		return 1;
	}

	m.tg = std::make_unique<TelegramSender>(
		m.cfg.api_id, m.cfg.api_hash, m.cfg.data_dir,
		[&m](int lvl, const std::string &msg) {
			m.log(lvl, "telegram: " + msg);
		});
	m.tg->start();
	m.init_voice_dir();

	gwdiscord::GatewayConfig gcfg;
	gcfg.intents = gwdiscord::intents::MESSAGE_LOGGING;

	/*
	 * The gateway callbacks run on the thread that reads the gateway,
	 * heartbeat acknowledgements included: they only queue a copy of
	 * the event for the bot's worker, which archives and forwards it.
	 */
	m.fwdq = std::make_unique<ForwardQueue>(
		Impl::kQueueCap,
		[&m](const std::string &msg) { m.log(LOG_WARN, msg); });
	DiscordBots::Handlers h;
	h.message = [&m](uint64_t bot, const gwdiscord::Message &msg,
			 bool edited) {
		m.fwdq->push(bot, [&m, bot, msg, edited] {
			m.on_message(bot, msg, edited);
		});
	};
	h.deleted = [&m](uint64_t bot, const gwdiscord::MessageDelete &d) {
		m.fwdq->push(bot, [&m, bot, d] { m.on_delete(bot, d); });
	};
	m.bots = std::make_unique<DiscordBots>(
		gcfg,
		[](const DiscordBotRow &) { return gwdiscord::beast_transport(); },
		[&m](const BotReport &r) { return m.report_discord(r); }, h,
		[&m](int lvl, const std::string &msg) { m.log(lvl, msg); });

	m.reload();
	m.refresh_thr = std::thread([&m] { m.refresh_loop(); });

	{
		std::unique_lock<std::mutex> lk(m.wake_mtx);
		m.wake_cv.wait(lk, [&m] { return m.stopping.load(); });
	}

	if (m.refresh_thr.joinable())
		m.refresh_thr.join();
	/* No new events first, then the workers, then their sender. */
	m.bots->stop_all();
	m.fwdq->stop();
	m.tg->stop();
	m.log(LOG_INFO, "shutting down");
	return 0;
}

} /* namespace discordd */
