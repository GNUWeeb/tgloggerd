// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"tgloggerd/webapi/internal/testdb"
)

// telegram_message_activity (activity.go), its arithmetic alone and
// against a count made message by message with Go's calendar.

// Every bucket of time begins at or before each of its instants, ends
// where the next begins, and begins at a local hour, midnight, Monday
// or first of a month.
func TestActivityBucketBounds(t *testing.T) {
	t.Parallel()
	rnd := rand.New(rand.NewPCG(1, 2))
	for _, b := range activityBuckets {
		if b.folds != 0 {
			continue
		}
		for _, off := range []int64{0, 7 * 3600, -12 * 3600, 14 * 3600, 5*3600 + 45*60, -(3*3600 + 30*60)} {
			for range 500 {
				// Before 1970 too: a range may begin there.
				at := rnd.Int64N(6_000_000_000) - 2_000_000_000
				i := b.index(at, off)
				lo, hi := b.start(i, off), b.start(i+1, off)
				if at < lo || at >= hi || b.index(lo, off) != i || b.index(hi-1, off) != i {
					t.Fatalf("%s at %d, offset %d: bucket %d is %d to %d", b.name, at, off, i, lo, hi)
				}
				l := time.Unix(lo, 0).In(time.FixedZone("", int(off)))
				ok := l.Minute() == 0 && l.Second() == 0
				switch b.name {
				case "day":
					ok = ok && l.Hour() == 0
				case "week":
					ok = ok && l.Hour() == 0 && l.Weekday() == time.Monday
				case "month":
					ok = ok && l.Hour() == 0 && l.Day() == 1
				}
				if !ok {
					t.Fatalf("%s at offset %d begins %s", b.name, off, l)
				}
			}
		}
	}
}

func TestUTCOffset(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]int64{
		"+00:00": 0, "-00:00": 0, "Z": 0, "+07:00": 25200, "-03:30": -12600, "+05:45": 20700,
		"-12:00": -43200, "+14:00": 50400,
	} {
		if got, err := utcOffsetArg(map[string]any{"utc_offset": in}); err != nil || got != want {
			t.Errorf("%s: %d %v, want %d", in, got, err, want)
		}
	}
	for _, args := range []map[string]any{{}, {"utc_offset": nil}} {
		if got, err := utcOffsetArg(args); err != nil || got != 0 {
			t.Errorf("%v: %d %v", args, got, err)
		}
	}
	for _, in := range []any{"", "07:00", "+7:00", "+0700", "+07", "+07:60", "+14:01", "-12:01",
		"-14:00", "+24:00", "z", "UTC", "Asia/Jakarta", "+0x:00", "+07:00 ", json.Number("7"), true} {
		if got, err := utcOffsetArg(map[string]any{"utc_offset": in}); err == nil ||
			!strings.Contains(err.Error(), `like "+07:00"`) {
			t.Errorf("%v: %d %v, want a refusal", in, got, err)
		}
	}
}

// A plain date is a day at the offset; everything else is the instant
// it names.
func TestActivityRange(t *testing.T) {
	t.Parallel()
	const now = int64(1769900000)
	tg := &telegram{now: func() time.Time { return time.Unix(now, 0) }}
	const jakarta = 7 * 3600
	const day = int64(1769817600) // 2026-01-31T00:00:00Z
	for _, c := range []struct {
		start, end any
		off        int64
		from, to   int64
		has        bool
	}{
		{nil, nil, jakarta, 0, now, false},
		{"2026-01-31", "2026-01-31", 0, day, day + 86399, true},
		{"2026-01-31", "2026-01-31", jakarta, day - jakarta, day - jakarta + 86399, true},
		{"2026-01-31", "2026-01-31", -3600, day + 3600, day + 3600 + 86399, true},
		{"2026-01-31Z", "2026-01-31+09:00", jakarta, day, day - 9*3600 + 86399, true},
		{"2026-01-31T10:00:00+07:00", "2026-01-31 12:00:00", jakarta, day + 3*3600, day + 12*3600, true},
		{json.Number("1769800000"), "1769800001", jakarta, 1769800000, 1769800001, true},
		{json.Number("1769800000"), nil, jakarta, 1769800000, now, true},
	} {
		from, to, has, err := tg.activityRange(map[string]any{"start_date": c.start, "end_date": c.end}, c.off)
		if err != nil || from != c.from || to != c.to || has != c.has {
			t.Errorf("%v..%v at %d: %d %d %v %v, want %d %d %v", c.start, c.end, c.off,
				from, to, has, err, c.from, c.to, c.has)
		}
	}
	for _, c := range []struct {
		start, end any
		want       string
	}{
		{"2026-02-01", "2026-01-31", "start_date is after end_date"},
		{"2026-02-01", nil, "start_date is after now, the default end_date"},
		{"yesterday", nil, `could not parse date "yesterday"`},
		{nil, "2026-13-01", `could not parse date "2026-13-01"`},
		{true, nil, "a date value must be a string"},
		{json.Number("1767225600000"), nil, "start_date is outside the years 1 to 9999; a unix timestamp is in seconds"},
		{nil, "99999999999999999999", "end_date is outside the years"},
		{"0000-01-01", nil, "start_date is outside the years"},
	} {
		if _, _, _, err := tg.activityRange(map[string]any{"start_date": c.start, "end_date": c.end}, 0); err == nil ||
			!strings.Contains(err.Error(), c.want) {
			t.Errorf("%v..%v: %v, want %q", c.start, c.end, err, c.want)
		}
	}
}

type activityMsg struct {
	date    int64
	sender  int64 // 0 for none
	deleted bool
}

// activityEnv is the tools on a database of their own, with the clock
// at now and a MySQL session in a time zone that is no caller's.
func activityEnv(t *testing.T, now int64) (*telegram, *testdb.DB) {
	t.Helper()
	d := testdb.New(t, testdb.Logger, "mcp")
	cfg, err := mysql.ParseDSN(d.DSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.InterpolateParams = true
	cfg.Params = map[string]string{"time_zone": "'-09:30'"}
	c, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(c)
	t.Cleanup(func() { db.Close() })
	return &telegram{db: db, now: func() time.Time { return time.Unix(now, 0) }}, d
}

// activityLabel names the bucket of an instant with Go's own calendar.
func activityLabel(bucket string, l time.Time) string {
	switch bucket {
	case "hour":
		return l.Format("2006-01-02T15")
	case "day":
		return l.Format("2006-01-02")
	case "week":
		return l.AddDate(0, 0, -(int(l.Weekday())+6)%7).Format("2006-01-02")
	case "month":
		return l.Format("2006-01")
	case "hour_of_day":
		return fmt.Sprint(l.Hour())
	}
	return l.Weekday().String()
}

// Every bucket's counts are those of a message-by-message count, at any
// offset, for everyone or one sender, with deleted messages and without;
// the empty buckets are there; and the buckets add up to the messages
// of the range.
func TestMessageActivityCounts(t *testing.T) {
	t.Parallel()
	const g = int64(-1002000000001) // exposed in the fixture
	const from, to = int64(1672531200), int64(1769903999)
	tg, d := activityEnv(t, to)
	if _, err := d.Exec("DELETE FROM telegram_group_messages"); err != nil {
		t.Fatal(err)
	}
	rnd := rand.New(rand.NewPCG(3, 4))
	senders := []int64{0, 9300000001, 9300000002, 9300000002, 9300000003, 9300000005}
	msgs := []activityMsg{{date: 0, sender: 9300000001}, {date: from, sender: 9300000001},
		{date: to, sender: 9300000002}}
	// The seconds around a midnight, a Monday, a month and a leap day.
	for _, at := range []int64{1709164800, 1709251200, 1704067200, 1751328000, 1735689600} {
		for _, off := range []int64{0, 25200, -12600, 50400, -43200, 20700} {
			msgs = append(msgs, activityMsg{date: at - off - 1, sender: 9300000001},
				activityMsg{date: at - off, sender: 9300000002})
		}
	}
	// Gaps of up to two weeks leave empty hours, days and weeks.
	for at := from; ; {
		if at += int64(rnd.ExpFloat64() * 90000); at >= to {
			break
		}
		msgs = append(msgs, activityMsg{at, senders[rnd.IntN(len(senders))], rnd.IntN(8) == 0})
	}
	var vals []string
	var binds []any
	for i, m := range msgs {
		vals = append(vals, "(?, ? << 20, NULLIF(?, 0), ?, 'text', IF(?, '2026-02-01', NULL))")
		binds = append(binds, g, i+1, m.sender, m.date, m.deleted)
	}
	if _, err := tg.db.Exec("INSERT INTO telegram_group_messages (chat_id, message_id, sender_user_id, "+
		"date, content_type, deleted_at) VALUES "+strings.Join(vals, ","), binds...); err != nil {
		t.Fatal(err)
	}

	live := WithPolicy(context.Background(), Policy{HideDeleted: true})
	for _, c := range []struct {
		bucket, offset string
		start, end     int64 // 0: left out
		sender         int64
		ctx            context.Context
	}{
		{"day", "", 1738368000, 1740787199, 0, nil},
		{"day", "+07:00", 1738300000, 1748300000, 0, nil},
		{"day", "-12:00", 1735689600, 0, 9300000002, nil},
		{"day", "+14:00", 1709000000, 1709400000, 0, live},
		{"hour", "+05:45", 1709100000, 1709400000, 0, nil},
		{"hour", "-03:30", 1735600000, 1739100000, 0, live},
		{"hour", "+00:00", 1751328000, 1751328000, 0, nil},
		{"week", "", 0, 0, 0, nil},
		{"week", "+14:00", 0, 0, 0, live},
		{"week", "-03:30", 1704000000, 1736000000, 9300000001, nil},
		{"month", "", 0, 0, 0, nil},
		{"month", "+07:00", 0, 0, 0, nil},
		{"month", "-12:00", 1500000000, 1709300000, 0, live},
		{"month", "+05:45", 0, 1735689600, 9300000003, nil},
		{"hour_of_day", "", 0, 0, 0, nil},
		{"hour_of_day", "+05:45", 0, 0, 9300000005, nil},
		{"hour_of_day", "-03:30", 1709100000, 1709400000, 0, live},
		{"weekday", "", 0, 0, 0, nil},
		{"weekday", "+14:00", 0, 0, 0, live},
		{"weekday", "-12:00", 1, 1751400000, 0, nil},
	} {
		args := map[string]any{"group_id": json.Number(fmt.Sprint(g)), "bucket": c.bucket}
		start, end := from, to // the first message, now
		if c.offset != "" {
			args["utc_offset"] = c.offset
		}
		if c.start != 0 {
			start = c.start
			args["start_date"] = json.Number(fmt.Sprint(start))
		}
		if c.end != 0 {
			end = c.end
			args["end_date"] = json.Number(fmt.Sprint(end))
		}
		if c.sender != 0 {
			args["sender_user_id"] = json.Number(fmt.Sprint(c.sender))
		}
		ctx := c.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := tg.messageActivity(ctx, args)
		if err != nil {
			t.Errorf("%v: %v", args, err)
			continue
		}
		out := res.(map[string]any)
		off, _ := utcOffsetArg(args)
		zone := time.FixedZone("", int(off))

		// The count to compare with.
		want := map[string]int64{}
		people := map[string]map[int64]bool{}
		var total int64
		for _, m := range msgs {
			if m.date == 0 || m.date < start || m.date > end || c.sender != 0 && m.sender != c.sender ||
				c.ctx == live && m.deleted {
				continue
			}
			k := activityLabel(c.bucket, time.Unix(m.date, 0).In(zone))
			total++
			want[k]++
			if people[k] == nil {
				people[k] = map[int64]bool{}
			}
			if m.sender != 0 {
				people[k][m.sender] = true
			}
		}
		if total == 0 {
			t.Errorf("%v: the case counts nothing", args)
		}
		// Every label of the range, by stepping through it.
		var labels []string
		for at := start; ; at += 3600 {
			k := activityLabel(c.bucket, time.Unix(min(at, end), 0).In(zone))
			if len(labels) == 0 || labels[len(labels)-1] != k {
				labels = append(labels, k)
			}
			if at >= end {
				break
			}
		}
		switch c.bucket {
		case "hour_of_day":
			labels = labels[:0]
			for h := range 24 {
				labels = append(labels, fmt.Sprint(h))
			}
		case "weekday":
			labels = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}
		}

		list := out["buckets"].([]any)
		var got []string
		var sum int64
		for i, e := range list {
			j := e.(map[string]any)
			var k string
			switch c.bucket {
			case "hour_of_day":
				k = fmt.Sprint(j["hour"])
			case "weekday":
				k = j["name"].(string)
				if j["weekday"] != int64(i+1) {
					t.Errorf("%v: %v is weekday %v", args, k, j["weekday"])
				}
			default:
				at, err := time.Parse(time.RFC3339, j["start_local"].(string))
				if err != nil || at.Unix() != j["start"].(int64) {
					t.Errorf("%v: start %v is not start_local %v", args, j["start"], j["start_local"])
				}
				k = activityLabel(c.bucket, at)
			}
			got = append(got, k)
			sum += j["messages"].(int64)
			if j["messages"] != want[k] || j["senders"] != int64(len(people[k])) {
				t.Errorf("%v: %s has %v messages of %v senders, want %d of %d", args, k,
					j["messages"], j["senders"], want[k], len(people[k]))
			}
		}
		if !slices.Equal(got, labels) {
			t.Errorf("%v: buckets %v\nwant %v", args, got, labels)
		}
		if sum != total || out["messages"] != total || out["count"] != len(labels) ||
			out["start_date"] != start || out["end_date"] != end {
			t.Errorf("%v: %d messages in the buckets, answer %v messages in %v from %v to %v; want %d in %d",
				args, sum, out["messages"], out["count"], out["start_date"], out["end_date"], total, len(labels))
		}
	}
}

// The default start is the first message the token sees, and not a row
// of date 0.
func TestMessageActivityFirstMessage(t *testing.T) {
	t.Parallel()
	const g = "-1002000000001"
	tg, d := activityEnv(t, 1794702000)
	start := func(ctx context.Context) any {
		t.Helper()
		out, err := tg.messageActivity(ctx, map[string]any{"group_id": json.Number(g), "bucket": "hour"})
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)["start_date"]
	}
	all, live := context.Background(), WithPolicy(context.Background(), Policy{HideDeleted: true})
	if a, b := start(all), start(live); a != int64(1794700100) || b != a {
		t.Errorf("start %v, %v without deleted messages", a, b)
	}
	if _, err := d.Exec("UPDATE telegram_group_messages SET deleted_at = NOW() WHERE id = 5001"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("UPDATE telegram_group_messages SET date = 0 WHERE id = 5002"); err != nil {
		t.Fatal(err)
	}
	if a, b := start(all), start(live); a != int64(1794700100) || b != int64(1794700300) {
		t.Errorf("start %v, %v without deleted messages", a, b)
	}
}
