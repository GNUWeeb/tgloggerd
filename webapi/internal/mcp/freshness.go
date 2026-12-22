// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"slices"
	"strconv"
)

// include_freshness (decisions/2026-12-22-mcp-answer-freshness.md): the
// answer of a tool about one chat says as well whether the token reads
// that chat and when its archive last grew, so that a reader need not
// ask telegram_list_groups after every call.

const (
	freshnessArg     = "include_freshness"
	groupReadableKey = "group_readable"
	lastDateKey      = "last_message_date"
)

// withFreshness gives tool the include_freshness argument. dateKey is
// the answer's key for the date of the chat's newest message:
// lastDateKey, unless the tool's answer has another date under it. A
// call without the argument runs the tool as it is.
func (t *telegram) withFreshness(dateKey string, tool Tool) Tool {
	tool.InputSchema["properties"].(map[string]any)[freshnessArg] = map[string]any{
		"type": "boolean",
		"description": "Default false. Set true to also return " + groupReadableKey +
			" (false: this token cannot read a group of that id) and " + dateKey +
			", when the group's newest stored message was sent, to tell " +
			"whether the archive has caught up. Needs group_id.",
	}
	required, _ := tool.InputSchema["required"].([]any)
	optional := !slices.Contains(required, any("group_id"))
	handler := tool.Handler
	tool.Handler = func(ctx context.Context, args map[string]any) (any, error) {
		fresh, err := optionalBool(args, freshnessArg, false)
		if err != nil {
			return nil, err
		}
		if !fresh {
			return handler(ctx, args)
		}
		chat, named, err := groupIDArg(args)
		if err != nil || !named && !optional {
			// The tool refuses it in its own words.
			return handler(ctx, args)
		}
		g, err := t.chatGate(ctx, chat, named)
		if err != nil {
			return nil, err
		}
		if !named {
			return nil, toolErr(freshnessArg + " is about one chat; pass group_id")
		}
		// Before the tool runs, not after: a message stored in between
		// may then be in the answer and newer than the date, but the
		// date never promises a message the answer was too early for.
		var last int64
		if !g.nothing {
			if last, err = t.spanEnd(ctx, g.src, strconv.FormatInt(chat, 10), true); err != nil {
				return nil, err
			}
		}
		res, err := handler(ctx, args)
		if err != nil {
			return nil, err
		}
		out := res.(map[string]any)
		out[groupReadableKey] = !g.nothing
		if last != 0 {
			out[dateKey] = last
		}
		return out, nil
	}
	return tool
}
