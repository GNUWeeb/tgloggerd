// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package webdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// The MCP read record (web_mcp_reads, web migration 000021): one row
// per tools/call the /mcp endpoint ran, with what it named and got,
// never what it asked for (decisions/2026-12-21-mcp-read-log.md).

// MCPRead is one recorded tools/call.
type MCPRead struct {
	ID       uint64
	CalledAt time.Time
	TokenID  uint64
	// OwnerID is the token's owner at the call, 0 for none (the
	// superadmins').
	OwnerID  uint64
	Client   string
	Tool     string
	ChatIDs  []int64
	Items    int
	Outcome  string
	Duration time.Duration
}

// MaxMCPReadClient is how many characters of the client a row keeps.
const MaxMCPReadClient = 255

// InsertMCPReads writes reads in one statement.
func InsertMCPReads(ctx context.Context, db *sql.DB, reads []MCPRead) error {
	if len(reads) == 0 {
		return nil
	}
	var q strings.Builder
	q.WriteString("INSERT INTO web_mcp_reads (called_at, token_id, owner_id, client, tool, " +
		"chat_ids, items, outcome, duration_ms) VALUES ")
	args := make([]any, 0, 9*len(reads))
	for i, r := range reads {
		if i > 0 {
			q.WriteString(", ")
		}
		q.WriteString("(FROM_UNIXTIME(?), ?, ?, ?, ?, ?, ?, ?, ?)")
		ids := r.ChatIDs
		if ids == nil {
			ids = []int64{}
		}
		chats, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		var owner any
		if r.OwnerID != 0 {
			owner = r.OwnerID
		}
		args = append(args, r.CalledAt.Unix(), r.TokenID, owner, clipText(r.Client, MaxMCPReadClient),
			r.Tool, string(chats), max(r.Items, 0), r.Outcome, r.Duration.Milliseconds())
	}
	_, err := db.ExecContext(ctx, q.String(), args...)
	return err
}

// MCPReads is token's records, newest first: at most limit of them,
// those with an id below before when it is not 0.
func MCPReads(ctx context.Context, db *sql.DB, token, before uint64, limit int) ([]MCPRead, error) {
	q := "SELECT id, UNIX_TIMESTAMP(called_at), token_id, COALESCE(owner_id, 0), client, tool, " +
		"chat_ids, items, outcome, duration_ms FROM web_mcp_reads WHERE token_id = ? "
	args := []any{token}
	if before != 0 {
		q += "AND id < ? "
		args = append(args, before)
	}
	q += "ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPRead{}
	for rows.Next() {
		var (
			r     MCPRead
			at    float64
			chats []byte
			ms    int64
		)
		if err := rows.Scan(&r.ID, &at, &r.TokenID, &r.OwnerID, &r.Client, &r.Tool, &chats,
			&r.Items, &r.Outcome, &ms); err != nil {
			return nil, err
		}
		r.CalledAt = time.Unix(int64(at), 0).UTC()
		r.Duration = time.Duration(ms) * time.Millisecond
		r.ChatIDs = []int64{}
		if err := json.Unmarshal(chats, &r.ChatIDs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneMCPReads deletes up to limit records older than days days and
// returns how many it deleted.
func PruneMCPReads(ctx context.Context, db *sql.DB, days, limit int) (int64, error) {
	res, err := db.ExecContext(ctx, "DELETE FROM web_mcp_reads "+
		"WHERE called_at < NOW() - INTERVAL ? DAY ORDER BY called_at LIMIT ?", days, limit)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
