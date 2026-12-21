// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"strings"
	"unicode/utf8"
)

// What one tools/call leaves for the read record
// (decisions/2026-12-21-mcp-read-log.md). The transport cannot tell a
// tools/call from tools/list or a notification, so it hands callTool a
// CallRecord through the context, and callTool, and only callTool,
// fills it in. What goes in is what the call named and what it got,
// never what it asked for: the tool, the chat ids of its group_id and
// group_ids, how many rows or items came back and whether it failed.
// No message text, no filter value and no error message, since those
// quote the filter.

// Outcome is how a recorded call ended.
type Outcome string

const (
	// OutcomeOK is a result with isError false.
	OutcomeOK Outcome = "ok"
	// OutcomeToolError is a result with isError true (ToolError, or
	// any other failure of the tool's work).
	OutcomeToolError Outcome = "tool_error"
	// OutcomeRPCError is a JSON-RPC error: an unknown tool, a missing
	// name, malformed arguments.
	OutcomeRPCError Outcome = "rpc_error"
)

// ToolNameMax is how many characters of the tool name a record keeps.
// A known tool's name is shorter; an unknown one is the client's
// string.
const ToolNameMax = 64

// CallRecord is one tools/call as the read record keeps it. Called is
// false when the message was not a tools/call that got an answer.
type CallRecord struct {
	Called  bool
	Tool    string
	ChatIDs []int64
	Items   int
	Outcome Outcome
}

type callRecordKey struct{}

// WithCallRecord has the tools/call answered under ctx, if any, fill
// in rec.
func WithCallRecord(ctx context.Context, rec *CallRecord) context.Context {
	return context.WithValue(ctx, callRecordKey{}, rec)
}

func callRecordFrom(ctx context.Context) *CallRecord {
	rec, _ := ctx.Value(callRecordKey{}).(*CallRecord)
	return rec
}

// record fills rec in from a tools/call's params and its answer: res
// the result callTool returns, err its error.
func (rec *CallRecord) record(params map[string]any, res any, err error) {
	rec.Called = true
	name, _ := params["name"].(string)
	rec.Tool = clipName(name)
	args, _ := params["arguments"].(map[string]any)
	rec.ChatIDs = namedChats(args)
	switch {
	case err != nil:
		rec.Outcome, rec.Items = OutcomeRPCError, 0
	case isErrorResult(res):
		rec.Outcome, rec.Items = OutcomeToolError, 0
	default:
		rec.Outcome = OutcomeOK
		rec.Items = itemCount(res)
	}
}

func clipName(s string) string {
	s = strings.ToValidUTF8(s, "�")
	if utf8.RuneCountInString(s) <= ToolNameMax {
		return s
	}
	return string([]rune(s)[:ToolNameMax])
}

// namedChats is the chat ids of the arguments' group_id and group_ids,
// each once, in the order given, at most maxBatchIDs of them (as many
// as group_ids accepts). What is not an integer is left out: such a
// call failed on it anyway.
func namedChats(args map[string]any) []int64 {
	out := []int64{}
	seen := map[int64]bool{}
	add := func(v any) {
		if id, ok := intValue(v); ok && !seen[id] && len(out) < maxBatchIDs {
			seen[id] = true
			out = append(out, id)
		}
	}
	if v, ok := args["group_id"]; ok {
		add(v)
	}
	if a, ok := args["group_ids"].([]any); ok {
		for _, v := range a {
			add(v)
		}
	}
	return out
}

func isErrorResult(res any) bool {
	m, ok := res.(map[string]any)
	if !ok {
		return false
	}
	e, _ := m["isError"].(bool)
	return e
}

// itemCount is how many rows or items an answer carries: the
// payload's count, which every answer that is a list has (the
// messages, groups, users, admins, senders or words returned; found
// messages for telegram_get_messages), and 1 for an answer that is one
// object (a user, a group, a message's history, a count).
func itemCount(res any) int {
	m, _ := res.(map[string]any)
	p, _ := m["structuredContent"].(map[string]any)
	switch n := p["count"].(type) {
	case int:
		return n
	case int64:
		return int(n)
	}
	return 1
}
