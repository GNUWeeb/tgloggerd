// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Ammar Faizi <ammarfaizi2@gnuweeb.org>
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#include "dao/Accounts.hpp"

#include <coroutine>
#include <memory>
#include <stdexcept>
#include <utility>
#include <vector>

namespace tgweb::dao::accounts {

namespace {

/*
 * Awaits the commit of a transaction. Drogon has no commit call: it
 * commits when the transaction's last reference goes, and reports the
 * outcome to the commit callback only.
 */
struct CommitAwaiter : public drogon::CallbackAwaiter<bool> {
	explicit CommitAwaiter(std::shared_ptr<drogon::orm::Transaction> tx)
		: tx_(std::move(tx))
	{
	}

	void await_suspend(std::coroutine_handle<> handle)
	{
		tx_->setCommitCallback([this, handle](bool ok) {
			setValue(ok);
			handle.resume();
		});
		tx_.reset();
	}

private:
	std::shared_ptr<drogon::orm::Transaction> tx_;
};

/* A GROUP_CONCAT list for the audit detail, "none" for no rows. */
std::string listText(const drogon::orm::Field &f)
{
	return f.isNull() ? std::string("none") : f.as<std::string>();
}

} /* namespace */

drogon::Task<SeedResult> seedAdmin(drogon::orm::DbClientPtr db,
				   std::string username,
				   std::string passwordHash)
{
	/*
	 * One transaction: lock the account (if any) and read what it had,
	 * upsert it as an active superadmin, drop what only an admin or a
	 * member has, and audit it, the way a role change and a password
	 * reset through the accounts API do. The epoch bump ends every
	 * session of the account on both services. The unqualified
	 * session_epoch is the stored row's; n.session_epoch would be the
	 * new row's default.
	 */
	auto tx = co_await db->newTransactionCoro();
	SeedResult res;
	try {
		auto cur = co_await tx->execSqlCoro(
			"SELECT id, username, role, is_active, hide_private, join_chat, "
			"(SELECT GROUP_CONCAT(federation_id ORDER BY federation_id) "
			"FROM web_federation_admins a WHERE a.web_user_id = u.id) AS admin_of, "
			"(SELECT GROUP_CONCAT(federation_id ORDER BY federation_id) "
			"FROM web_federation_members m WHERE m.web_user_id = u.id) AS federations, "
			"(SELECT GROUP_CONCAT(group_id ORDER BY group_id) "
			"FROM web_admin_hidden_groups h WHERE h.web_user_id = u.id) AS hidden, "
			"(SELECT GROUP_CONCAT(ability ORDER BY ability) "
			"FROM web_member_abilities b WHERE b.web_user_id = u.id) AS abilities "
			"FROM web_users u WHERE username = ? FOR UPDATE",
			username);

		co_await tx->execSqlCoro(
			"INSERT INTO web_users (username, password_hash, role, is_active) "
			"VALUES (?, ?, 'superadmin', 1) AS n "
			"ON DUPLICATE KEY UPDATE "
			"password_hash = n.password_hash, role = 'superadmin', "
			"is_active = 1, must_change_password = 0, hide_private = 0, "
			"join_chat = 0, session_epoch = session_epoch + 1",
			username, passwordHash);

		std::string action, detail;
		if (cur.empty()) {
			auto rows = co_await tx->execSqlCoro(
				"SELECT id, username FROM web_users WHERE username = ?",
				username);
			if (rows.empty())
				throw std::runtime_error("the new account is not there");
			res.id       = rows[0]["id"].as<uint64_t>();
			res.username = rows[0]["username"].as<std::string>();
			res.created  = true;
			action = "account_create";
			detail = res.username + " role=superadmin seed-admin";
		} else {
			const auto &r = cur[0];
			res.id          = r["id"].as<uint64_t>();
			res.username    = r["username"].as<std::string>();
			res.oldRole     = r["role"].as<std::string>();
			res.wasActive   = r["is_active"].as<int>() != 0;
			res.created     = false;

			std::vector<std::string> parts;
			if (res.oldRole != "superadmin")
				parts.push_back("role " + res.oldRole + "->superadmin");
			if (!res.wasActive)
				parts.push_back("enabled");
			if (!r["admin_of"].isNull())
				parts.push_back("admin_of " + listText(r["admin_of"]) + "->none");
			if (!r["federations"].isNull())
				parts.push_back("federations " + listText(r["federations"]) + "->none");
			if (!r["hidden"].isNull())
				parts.push_back("hide_groups " + listText(r["hidden"]) + "->none");
			if (r["hide_private"].as<int>() != 0)
				parts.push_back("hide_private off");
			if (r["join_chat"].as<int>() != 0)
				parts.push_back("join_chat off");
			if (!r["abilities"].isNull())
				parts.push_back("abilities " + listText(r["abilities"]) + "->none");
			parts.push_back("password");
			parts.push_back("seed-admin");

			/* A member's grants go with its filings (ON DELETE CASCADE). */
			for (const char *table : {"web_federation_admins",
						  "web_federation_members",
						  "web_admin_hidden_groups",
						  "web_member_abilities"})
				co_await tx->execSqlCoro(std::string("DELETE FROM ") + table +
							 " WHERE web_user_id = ?", res.id);

			action = "account_update";
			for (size_t i = 0; i < parts.size(); i++)
				detail += (i ? "; " : "") + parts[i];
		}

		/* By no account, from no address, as assign-owner writes. */
		co_await tx->execSqlCoro(
			"INSERT INTO web_audit (web_user_id, target_user_id, action, ip, detail) "
			"VALUES (NULL, ?, ?, NULL, LEFT(?, 255))",
			res.id, action, detail);
	} catch (...) {
		tx->rollback();
		throw;
	}

	if (!co_await CommitAwaiter(std::move(tx)))
		throw std::runtime_error("the transaction did not commit");
	co_return res;
}

drogon::Task<std::optional<WebUser>> findByUsername(drogon::orm::DbClientPtr db,
						    std::string username)
{
	auto rows = co_await db->execSqlCoro(
		"SELECT id, username, password_hash, role, is_active, "
		"session_epoch FROM web_users WHERE username = ?",
		username);

	if (rows.empty())
		co_return std::nullopt;

	const auto &r = rows[0];
	WebUser u;
	u.id           = r["id"].as<uint64_t>();
	u.username     = r["username"].as<std::string>();
	u.passwordHash = r["password_hash"].as<std::string>();
	u.role         = r["role"].as<std::string>();
	u.isActive     = r["is_active"].as<int>() != 0;
	u.epoch        = r["session_epoch"].as<uint32_t>();
	co_return u;
}

drogon::Task<std::optional<WebUser>> findById(drogon::orm::DbClientPtr db,
					      uint64_t id)
{
	auto rows = co_await db->execSqlCoro(
		"SELECT id, username, password_hash, role, is_active, "
		"session_epoch FROM web_users WHERE id = ?",
		id);

	if (rows.empty())
		co_return std::nullopt;

	const auto &r = rows[0];
	WebUser u;
	u.id           = r["id"].as<uint64_t>();
	u.username     = r["username"].as<std::string>();
	u.passwordHash = r["password_hash"].as<std::string>();
	u.role         = r["role"].as<std::string>();
	u.isActive     = r["is_active"].as<int>() != 0;
	u.epoch        = r["session_epoch"].as<uint32_t>();
	co_return u;
}

drogon::Task<uint32_t> setPassword(drogon::orm::DbClientPtr db, uint64_t id,
				   std::string passwordHash)
{
	/* Bump the epoch in the same statement so the change is atomic, then read
	 * back the new value to re-issue the caller's cookie. A password the
	 * account chose itself ends a forced change (must_change_password). */
	co_await db->execSqlCoro(
		"UPDATE web_users "
		"SET password_hash = ?, session_epoch = session_epoch + 1, "
		"must_change_password = 0 "
		"WHERE id = ?",
		passwordHash, id);

	auto rows = co_await db->execSqlCoro(
		"SELECT session_epoch FROM web_users WHERE id = ?", id);
	co_return rows.empty() ? 0u : rows[0]["session_epoch"].as<uint32_t>();
}

} /* namespace tgweb::dao::accounts */
