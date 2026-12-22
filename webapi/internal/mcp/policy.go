// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"slices"
)

// A TOKEN'S POLICY (decisions/2026-12-21-mcp-token-policy.md,
// decisions/2026-12-22-mcp-require-group.md,
// decisions/2026-12-23-mcp-unstored-links.md,
// decisions/2026-12-23-mcp-hide-phones.md).
//
// The scope (scope.go) says which chats a token reads; the policy says
// what it may do with them, for a token given to a program that cannot
// be fully trusted, such as a bot answering in a chat. It is stored
// with the token (web_mcp_tokens, web migrations 000022 to 000025),
// read with it on every request (ResolveToken) and put in the context
// (WithPolicy). The zero Policy is every token's before the policy
// existed, and changes nothing. Each part is enforced in ONE place:
//
//   - Tools: the tools the token may call, none for every tool. Server
//     (protocol.go) lists only those in tools/list and answers any
//     other exactly as a tool that does not exist.
//   - NoFileURLs: no answer carries a /files link. Every one is made
//     by telegram.fileURL, which asks urlsAllowed. The metadata stays:
//     file ids, type, size, name, stored; so does the address of the
//     page a link preview shows, which is no file of the archive.
//   - HideDeleted: deleted messages do not exist for the token. The
//     gate (gate.go, liveCond) adds "m.deleted_at IS NULL" to every
//     message statement, whatever the filter says, so their rows,
//     their edit history, their link previews and their deletion
//     details are never read.
//   - RequireGroupID: a call has to name its chat. The gate (gate.go,
//     chatGate) is not built over every readable group, so a message
//     tool called without a group_id is an error.
//   - LinkUnstoredFiles: the one part that gives more. A message's file
//     that is not stored has a link too, when opening it may fetch the
//     file from Telegram (telegram.mediaURL). NoFileURLs wins over it.
//   - HidePhoneNumbers: no user tool knows of phone numbers. Each asks
//     phonesHidden: the statements still read the column, the answers
//     leave it out, and the filter field and the history's kind are
//     unknown ones (usersOf, userKinds). Text is not looked into: a
//     number somebody wrote in a message or a bio is part of it.

// Policy is what one token may do.
type Policy struct {
	// Tools is the allowlist, nil or empty for every tool. A name that
	// is no tool (any more) allows nothing; it never widens the list.
	Tools             []string
	NoFileURLs        bool
	HideDeleted       bool
	RequireGroupID    bool
	LinkUnstoredFiles bool
	HidePhoneNumbers  bool
}

// IsZero is whether p is the default, every tool and no switch on.
func (p Policy) IsZero() bool {
	return len(p.Tools) == 0 && !p.NoFileURLs && !p.HideDeleted &&
		!p.RequireGroupID && !p.LinkUnstoredFiles && !p.HidePhoneNumbers
}

// allowsTool is whether the token may call (and see) tool name.
func (p Policy) allowsTool(name string) bool {
	return len(p.Tools) == 0 || slices.Contains(p.Tools, name)
}

type policyKey struct{}

// WithPolicy is ctx carrying the token's policy for the server and its
// tools. A context without one has the zero Policy.
func WithPolicy(ctx context.Context, p Policy) context.Context {
	return context.WithValue(ctx, policyKey{}, p)
}

func policyOf(ctx context.Context) Policy {
	p, _ := ctx.Value(policyKey{}).(Policy)
	return p
}

// urlsAllowed is whether an answer under ctx may carry a /files link.
func urlsAllowed(ctx context.Context) bool { return !policyOf(ctx).NoFileURLs }

// phonesHidden is whether an answer under ctx leaves phone numbers out.
func phonesHidden(ctx context.Context) bool { return policyOf(ctx).HidePhoneNumbers }

// ToolNames is every tool the server has, in the order of tools/list:
// what a token's allowlist may name.
func (s *Server) ToolNames() []string { return slices.Clone(s.names) }
