// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD__MESSAGE_IDS_HPP
#define TGLOGGERD__MESSAGE_IDS_HPP

#include <cstdint>

namespace tgloggerd {

/*
 * Convert a TDLib message id to the server (Bot API / t.me) message id.
 *
 * TDLib cannot use the server identifier as its message_id (it also orders
 * local-only messages by it), so it packs the server id shifted left by 20
 * bits: a real server message id is divisible by 2^20 and the server id is
 * that value >> 20 (e.g. 1205367472128 = 1149528 << 20). Messages that exist
 * only locally are not divisible by 2^20 and have no server id, so they are
 * left unchanged. Apply this ONLY to ids stored in the database, never to an
 * id handed back to a TDLib API call (e.g. getMessage), which needs the raw
 * TDLib id.
 */
constexpr int64_t kTdMsgIdShift = 1048576; /* 2^20 */

inline int64_t to_server_msg_id(int64_t td_id)
{
	if (td_id != 0 && (td_id % kTdMsgIdShift) == 0)
		return td_id / kTdMsgIdShift;
	return td_id;
}

/*
 * Whether a TDLib message id names a message that exists on the server.
 *
 * The others exist only inside this TDLib instance: a message still being
 * sent, which gets its real id once the server accepts it, and a "local"
 * message TDLib makes up itself and shows in a chat (seen in practice as a
 * sticker authored by the group, appearing in groups the account has just
 * been let into). Neither has a server id, and neither is anything a member
 * of the chat sent, so they are not logged.
 *
 * Storing one is worse than noise. Its raw id is kept as it is, and such ids
 * are either huge, so the message sorts as the newest in the chat for ever,
 * or tiny (2, for the first local message of an empty chat), so it collides
 * with the real server message of that number and is merged into its row.
 */
inline bool is_server_msg_id(int64_t td_id)
{
	return td_id != 0 && (td_id % kTdMsgIdShift) == 0;
}

} /* namespace tgloggerd */

#endif /* #ifndef TGLOGGERD__MESSAGE_IDS_HPP */
