// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// telegram_message_activity: a chat's messages counted per bucket of
// time, at a UTC offset the caller names
// (decisions/2026-12-22-mcp-activity.md).
//
// A bucket is found by integer arithmetic on m.date plus the offset, in
// the statement and here alike, never by a MySQL time zone: the time
// zone tables need not be loaded, and the session's zone does not
// matter. The statement returns only the buckets that hold a message;
// the empty ones are filled in here.

// maxActivityBuckets is how many buckets of time one answer holds.
const maxActivityBuckets = 1000

// activityBucket is one value of the bucket argument. A bucket of time
// has an index, consecutive from one bucket to the next; a folded one
// (hour_of_day, weekday) adds up the whole range by its place in the
// day or the week.
type activityBucket struct {
	name string
	noun string // several of them, in an error
	// key is the bucket of a message in SQL, over localDate.
	key string
	// width is the seconds of a bucket, 0 for a month.
	width int64
	// folds is how many folded buckets there are, 0 for a bucket of
	// time.
	folds int64
}

// localDate is a message's date in seconds since a midnight that began
// a Monday at the offset: the one parameter is activityShift. Every
// bucket but the month begins at a multiple of its width from there.
const localDate = "(m.date + ?)"

// mondayEpoch is the seconds from Monday 1969-12-29 to 1970-01-01, and
// more than any offset, so that localDate is above 0 for every message
// (DIV rounds towards 0, not down).
const mondayEpoch = 3 * 86400

func activityShift(off int64) int64 { return off + mondayEpoch }

// mondayEpochDay is TO_DAYS('1969-12-29'): FROM_DAYS is a calendar
// alone, without a time zone.
const mondayEpochDay = "719525"

var activityBuckets = []activityBucket{
	{name: "hour", noun: "hours", key: localDate + " DIV 3600", width: 3600},
	{name: "day", noun: "days", key: localDate + " DIV 86400", width: 86400},
	{name: "week", noun: "weeks", key: localDate + " DIV 604800", width: 7 * 86400},
	{name: "month", noun: "months", key: "EXTRACT(YEAR_MONTH FROM FROM_DAYS(" +
		mondayEpochDay + " + " + localDate + " DIV 86400))"},
	{name: "hour_of_day", key: "(" + localDate + " MOD 86400) DIV 3600", folds: 24},
	{name: "weekday", key: "(" + localDate + " DIV 86400) MOD 7", folds: 7},
}

func activityBucketNames() []string {
	out := make([]string, len(activityBuckets))
	for i, b := range activityBuckets {
		out[i] = b.name
	}
	return out
}

func activityBucketArg(args map[string]any) (*activityBucket, error) {
	oneOf := "one of: " + strings.Join(activityBucketNames(), ", ")
	s, ok := stringArg(args, "bucket")
	if !ok {
		return nil, toolErr("bucket is required and must be " + oneOf)
	}
	for i := range activityBuckets {
		if activityBuckets[i].name == s {
			return &activityBuckets[i], nil
		}
	}
	return nil, toolErr(`"` + s + `" is not a bucket; expected ` + oneOf)
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

// index is the bucket of time that holds the instant t at offset off.
func (b *activityBucket) index(t, off int64) int64 {
	if b.width != 0 {
		return floorDiv(t+activityShift(off), b.width)
	}
	d := time.Unix(t+off, 0).UTC()
	return int64(d.Year())*12 + int64(d.Month()) - 1
}

// start is the instant bucket i of time begins.
func (b *activityBucket) start(i, off int64) int64 {
	if b.width != 0 {
		return i*b.width - activityShift(off)
	}
	y := floorDiv(i, 12)
	return time.Date(int(y), time.Month(i-y*12+1), 1, 0, 0, 0, 0, time.UTC).Unix() - off
}

// indexOf is the index of the bucket whose key the statement gave.
func (b *activityBucket) indexOf(key int64) int64 {
	if b.width == 0 && b.folds == 0 {
		return key/100*12 + key%100 - 1 // YYYYMM
	}
	return key
}

// checkSpan refuses a range of too many buckets of time.
func (b *activityBucket) checkSpan(start, end, off int64) error {
	if b.folds != 0 {
		return nil
	}
	n := b.index(end, off) - b.index(start, off) + 1
	if n <= maxActivityBuckets {
		return nil
	}
	return toolErr("the range holds " + strconv.FormatInt(n, 10) + " " + b.noun +
		" and one answer at most " + strconv.Itoa(maxActivityBuckets) +
		" buckets; use a larger bucket or a shorter range (start_date, end_date)")
}

const (
	utcOffsetMin = -12 * 3600
	utcOffsetMax = 14 * 3600
)

// utcOffsetArg is utc_offset in seconds, 0 when it is left out.
func utcOffsetArg(args map[string]any) (int64, error) {
	v, ok := args["utc_offset"]
	if !ok || v == nil {
		return 0, nil
	}
	bad := toolErr(`utc_offset must be a string like "+07:00", "-03:30" or "Z", ` +
		`from "-12:00" to "+14:00"`)
	s, ok := v.(string)
	if !ok {
		return 0, bad
	}
	if s == "Z" {
		return 0, nil
	}
	if len(s) != 6 || s[0] != '+' && s[0] != '-' || s[3] != ':' ||
		!allDigits(s[1:3]) || !allDigits(s[4:]) || s[4] > '5' {
		return 0, bad
	}
	h, _ := strconv.ParseInt(s[1:3], 10, 64)
	m, _ := strconv.ParseInt(s[4:], 10, 64)
	off := h*3600 + m*60
	if s[0] == '-' {
		off = -off
	}
	if off < utcOffsetMin || off > utcOffsetMax {
		return 0, bad
	}
	return off, nil
}

// The dates a range may name: years 1 to 9999, in unix seconds.
const (
	activityMinDate = -62135596800
	activityMaxDate = 253402300799
)

// activityDate is one bound of the range. A plain date is a day at
// offset off, its last second for the end; a plain date with an offset
// of its own ("2026-01-31+09:00"), a time and a unix timestamp are the
// instant they name, as elsewhere.
func activityDate(name string, v any, off int64, end bool) (int64, error) {
	s, day, err := toUnixSecondsDay(v)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < activityMinDate || n > activityMaxDate {
		return 0, toolErr(name + " is outside the years 1 to 9999; " +
			"a unix timestamp is in seconds, not milliseconds")
	}
	if day {
		if str, _ := v.(string); str != "" {
			if _, rest, _, _ := parseDateTime(str); rest == "" {
				n -= off
			}
		}
		if end {
			n += dayLast
		}
	}
	return n, nil
}

// activityRange is the range of a call: end now unless given, start 0
// and hasStart false unless given.
func (t *telegram) activityRange(args map[string]any, off int64) (start, end int64, hasStart bool, err error) {
	end = t.now().Unix()
	ends := "now, the default end_date"
	if v := args["end_date"]; v != nil {
		if end, err = activityDate("end_date", v, off, true); err != nil {
			return 0, 0, false, err
		}
		ends = "end_date"
	}
	if v := args["start_date"]; v != nil {
		if start, err = activityDate("start_date", v, off, false); err != nil {
			return 0, 0, false, err
		}
		if start > end {
			return 0, 0, false, toolErr("start_date is after " + ends)
		}
		return start, end, true, nil
	}
	return 0, end, false, nil
}

// firstDate is the date of the chat's first message the gate shows, 0
// for none. It is the first row of a walk of (chat_id, date), which
// passes over deleted messages for a token that does not see them.
// date 0 is a stored value, not a time.
func (t *telegram) firstDate(ctx context.Context, g gate) (int64, error) {
	rows, err := execTool(ctx, t.db,
		"SELECT /*+ MAX_EXECUTION_TIME(5000) INDEX(m "+g.src.chatIndex("chat_date")+") */ m.date "+
			"FROM "+g.src.table+" m "+
			"WHERE m.date > 0"+g.sql+
			" ORDER BY m.date LIMIT 1", g.binds, queryFailed)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return rows[0].i64("date"), nil
}

type activityCount struct{ messages, senders int64 }

// activityCounts counts the messages of the range by bucket index. The
// index named holds the whole statement for the groups: one stretch of
// (chat_id, date) with the sender beside it. A token that does not see
// deleted messages reads their rows as well, from the same stretch.
func (t *telegram) activityCounts(ctx context.Context, g gate, b *activityBucket,
	start, end, off int64, sender *int64) (map[int64]activityCount, error) {
	stmt := "SELECT /*+ MAX_EXECUTION_TIME(5000) INDEX(m " + g.src.chatIndex("chat_date") + ") */ " +
		b.key + " AS bucket, COUNT(1) AS n, " +
		"COUNT(DISTINCT " + g.src.sender + ") AS senders " +
		"FROM " + g.src.table + " m " +
		"WHERE m.date >= ? AND m.date <= ?" + g.sql
	// Integers, not strings: arithmetic on a string is in doubles. The
	// rows of date 0 are no messages of any time.
	binds := append([]any{activityShift(off), max(start, 1), end}, g.binds...)
	if sender != nil {
		stmt += " AND " + g.src.sender + " = ?"
		binds = append(binds, *sender)
	}
	rows, err := execTool(ctx, t.db, stmt+" GROUP BY bucket", binds, queryFailed)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]activityCount, len(rows))
	for _, r := range rows {
		out[b.indexOf(r.i64("bucket"))] = activityCount{r.i64("n"), r.i64("senders")}
	}
	return out, nil
}

// activityList is every bucket of the range in order, the empty ones
// included, and the messages they add up to.
func activityList(b *activityBucket, start, end, off int64, counts map[int64]activityCount) ([]any, int64) {
	first, last := int64(0), b.folds-1
	if b.folds == 0 {
		first, last = b.index(start, off), b.index(end, off)
	}
	zone := time.FixedZone("", int(off))
	list := make([]any, 0, last-first+1)
	var total int64
	for i := first; i <= last; i++ {
		c := counts[i]
		total += c.messages
		j := map[string]any{"messages": c.messages, "senders": c.senders}
		switch {
		case b.name == "weekday":
			j["weekday"] = i + 1
			j["name"] = time.Weekday((i + 1) % 7).String()
		case b.folds != 0:
			j["hour"] = i
		default:
			at := b.start(i, off)
			j["start"] = at
			j["start_local"] = time.Unix(at, 0).In(zone).Format("2006-01-02T15:04:05-07:00")
		}
		list = append(list, j)
	}
	return list, total
}

func (t *telegram) messageActivity(ctx context.Context, args map[string]any) (any, error) {
	gid, err := requireInt(args, "group_id")
	if err != nil {
		return nil, err
	}
	b, err := activityBucketArg(args)
	if err != nil {
		return nil, err
	}
	off, err := utcOffsetArg(args)
	if err != nil {
		return nil, err
	}
	sender, err := optionalInt(args, "sender_user_id")
	if err != nil {
		return nil, err
	}
	start, end, hasStart, err := t.activityRange(args, off)
	if err != nil {
		return nil, err
	}
	if hasStart {
		if err := b.checkSpan(start, end, off); err != nil {
			return nil, err
		}
	}
	g, err := t.chatGate(ctx, gid, true)
	if err != nil {
		return nil, err
	}
	if !hasStart && !g.nothing {
		if start, err = t.firstDate(ctx, g); err != nil {
			return nil, err
		}
		if hasStart = start != 0 && start <= end; hasStart {
			if err := b.checkSpan(start, end, off); err != nil {
				return nil, err
			}
		}
	}
	// Without a first message there is no range to divide: it begins
	// where it ends, and has no buckets. A chat that is not readable
	// answers so whatever the range.
	buckets, total := []any{}, int64(0)
	if !hasStart {
		start = end
	} else if !g.nothing {
		counts, err := t.activityCounts(ctx, g, b, start, end, off, sender)
		if err != nil {
			return nil, err
		}
		buckets, total = activityList(b, start, end, off, counts)
	}
	return map[string]any{
		"group_id":   gid,
		"bucket":     b.name,
		"utc_offset": time.Unix(0, 0).In(time.FixedZone("", int(off))).Format("-07:00"),
		"start_date": start,
		"end_date":   end,
		"messages":   total,
		"count":      len(buckets),
		"buckets":    buckets,
	}, nil
}

func (t *telegram) messageActivityTool() Tool {
	return Tool{
		Name:  "telegram_message_activity",
		Title: "Message counts over time",
		Description: "How many messages a group got over time, and how many " +
			"different people sent them, in one call -- never page " +
			"through messages to count them.\n\n" +
			"bucket hour, day, week or month gives a time line " +
			"(\"messages per day this month\"); hour_of_day or weekday " +
			"adds up the whole range (\"the busiest hour\", \"which " +
			"day is quietest\"). Pass utc_offset for the readers' own " +
			"time zone: a day in Jakarta (+07:00) is not a UTC day. " +
			"Pass sender_user_id for one person's activity.\n\n" +
			"Every bucket of the range is returned, the empty ones with " +
			"0, at most " + strconv.Itoa(maxActivityBuckets) + " of them. " +
			"start is the bucket's first second in unix seconds, " +
			"start_local the same at utc_offset; weeks start on Monday, " +
			"and weekday 1 is Monday. The first and last bucket count " +
			"only what lies inside start_date and end_date, which the " +
			"answer states. senders counts distinct users per bucket, so " +
			"it does not add up across buckets.\n\n" +
			"Counts include messages later deleted, and channel posts and " +
			"anonymous admins' messages, which have no sender. For who " +
			"posts most use telegram_list_group_senders.\n\n" +
			"Only groups returned by telegram_list_groups can be " +
			"queried; any other answers with no buckets.",
		InputSchema: objectSchema(map[string]any{
			"group_id": propGroupID(),
			"bucket": map[string]any{
				"type": "string",
				"enum": strList(activityBucketNames()...),
				"description": "What to count by: consecutive hours, days, " +
					"weeks or months, or the whole range added up by " +
					"hour of the day or by weekday.",
			},
			"start_date": map[string]any{"description": "Count from this date. YYYY-MM-DD (a " +
				"day at utc_offset) or a unix timestamp. Default: the " +
				"group's first message."},
			"end_date": map[string]any{"description": "Count up to this date; a plain " +
				"YYYY-MM-DD includes that whole day at utc_offset. " +
				"Default: now."},
			"utc_offset": map[string]any{
				"type": "string",
				"description": "Where days and hours begin: +HH:MM, -HH:MM or " +
					"Z, from -12:00 to +14:00. Default +00:00. A fixed " +
					"offset: it does not follow summer time.",
			},
			"sender_user_id": map[string]any{
				"type": "integer",
				"description": "Count only this user's messages. Resolve a " +
					"username with telegram_get_users first.",
			},
		}, "group_id", "bucket"),
		Handler: t.messageActivity,
	}
}
