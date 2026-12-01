// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package searchengine

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"tgloggerd/webapi/internal/live"
	"tgloggerd/webapi/internal/logdb"
	"tgloggerd/webapi/internal/testdb"
)

// An index that may lack what the event stream missed is not answered
// from until that is repaired: after the service starts, a resync,
// dropped events or a failed reconcile, however recently the stream
// delivered.

// closedPool is a pool whose every query fails.
func closedPool(t *testing.T, db *testdb.DB) *sql.DB {
	t.Helper()
	p, err := sql.Open("mysql", db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	return p
}

func wantReady(t *testing.T, what string, x *Index, entity string, want bool) {
	t.Helper()
	if ok, why := ready(t, x, entity, EngineOptions{}); ok != want {
		t.Errorf("%s: ready %v (%s), want %v", what, ok, why, want)
	}
}

func TestReadyWaitsForRepair(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample")
	x := testIndex(t)
	ctx := context.Background()
	gm := logdb.GroupMessages.Name
	o := IndexerOptions{Log: quiet, Pause: time.Millisecond}
	ix := NewIndexer(db.DB, x, nil, o)
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "reconciled", x, gm, true)

	// A resync: events were missed. The stream delivering again does
	// not make up for them.
	ix.event(live.Event{Kind: live.KindResync})
	ix.up.Store(true)
	ix.saved = time.Time{}
	ix.heartbeat(ctx)
	wantReady(t, "after a resync", x, gm, false)

	// A reconcile that fails repairs nothing.
	ix.db = closedPool(t, db)
	ix.runReconcile(ctx)
	ix.saved = time.Time{}
	ix.heartbeat(ctx)
	wantReady(t, "after a failed reconcile", x, gm, false)
	ix.db = db.DB
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "reconciled again", x, gm, true)

	// Reconciles that keep failing, events still flowing: nothing says
	// the index is in step any more.
	ix.db = closedPool(t, db)
	ix.runReconcile(ctx)
	ix.saved = time.Time{}
	ix.heartbeat(ctx)
	wantReady(t, "while reconciles fail", x, gm, false)
	ix.db = db.DB
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}

	// A restart: the state was saved in step a moment ago, but what
	// happened while the service was down is not in the index.
	ix = NewIndexer(db.DB, x, nil, o)
	if err := ix.open(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "after a restart", x, gm, false)
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "reconciled after the restart", x, gm, true)
}

func TestProfileReadyWaitsForRepair(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample")
	ux := testProfileIndex(t, ProfileUsers)
	ctx := context.Background()
	users := logdb.Users.Name
	o := IndexerOptions{Log: quiet, Pause: time.Millisecond, Batch: 1}
	px, err := NewProfileIndexer(db.DB, ux, nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := px.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "filled", ux, users, true)

	// A resync in the middle of a pass: that pass's earlier batches may
	// lack what was missed, so it does not repair it; the next does.
	if err := px.passStep(ctx); err != nil {
		t.Fatal(err)
	}
	px.event(live.Event{Kind: live.KindResync})
	px.up.Store(true)
	px.saved = time.Time{}
	px.heartbeat(ctx)
	wantReady(t, "after a resync", ux, users, false)
	if err := px.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "after the pass under way", ux, users, false)
	if err := px.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "after a whole pass", ux, users, true)

	// A restart.
	px, err = NewProfileIndexer(db.DB, ux, nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := px.open(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "after a restart", ux, users, false)
	if err := px.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	wantReady(t, "a pass after the restart", ux, users, true)
}
