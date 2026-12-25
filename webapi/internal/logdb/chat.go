// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package logdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"tgloggerd/webapi/internal/scope"
)

// The chat view's message windows, as web/src/dao/Browse.cpp
// (chatHistory) reads them: one rich row per message, then its edit
// history and link preview in one batch per window, then the senders.

// Chat is a chat the request may read: OpenChat returns one only after
// the scope (or, for a group, its exposure) allowed it, so a window is
// never read without that check.
type Chat struct {
	Group bool
	ID    int64 // the group's chat id, or the other user's id
	// Exposed is whether the group is public on the web
	// (telegram_public_groups.web_public): its chat is public. A group
	// readable over MCP alone is not.
	Exposed bool
	// Count is the private chat's message count; for a group, its
	// msg_count is in GroupInfo.
	Count     int64
	GroupInfo Group
	UserInfo  User
	// Topic limits the windows to one forum topic of a group; 0 is
	// every message.
	Topic int64
	// MediaOnly limits the windows to photos and videos, the messages
	// a photo viewer steps through.
	MediaOnly bool
	sc        scope.Scope
}

// OpenChat is the chat a request asks for: a group the scope sees, or
// that is public on the web (groupQuery); a private chat when the scope sees private chats.
// Anything else is ErrNotFound, whether or not it exists.
func OpenChat(ctx context.Context, db *sql.DB, sc scope.Scope, group bool, id int64) (Chat, error) {
	c := Chat{Group: group, ID: id, sc: sc}
	if group {
		if id >= 0 {
			return Chat{}, ErrNotFound
		}
		cond, args := sc.GroupFilter("g.id")
		rows, err := db.QueryContext(ctx, groupQuery+"WHERE g.id = ? AND ("+cond+
			" OR pg.group_id IS NOT NULL)", append([]any{id}, args...)...)
		if err != nil {
			return Chat{}, err
		}
		gs, err := scanGroups(rows)
		if err != nil {
			return Chat{}, err
		}
		if len(gs) == 0 {
			return Chat{}, ErrNotFound
		}
		c.GroupInfo, c.Exposed = gs[0], gs[0].Exposed
		return c, nil
	}
	if id <= 0 || !sc.SeesPrivate() {
		return Chat{}, ErrNotFound
	}
	us, err := usersByID(ctx, db, sc, []int64{id})
	if err != nil {
		return Chat{}, err
	}
	u, ok := us[id]
	if !ok {
		return Chat{}, ErrNotFound
	}
	c.UserInfo = u
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM telegram_private_messages "+
		"WHERE chat_id = ?", id).Scan(&c.Count); err != nil {
		return Chat{}, err
	}
	return c, nil
}

// Anchor is where a window lies: at most one of Before, After and
// Around; none is the newest messages.
type Anchor struct {
	Before, After, Around *int64
}

// Reply is what a message replies to.
type Reply struct {
	MessageID int64 // the target's message id
	ChatID    int64 // the target's chat
	// Resolved: the target is logged (same table), and the fields
	// below describe it.
	Resolved    bool
	RowID       uint64
	SenderUser  int64
	SenderChat  int64
	Outgoing    bool
	Snippet     string
	ContentType string
	Deleted     bool // the target is marked deleted
	// Extra and FileName are the target's content_extra and its
	// file's name, read only when it has no text: what its summary
	// is made of (a poll's question, a venue's title).
	Extra    []byte
	FileName string
}

// Forward is a forwarded message's origin.
type Forward struct {
	Type       string // user, hidden_user, chat, channel
	SenderName string
	UserID     int64
	ChatID     int64
	MessageID  int64 // the original message's id in ChatID, 0 = unknown
	Date       int64 // when the original was sent (unix), 0 = unknown
}

// Edit is a version of a message before an edit.
type Edit struct {
	At int64 // when the version began (unix)
	// Observed is whether At is when the logger saw the version (one
	// an edit the server hid brought in) rather than a date Telegram
	// gave.
	Observed bool
	Text     string
	// Entities are the version's text entities as stored (a JSON
	// array, UTF-16 offsets), nil for plain text.
	Entities    []byte
	ContentType string
	File        FileRef // ID 0 = none
	// Extra is the version's content_extra (docs/design/message-types.md
	// section 4.2), nil when it has none.
	Extra []byte
}

// LinkPreview is a message's link preview card.
type LinkPreview struct {
	URL         string
	Site        string
	Title       string
	Description string
	Author      string
	// Type is the TDLib preview type, lower-cased without its prefix
	// ("article", "video", "message", ...).
	Type  string
	Photo FileRef // ID 0 = none
	// Extra is the type's own fields (docs/design/message-types.md
	// section 4.8), nil when it has none or was logged before them.
	Extra []byte
	// Media is the preview's own medium (telegram_message_files, role
	// preview_media, position 0); ID 0 = none.
	Media FileRef
	// Files are all its preview_media files, by position
	// (docs/design/message-types.md section 4.3), Media among them.
	Files []MessageFile
	// Target is the archived message a message preview's link names,
	// nil when it names none or that message is not in the archive.
	// It is not checked against any scope: the caller shows it when
	// the scope sees its group or the group is Exposed, as OpenChat
	// lets a request open the chat.
	Target *PreviewTarget
}

// PreviewTarget is a logged group message a link preview points at.
type PreviewTarget struct {
	ChatID    int64
	MessageID int64
	Exposed   bool // its group is public on the web (web_public)
}

// Message is a logged message.
type Message struct {
	RowID           uint64
	ChatID          int64
	MessageID       int64
	SenderUser      int64 // 0 = none
	SenderChat      int64 // 0 = none
	Outgoing        bool
	AuthorSignature string
	IsChannelPost   bool
	Date            int64
	EditDate        int64 // 0 = never edited
	ContentType     string
	ServiceType     string // a service message's action, or ""
	TdlibType       string // the exact TDLib class, or "" when not recorded
	// Extra is content_extra (docs/design/message-types.md section
	// 4.2): written for rows logged since migration 000034, nil for
	// older ones.
	Extra []byte
	Text  string
	// Entities are the text's entities as the daemon stores them
	// (format_entities_json: a JSON array, UTF-16 offsets), nil for
	// plain text.
	Entities []byte
	File     FileRef // ID 0 = none
	// Cover is a video's cover photo (telegram_message_files, role
	// cover, since migration 000036); ID 0 = none.
	Cover FileRef
	// Thumbnail is the still thumbnail Telegram sent with a video,
	// an animation, a video note or a video sticker (role
	// thumbnail); ID 0 = none.
	Thumbnail FileRef
	// Files are the message's other files (telegram_message_files)
	// for the kinds whose detail shows them: a game's photo, an
	// invoice's, paid media's items, a service message's new photo, a
	// rich message's block media and their thumbnails.
	Files     []MessageFile
	DeletedAt int64 // 0 = not deleted
	// DeletedOnRecheck: the deletion was found by a recheck against
	// Telegram (meta.deleted_on_recheck), not seen as it happened.
	DeletedOnRecheck bool
	AlbumID          int64 // 0 = none
	// TopicID is the forum topic of a group message (topic_kind
	// forum, since migration 000034); 0 = none.
	TopicID int64
	Pinned  bool
	// Views, Forwards and Replies are the latest interaction totals,
	// nil when never observed; Reactions their reactions JSON
	// (docs/design/message-types.md section 4.7), nil likewise.
	Views, Forwards, Replies *int64
	Reactions                []byte
	Reply                    *Reply
	Forward                  *Forward
	Edits                    []Edit
	Preview                  *LinkPreview
	// EffectID is the message effect (meta.effect_id); 0 for none.
	EffectID int64
}

// Window is a run of a chat's messages, oldest first, with whether
// more lie either side, and the users and groups its rows name.
type Window struct {
	Messages []Message
	HasOlder bool
	HasNewer bool
	Users    map[int64]User
	Groups   map[int64]Group
}

type chatTables struct {
	msgs, edits, fwd, fk string
	// cols are the columns that differ between the two tables.
	senderUser, senderChat, outgoing, signature, channelPost string
	rSenderUser, rSenderChat, rOutgoing                      string
	// topic is a forum topic's id, NULL elsewhere.
	topic string
}

var (
	groupTables = chatTables{
		msgs: "telegram_group_messages", edits: "telegram_group_message_edits",
		fwd: "telegram_group_message_fwd_info", fk: "group_message_id",
		senderUser: "m.sender_user_id", senderChat: "m.sender_chat_id", outgoing: "0",
		signature: "m.author_signature", channelPost: "m.is_channel_post",
		rSenderUser: "rm.sender_user_id", rSenderChat: "rm.sender_chat_id", rOutgoing: "0",
		topic: "IF(m.topic_kind = 'forum', m.topic_id, NULL)",
	}
	privateTables = chatTables{
		msgs: "telegram_private_messages", edits: "telegram_private_message_edits",
		fwd: "telegram_private_message_fwd_info", fk: "private_message_id",
		senderUser: "m.sender_id", senderChat: "NULL", outgoing: "m.is_outgoing",
		signature: "NULL", channelPost: "0",
		rSenderUser: "rm.sender_id", rSenderChat: "NULL", rOutgoing: "rm.is_outgoing",
		topic: "NULL",
	}
)

func tablesOf(group bool) chatTables {
	if group {
		return groupTables
	}
	return privateTables
}

// deletedOnRecheck is 1 when the daemon marked a message deleted
// because a recheck against Telegram found it gone (it sets
// meta.deleted_on_recheck to JSON true with deleted_at), else 0; a
// NULL meta is 0.
const deletedOnRecheck = "COALESCE(JSON_UNQUOTE(JSON_EXTRACT(m.meta, " +
	"'$.deleted_on_recheck')) = 'true', 0)"

// messageSelect is the rich row of a message, without its WHERE.
func (t chatTables) messageSelect() string {
	return "SELECT m.id, m.chat_id, m.message_id, " + t.senderUser + ", " + t.senderChat +
		", " + t.outgoing + ", " + t.signature + ", " + t.channelPost + ", m.date, m.edit_date, " +
		"m.content_type, COALESCE(m.service_type, ''), COALESCE(m.tdlib_type, ''), " +
		"m.content_extra, COALESCE(m.text, ''), m.entities, COALESCE(m.file_id, 0), " + fileColumnsOf("f") + ", " +
		"UNIX_TIMESTAMP(m.deleted_at), m.media_album_id, " + t.topic + ", m.is_pinned, " +
		"m.view_count, m.forward_count, m.reply_count, m.reactions, " +
		"JSON_UNQUOTE(JSON_EXTRACT(m.meta, '$.effect_id')), " + deletedOnRecheck + ", " +
		"m.reply_to_chat_id, " +
		"m.reply_to_msg_id, fw.origin_type, fw.origin_sender_name, " +
		"fw.origin_sender_user_id, fw.origin_chat_id, fw.origin_message_id, fw.origin_date, " +
		"rm.id, rm.chat_id, rm.message_id, " +
		t.rSenderUser + ", " + t.rSenderChat + ", " + t.rOutgoing + ", " +
		"LEFT(COALESCE(rm.text, ''), 120), rm.content_type, rm.deleted_at IS NOT NULL, " +
		"IF(COALESCE(rm.text, '') = '', rm.content_extra, NULL), " +
		"IF(COALESCE(rm.text, '') = '', (SELECT rf.orig_file_name FROM telegram_files rf " +
		"WHERE rf.id = rm.file_id), NULL) " +
		"FROM " + t.msgs + " m " +
		"LEFT JOIN telegram_files f ON f.id = m.file_id " +
		"LEFT JOIN " + t.fwd + " fw ON fw." + t.fk + " = m.id " +
		"LEFT JOIN " + t.msgs + " rm ON rm.id = m.reply_to_id "
}

func scanMessages(rows *sql.Rows) ([]Message, error) {
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var (
			m                       Message
			sUser, sChat            sql.NullInt64
			sig                     sql.NullString
			fileID                  uint64
			f                       nullFile
			deleted, album, topic   sql.NullInt64
			views, fwds, replies    sql.NullInt64
			rChat, rMsg             sql.NullInt64
			oType, oName            sql.NullString
			oUser, oChat            sql.NullInt64
			oMsg, oDate             sql.NullInt64
			rmID                    sql.NullInt64
			rmChat, rmMsg, rmU, rmC sql.NullInt64
			rmOut, rmDeleted        sql.NullBool
			rmSnippet, rmCtype      sql.NullString
			rmExtra                 []byte
			rmFile                  sql.NullString
			effect                  sql.NullString
		)
		dest := []any{&m.RowID, &m.ChatID, &m.MessageID, &sUser, &sChat, &m.Outgoing, &sig,
			&m.IsChannelPost, &m.Date, &m.EditDate, &m.ContentType, &m.ServiceType,
			&m.TdlibType, &m.Extra, &m.Text, &m.Entities, &fileID}
		dest = append(dest, f.dest()...)
		dest = append(dest, &deleted, &album, &topic, &m.Pinned, &views, &fwds, &replies,
			&m.Reactions, &effect, &m.DeletedOnRecheck, &rChat, &rMsg, &oType, &oName, &oUser, &oChat,
			&oMsg, &oDate, &rmID, &rmChat, &rmMsg, &rmU, &rmC, &rmOut, &rmSnippet, &rmCtype,
			&rmDeleted, &rmExtra, &rmFile)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		m.SenderUser, m.SenderChat = sUser.Int64, sChat.Int64
		m.AuthorSignature = sig.String
		if fileID != 0 {
			m.File = f.ref(fileID)
		}
		m.DeletedAt, m.AlbumID, m.TopicID = deleted.Int64, album.Int64, topic.Int64
		m.Views, m.Forwards, m.Replies = nullPtr(views), nullPtr(fwds), nullPtr(replies)
		// The daemon writes the id as a decimal string; anything
		// else is no effect.
		m.EffectID, _ = strconv.ParseInt(effect.String, 10, 64)
		switch {
		case rmID.Valid:
			m.Reply = &Reply{MessageID: rmMsg.Int64, ChatID: rmChat.Int64, Resolved: true,
				RowID: uint64(rmID.Int64), SenderUser: rmU.Int64, SenderChat: rmC.Int64,
				Outgoing: rmOut.Bool, Snippet: rmSnippet.String, ContentType: rmCtype.String,
				Deleted: rmDeleted.Bool, Extra: rmExtra, FileName: rmFile.String}
		case rMsg.Valid:
			chat := m.ChatID
			if rChat.Valid {
				chat = rChat.Int64
			}
			m.Reply = &Reply{MessageID: rMsg.Int64, ChatID: chat}
		}
		if oType.Valid {
			m.Forward = &Forward{Type: oType.String, SenderName: oName.String,
				UserID: oUser.Int64, ChatID: oChat.Int64, MessageID: oMsg.Int64,
				Date: oDate.Int64}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func nullPtr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// windowCond is the condition, and its values, that keeps the windows
// to a group's forum topic (Chat.Topic) and to photos and videos
// (Chat.MediaOnly); "" with neither. The (chat_id, topic_kind,
// topic_id) index reads only a topic's rows. The media are picked out
// while walking the chat's own rows in message order, which is short
// where photos are common and at worst reads the chat once.
func (c Chat) windowCond(alias string) (string, []any) {
	var (
		cond string
		args []any
	)
	if c.Topic != 0 && c.Group {
		cond = "AND " + alias + "topic_kind = 'forum' AND " + alias + "topic_id = ? "
		args = append(args, c.Topic)
	}
	if c.MediaOnly {
		cond += "AND " + alias + "content_type IN ('photo', 'video') "
	}
	return cond, args
}

// albumEdge is how many more rows of an album cut by a window's edge
// are read to complete it: Telegram albums hold at most ten items.
const albumEdge = 10

// Window reads the window of c at a with at most limit messages, plus
// the rest of an album the window's edges cut, so that a message folds
// into the same album bubble whichever window it comes in.
func (c Chat) Window(ctx context.Context, db *sql.DB, a Anchor, limit int) (Window, error) {
	t := tablesOf(c.Group)
	tc, targs := c.windowCond("m.")
	sel := t.messageSelect() + "WHERE m.chat_id = ? " + tc
	var (
		ms  []Message
		err error
	)
	query := func(cond string, desc bool, n int, args ...any) ([]Message, error) {
		order := "ASC"
		if desc {
			order = "DESC"
		}
		q := sel + cond + " ORDER BY m.message_id " + order + " LIMIT ?"
		rows, err := db.QueryContext(ctx, q, append(append(append([]any{c.ID}, targs...), args...), n)...)
		if err != nil {
			return nil, err
		}
		got, err := scanMessages(rows)
		if desc {
			slices.Reverse(got)
		}
		return got, err
	}
	switch {
	case a.Before != nil:
		ms, err = query("AND m.message_id < ?", true, limit, *a.Before)
	case a.After != nil:
		ms, err = query("AND m.message_id > ?", false, limit, *a.After)
	case a.Around != nil:
		// The message itself and the older half, then the newer ones
		// to fill the window.
		ms, err = query("AND m.message_id <= ?", true, limit-limit/2, *a.Around)
		if err == nil {
			var newer []Message
			newer, err = query("AND m.message_id > ?", false, limit-len(ms), *a.Around)
			ms = append(ms, newer...)
		}
	default:
		ms, err = query("", true, limit)
	}
	if err != nil {
		return Window{}, err
	}
	w := Window{Messages: ms}
	if len(ms) > 0 {
		if first := ms[0]; first.AlbumID != 0 {
			more, err := query("AND m.media_album_id = ? AND m.message_id < ?", true,
				albumEdge, first.AlbumID, first.MessageID)
			if err != nil {
				return Window{}, err
			}
			w.Messages = append(more, w.Messages...)
		}
		if last := ms[len(ms)-1]; last.AlbumID != 0 {
			more, err := query("AND m.media_album_id = ? AND m.message_id > ?", false,
				albumEdge, last.AlbumID, last.MessageID)
			if err != nil {
				return Window{}, err
			}
			w.Messages = append(w.Messages, more...)
		}
		lo, hi := w.Messages[0].MessageID, w.Messages[len(w.Messages)-1].MessageID
		if w.HasOlder, err = c.exists(ctx, db, "message_id < ?", lo); err != nil {
			return Window{}, err
		}
		if w.HasNewer, err = c.exists(ctx, db, "message_id > ?", hi); err != nil {
			return Window{}, err
		}
	} else if a.Before != nil || a.After != nil || a.Around != nil {
		// An empty window past one end still says whether the chat
		// goes on at the other.
		var at int64
		switch {
		case a.Before != nil:
			at = *a.Before
		case a.After != nil:
			at = *a.After
		default:
			at = *a.Around
		}
		if w.HasOlder, err = c.exists(ctx, db, "message_id < ?", at); err != nil {
			return Window{}, err
		}
		if w.HasNewer, err = c.exists(ctx, db, "message_id > ?", at); err != nil {
			return Window{}, err
		}
	}
	if err := c.complete(ctx, db, w.Messages); err != nil {
		return Window{}, err
	}
	if err := c.names(ctx, db, &w); err != nil {
		return Window{}, err
	}
	return w, nil
}

func (c Chat) exists(ctx context.Context, db *sql.DB, cond string, arg int64) (bool, error) {
	var one int
	tc, targs := c.windowCond("")
	err := db.QueryRowContext(ctx, "SELECT 1 FROM "+tablesOf(c.Group).msgs+
		" WHERE chat_id = ? "+tc+"AND "+cond+" LIMIT 1",
		append(append([]any{c.ID}, targs...), arg)...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// DateAnchor is the first message at or after the unix time ts, for a
// jump to a date; ok is false when nothing is that recent. It orders by
// date alone, which the (chat_id, date, ...) index gives without a
// sort.
func (c Chat) DateAnchor(ctx context.Context, db *sql.DB, ts int64) (int64, bool, error) {
	var id int64
	tc, targs := c.windowCond("")
	err := db.QueryRowContext(ctx, "SELECT message_id FROM "+tablesOf(c.Group).msgs+
		" WHERE chat_id = ? "+tc+"AND date >= ? ORDER BY date LIMIT 1",
		append(append([]any{c.ID}, targs...), ts)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

// Topic is a forum topic as last seen (telegram_forum_topics).
type Topic struct {
	ID     int64
	Name   string
	Color  int64
	Closed bool
	Hidden bool
	// IconEmoji is the icon's custom emoji; 0 for none.
	IconEmoji int64
}

// Topics are a group's forum topics, pinned ones first, then the
// newest; none for a private chat or a group that is not a forum.
func (c Chat) Topics(ctx context.Context, db *sql.DB) ([]Topic, error) {
	out := []Topic{}
	if !c.Group {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT topic_id, name, icon_color, is_closed, is_hidden, "+
		"COALESCE(icon_custom_emoji_id, 0) "+
		"FROM telegram_forum_topics WHERE chat_id = ? "+
		"ORDER BY is_pinned DESC, creation_date DESC, topic_id DESC", c.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Topic
		if err := rows.Scan(&t.ID, &t.Name, &t.Color, &t.Closed, &t.Hidden, &t.IconEmoji); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// topic is one of a group's forum topics, nil when it was never seen.
func (c Chat) topic(ctx context.Context, db *sql.DB, id int64) (*Topic, error) {
	var t Topic
	err := db.QueryRowContext(ctx, "SELECT topic_id, name, icon_color, is_closed, is_hidden, "+
		"COALESCE(icon_custom_emoji_id, 0) "+
		"FROM telegram_forum_topics WHERE chat_id = ? AND topic_id = ?", c.ID, id).
		Scan(&t.ID, &t.Name, &t.Color, &t.Closed, &t.Hidden, &t.IconEmoji)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// knownMembersSQL counts a group's distinct senders and admins. The
// senders are read from the (chat_id, sender_user_id) index alone, in
// its order, so the GROUP BY streams; the hint says so, because left
// to itself the optimizer may pick a skip scan over every sender of
// the archive (sender_user_id, chat_id) or the (chat_id, date) index
// with a deduplicating temporary table, by statistics that change
// with each recalculation. It goes on the derived table's SELECT: the
// outer one ignores it.
const knownMembersSQL = "SELECT COUNT(*) FROM (" +
	"SELECT /*+ INDEX(telegram_group_messages idx_group_messages_chat_sender) */ " +
	"sender_user_id AS uid FROM telegram_group_messages " +
	"WHERE chat_id = ? AND sender_user_id IS NOT NULL GROUP BY sender_user_id " +
	"UNION SELECT user_id FROM telegram_group_admins WHERE group_id = ?) known"

// KnownMembers is how many people the archive has seen in a group:
// the distinct users who sent a message there and its administrators.
// The logger does not record Telegram's own member count, so this is
// what the chat header can say; 0 for a private chat. It goes through
// the count cache: it does not depend on the viewer, and every caller
// has checked that the viewer sees the group.
func (c Chat) KnownMembers(ctx context.Context, db *sql.DB) (int64, error) {
	if !c.Group {
		return 0, nil
	}
	return countInt(ctx, db, knownMembersSQL, c.ID, c.ID)
}

func idList(ms []Message) string {
	var b strings.Builder
	for i, m := range ms {
		if i > 0 {
			b.WriteString(",")
		}
		// Our own integers, so inlining them is safe.
		b.WriteString(strconv.FormatUint(m.RowID, 10))
	}
	return b.String()
}

// complete adds the edit histories and link previews of ms, one query
// each for the whole window.
func (c Chat) complete(ctx context.Context, db *sql.DB, ms []Message) error {
	if len(ms) == 0 {
		return nil
	}
	return completeMessages(ctx, db, c.Group, ms)
}

// completeMessages adds the edit histories, covers and link previews
// of ms, one query each for all of them.
//
// Versions are read for every row, not only those with an edit_date:
// an edit the server hides (edit_hide) reaches the daemon with
// edit_date 0, which it keeps, recording the replaced content as a
// version stamped 0. Such a message has versions and edit_date 0: it
// was edited, at a time nobody was told.
func completeMessages(ctx context.Context, db *sql.DB, group bool, ms []Message) error {
	t := tablesOf(group)
	byRow := make(map[uint64]*Message, len(ms))
	for i := range ms {
		byRow[ms[i].RowID] = &ms[i]
	}
	if len(ms) > 0 {
		rows, err := db.QueryContext(ctx, "SELECT e."+t.fk+", e.edit_date, "+
			"UNIX_TIMESTAMP(e.created_at), COALESCE(e.text, ''), e.entities, e.content_type, "+
			"COALESCE(e.file_id, 0), "+fileColumnsOf("f")+
			", e.content_extra FROM "+t.edits+" e LEFT JOIN telegram_files f ON f.id = e.file_id "+
			"WHERE e."+t.fk+" IN ("+idList(ms)+") ORDER BY e.id")
		if err != nil {
			return err
		}
		// replaced is when each message's latest version so far was
		// replaced (its row written).
		replaced := map[uint64]int64{}
		for rows.Next() {
			var (
				mid     uint64
				e       Edit
				written int64
				fileID  uint64
				f       nullFile
			)
			dest := append([]any{&mid, &e.At, &written, &e.Text, &e.Entities, &e.ContentType,
				&fileID}, f.dest()...)
			if err := rows.Scan(append(dest, &e.Extra)...); err != nil {
				rows.Close()
				return err
			}
			if fileID != 0 {
				e.File = f.ref(fileID)
			}
			if m := byRow[mid]; m != nil {
				// A version stamped 0 began when the message was
				// sent when it is the first; a later one came with an
				// edit the server hid, at a time unknown, and is
				// dated when it was seen: when the version before it
				// was replaced.
				if e.At == 0 {
					e.At = m.Date
					if len(m.Edits) > 0 {
						e.At = replaced[mid]
						e.Observed = true
					}
				}
				replaced[mid] = written
				m.Edits = append(m.Edits, e)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if err := completeCovers(ctx, db, t, byRow, ms); err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, "SELECT p."+t.fk+", p.url, p.site_name, p.title, "+
		"LEFT(COALESCE(p.description, ''), 1000), p.author, p.type, p.extra, "+
		"COALESCE(p.photo_file_id, 0), "+fileColumnsOf("f")+" FROM telegram_link_previews p "+
		"LEFT JOIN telegram_files f ON f.id = p.photo_file_id WHERE p."+t.fk+
		" IN ("+idList(ms)+")")
	if err != nil {
		return err
	}
	var (
		previews []*LinkPreview
		with     []Message
	)
	for rows.Next() {
		var (
			mid   uint64
			p     LinkPreview
			photo uint64
			f     nullFile
		)
		dest := append([]any{&mid, &p.URL, &p.Site, &p.Title, &p.Description, &p.Author,
			&p.Type, &p.Extra, &photo}, f.dest()...)
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return err
		}
		if photo != 0 {
			p.Photo = f.ref(photo)
		}
		if m := byRow[mid]; m != nil {
			m.Preview = &p
			previews = append(previews, &p)
			with = append(with, *m)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := previewMedia(ctx, db, t, byRow, with); err != nil {
		return err
	}
	return previewTargets(ctx, db, previews)
}

// previewMedia adds the preview_media files of the previews of with,
// the messages among byRow that have one, in one query.
func previewMedia(ctx context.Context, db *sql.DB, t chatTables, byRow map[uint64]*Message, with []Message) error {
	if len(with) == 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, "SELECT mf."+t.fk+", mf.position, mf.file_id, "+
		fileColumnsOf("f")+" FROM telegram_message_files mf JOIN telegram_files f ON f.id = mf.file_id "+
		"WHERE mf."+t.fk+" IN ("+idList(with)+") AND mf.role = 'preview_media' "+
		"ORDER BY mf."+t.fk+", mf.position")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			mid, fileID uint64
			mf          = MessageFile{Role: "preview_media"}
			f           nullFile
		)
		if err := rows.Scan(append([]any{&mid, &mf.Position, &fileID}, f.dest()...)...); err != nil {
			return err
		}
		m := byRow[mid]
		if m == nil || m.Preview == nil {
			continue
		}
		mf.File = f.ref(fileID)
		if mf.Position == 0 {
			m.Preview.Media = mf.File
		}
		m.Preview.Files = append(m.Preview.Files, mf)
	}
	return rows.Err()
}

// messageLink is the target of a message preview's link as the daemon
// keeps it in extra: TDLib's chat id or a public username, and the
// message's server id.
type messageLink struct {
	ChatID    int64  `json:"chat_id"`
	Username  string `json:"username"`
	MessageID int64  `json:"message_id"`
}

// previewTargets sets the Target of the message previews among ps whose
// link names a logged group message: a username resolves to the group
// that holds it as an active username now (telegram_group_usernames,
// whose collation compares case-insensitively). Two queries at most,
// whatever the number of previews.
func previewTargets(ctx context.Context, db *sql.DB, ps []*LinkPreview) error {
	links := map[*LinkPreview]messageLink{}
	var names []any
	seen := map[string]bool{}
	for _, p := range ps {
		if p.Type != "message" || len(p.Extra) == 0 {
			continue
		}
		var l messageLink
		if json.Unmarshal(p.Extra, &l) != nil || l.MessageID <= 0 ||
			(l.ChatID >= 0 && l.Username == "") {
			continue
		}
		l.Username = strings.ToLower(l.Username)
		links[p] = l
		if l.ChatID >= 0 && !seen[l.Username] {
			seen[l.Username] = true
			names = append(names, l.Username)
		}
	}
	if len(links) == 0 {
		return nil
	}
	owners := map[string]int64{}
	if len(names) > 0 {
		rows, err := db.QueryContext(ctx, "SELECT username, group_id FROM telegram_group_usernames "+
			"WHERE username IN ("+placeholders(len(names))+") AND kind = 'active' "+
			"AND group_id IS NOT NULL", names...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var (
				name string
				id   int64
			)
			if err := rows.Scan(&name, &id); err != nil {
				rows.Close()
				return err
			}
			owners[strings.ToLower(name)] = id
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	type key struct{ chat, msg int64 }
	want := map[key]bool{}
	var conds []string
	var args []any
	for p, l := range links {
		if l.ChatID >= 0 {
			l.ChatID = owners[l.Username]
			if l.ChatID == 0 {
				delete(links, p)
				continue
			}
			links[p] = l
		}
		k := key{l.ChatID, l.MessageID}
		if !want[k] {
			want[k] = true
			conds = append(conds, "(m.chat_id = ? AND m.message_id = ?)")
			args = append(args, k.chat, k.msg)
		}
	}
	if len(conds) == 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, "SELECT m.chat_id, m.message_id, pg.group_id IS NOT NULL "+
		"FROM telegram_group_messages m LEFT JOIN telegram_public_groups pg "+
		"ON pg.group_id = m.chat_id AND pg.web_public = 1 "+
		"WHERE "+strings.Join(conds, " OR "), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := map[key]*bool{}
	for rows.Next() {
		var (
			k       key
			exposed bool
		)
		if err := rows.Scan(&k.chat, &k.msg, &exposed); err != nil {
			return err
		}
		found[k] = &exposed
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for p, l := range links {
		if e := found[key{l.ChatID, l.MessageID}]; e != nil {
			p.Target = &PreviewTarget{ChatID: l.ChatID, MessageID: l.MessageID, Exposed: *e}
		}
	}
	return nil
}

// MessageFile is a file of a message beyond its main one
// (telegram_message_files, docs/design/message-types.md section 4.3).
type MessageFile struct {
	Role     string // cover, paid, game, invoice, ...
	Position int
	File     FileRef
}

// filesKinds are the content types whose other files the chat shows,
// and the roles it reads for each.
var filesKinds = map[string]string{
	"video":      "'cover', 'thumbnail'",
	"animation":  "'thumbnail'",
	"video_note": "'thumbnail'",
	"sticker":    "'thumbnail'",
	"game":       "'game'",
	"invoice":    "'invoice'",
	"paid_media": "'paid'",
	// A giveaway's prize sticker (role gift).
	"giveaway": "'gift'",
	// The media of a rich message's page blocks, by position, and the
	// still thumbnails of its videos and animations, each at the
	// position of its medium.
	"rich": "'rich', 'thumbnail'",
	// A new group photo, or a profile photo suggested (role
	// chat_photo, and an animated one's video), a chat background's
	// image (role background) and a gift's stickers (role gift), for
	// the service message's detail.
	"service": "'chat_photo', 'background', 'gift'",
}

// completeCovers adds the cover photos and the thumbnails of the
// videos among ms and the files of the other kinds filesKinds names,
// in one query.
func completeCovers(ctx context.Context, db *sql.DB, t chatTables, byRow map[uint64]*Message, ms []Message) error {
	var with []Message
	for _, m := range ms {
		if filesKinds[m.ContentType] != "" {
			with = append(with, m)
		}
	}
	if len(with) == 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, "SELECT mf."+t.fk+", mf.role, mf.position, mf.file_id, "+
		fileColumnsOf("f")+" FROM telegram_message_files mf JOIN telegram_files f ON f.id = mf.file_id "+
		"WHERE mf."+t.fk+" IN ("+idList(with)+") AND mf.role IN ('cover', 'thumbnail', 'game', 'invoice', 'paid', 'chat_photo', 'rich', 'background', 'gift') "+
		"ORDER BY mf."+t.fk+", mf.role, mf.position")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			mid, fileID uint64
			mf          MessageFile
			f           nullFile
		)
		if err := rows.Scan(append([]any{&mid, &mf.Role, &mf.Position, &fileID}, f.dest()...)...); err != nil {
			return err
		}
		m := byRow[mid]
		// Only the roles of the message's own kind: a row's kind may
		// have changed with an edit, leaving another kind's files.
		if m == nil || !strings.Contains(filesKinds[m.ContentType], "'"+mf.Role+"'") {
			continue
		}
		mf.File = f.ref(fileID)
		switch mf.Role {
		case "cover":
			if mf.Position == 0 {
				m.Cover = mf.File
			}
			continue
		case "thumbnail":
			// A rich message has no main file: its thumbnails are
			// its blocks' (rich.go pairs them by position).
			if m.ContentType == "rich" {
				break
			}
			if mf.Position == 0 {
				m.Thumbnail = mf.File
			}
			continue
		}
		m.Files = append(m.Files, mf)
	}
	return rows.Err()
}

// names loads the users and groups the window's messages name: senders,
// reply targets' senders, forward origins.
func (c Chat) names(ctx context.Context, db *sql.DB, w *Window) error {
	var users, groups []int64
	for _, m := range w.Messages {
		users = append(users, m.SenderUser)
		groups = append(groups, m.SenderChat)
		if r := m.Reply; r != nil && r.Resolved {
			users = append(users, r.SenderUser)
			groups = append(groups, r.SenderChat)
		}
		if f := m.Forward; f != nil {
			users = append(users, f.UserID)
			groups = append(groups, f.ChatID)
		}
	}
	var err error
	if w.Users, err = usersByID(ctx, db, c.sc, users); err != nil {
		return err
	}
	w.Groups, err = groupsByID(ctx, db, groups)
	return err
}
