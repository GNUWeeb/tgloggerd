// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package logdb

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// A group whose files count runs out of time is answered at once
// without counts from then on, while it is counted once in the
// background with the longer limit; that answer then stands, without
// counting inline again. Not parallel: it replaces kindsCount.
func TestGroupFileKindsSlow(t *testing.T) {
	db := &sql.DB{} // a key of its own; never queried
	const chat = -1009000000001
	var (
		mu     sync.Mutex
		limits []time.Duration
	)
	kindsCount = func(_ context.Context, d *sql.DB, c int64, limit time.Duration) (map[string]int64, error) {
		mu.Lock()
		defer mu.Unlock()
		if d != db || c != chat {
			t.Errorf("counted %p %d", d, c)
		}
		limits = append(limits, limit)
		if limit == kindsTimeLimit {
			return nil, &mysql.MySQLError{Number: 3024, Message: "maximum statement execution time exceeded"}
		}
		return map[string]int64{"photo": 3, "video": 1}, nil
	}
	defer func() { kindsCount = countKinds }()
	calls := func() []time.Duration {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Duration(nil), limits...)
	}

	ks, err := GroupFileKinds(context.Background(), db, chat)
	if err != nil || len(ks) != len(FileKinds) || ks[0].Count != nil {
		t.Fatalf("timed out: %+v %v, want every kind without a count", ks, err)
	}
	// Asked again before the background count is done: no inline count.
	if _, err := GroupFileKinds(context.Background(), db, chat); err != nil {
		t.Fatal(err)
	}
	kindsWG.Wait()
	if got := calls(); len(got) != 2 || got[0] != kindsTimeLimit || got[1] != countSlowLimit {
		t.Fatalf("counts with limits %v, want one inline and one in the background", got)
	}
	for i := 0; i < 3; i++ {
		ks, err = GroupFileKinds(context.Background(), db, chat)
		if err != nil || len(ks) != 2 || ks[0].Kind != "photo" || *ks[0].Count != 3 ||
			ks[1].Kind != "video" || *ks[1].Count != 1 {
			t.Fatalf("after the background count: %+v %v", ks, err)
		}
	}
	if got := calls(); len(got) != 2 {
		t.Errorf("counted again: %v", got)
	}

	// Once its time is up, the answer stands while it is counted again
	// in the background.
	kindsCache.Lock()
	e := kindsCache.m[kindsKey{db, chat}]
	e.at = e.at.Add(-countSlowTTL)
	kindsCache.m[kindsKey{db, chat}] = e
	kindsCache.Unlock()
	if ks, err = GroupFileKinds(context.Background(), db, chat); err != nil || len(ks) != 2 {
		t.Fatalf("expired: %+v %v", ks, err)
	}
	kindsWG.Wait()
	if got := calls(); len(got) != 3 || got[2] != countSlowLimit {
		t.Errorf("refresh: %v, want one more background count", got)
	}
}
