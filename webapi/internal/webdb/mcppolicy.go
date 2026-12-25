// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package webdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// The policy of each MCP token (web_mcp_tokens' allowed_tools,
// no_file_urls and hide_deleted, web migration 000022,
// require_group_id, 000023, link_unstored_files, 000024, and
// hide_phone_numbers, 000025;
// decisions/2026-12-21-mcp-token-policy.md,
// 2026-12-22-mcp-require-group.md, 2026-12-23-mcp-unstored-links.md,
// 2026-12-23-mcp-hide-phones.md).
// /mcp reads it with the token (mcp.ResolveToken); this is the
// administration's side.

// MCPTokenPolicy is a token's policy. The zero value is the default:
// every tool, URLs of stored files, deleted messages, phone numbers,
// calls that name no chat.
type MCPTokenPolicy struct {
	// Tools is the allowlist, nil for every tool; stored as NULL when
	// empty.
	Tools             []string
	NoFileURLs        bool
	HideDeleted       bool
	RequireGroupID    bool
	LinkUnstoredFiles bool
	HidePhoneNumbers  bool
}

// IsZero is whether p is the default policy.
func (p MCPTokenPolicy) IsZero() bool {
	return len(p.Tools) == 0 && !p.NoFileURLs && !p.HideDeleted &&
		!p.RequireGroupID && !p.LinkUnstoredFiles && !p.HidePhoneNumbers
}

// Equal is whether p and q allow the same.
func (p MCPTokenPolicy) Equal(q MCPTokenPolicy) bool {
	return slices.Equal(p.Tools, q.Tools) && p.NoFileURLs == q.NoFileURLs &&
		p.HideDeleted == q.HideDeleted && p.RequireGroupID == q.RequireGroupID &&
		p.LinkUnstoredFiles == q.LinkUnstoredFiles &&
		p.HidePhoneNumbers == q.HidePhoneNumbers
}

// MCPPolicyText is a policy for an audit row: "no file URLs; hide
// deleted; require group_id; link unstored files; hide phone
// numbers; tools a, b", "every tool" for the default.
// The switches come first and the tools last, so a row cut to the
// column's length loses tool names, never a switch.
func MCPPolicyText(p MCPTokenPolicy) string {
	var parts []string
	if p.NoFileURLs {
		parts = append(parts, "no file URLs")
	}
	if p.HideDeleted {
		parts = append(parts, "hide deleted")
	}
	if p.RequireGroupID {
		parts = append(parts, "require group_id")
	}
	if p.LinkUnstoredFiles {
		parts = append(parts, "link unstored files")
	}
	if p.HidePhoneNumbers {
		parts = append(parts, "hide phone numbers")
	}
	if len(p.Tools) > 0 {
		parts = append(parts, "tools "+strings.Join(p.Tools, ", "))
	} else {
		parts = append(parts, "every tool")
	}
	return strings.Join(parts, "; ")
}

// toolsColumn is p's allowlist as allowed_tools stores it: NULL for
// none.
func (p MCPTokenPolicy) toolsColumn() (any, error) {
	if len(p.Tools) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(p.Tools)
	return string(b), err
}

// scanTools reads allowed_tools into p.
func (p *MCPTokenPolicy) scanTools(id uint64, b []byte) error {
	p.Tools = nil
	if b == nil {
		return nil
	}
	if err := json.Unmarshal(b, &p.Tools); err != nil {
		return errors.New("token " + strconv.FormatUint(id, 10) + " allowed_tools: " + err.Error())
	}
	if len(p.Tools) == 0 {
		p.Tools = nil
	}
	return nil
}

// SetMCPTokenPolicy replaces token's policy, reporting whether it
// changed; ErrNoToken for an unknown token.
func SetMCPTokenPolicy(ctx context.Context, db *sql.DB, token uint64, p MCPTokenPolicy) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var (
		old   MCPTokenPolicy
		tools []byte
	)
	err = tx.QueryRowContext(ctx, "SELECT allowed_tools, no_file_urls, hide_deleted, require_group_id, "+
		"link_unstored_files, hide_phone_numbers FROM web_mcp_tokens WHERE id = ? FOR UPDATE", token).
		Scan(&tools, &old.NoFileURLs, &old.HideDeleted, &old.RequireGroupID, &old.LinkUnstoredFiles, &old.HidePhoneNumbers)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNoToken
	}
	if err != nil {
		return false, err
	}
	if err := old.scanTools(token, tools); err != nil {
		return false, err
	}
	if old.Equal(p) {
		return false, nil
	}
	col, err := p.toolsColumn()
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE web_mcp_tokens SET allowed_tools = ?, no_file_urls = ?, "+
		"hide_deleted = ?, require_group_id = ?, link_unstored_files = ?, hide_phone_numbers = ? WHERE id = ?",
		col, p.NoFileURLs, p.HideDeleted, p.RequireGroupID, p.LinkUnstoredFiles, p.HidePhoneNumbers, token); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
