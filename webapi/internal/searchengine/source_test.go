// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package searchengine

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"tgloggerd/webapi/internal/daemon"
	"tgloggerd/webapi/internal/live"
	"tgloggerd/webapi/internal/live/livetest"
	"tgloggerd/webapi/internal/testdb"
)

// An indexer reconnecting to a hub whose browser slots are all taken
// still subscribes: the cap is the browsers', not the service's.
func TestHubSourceIgnoresClientCap(t *testing.T) {
	t.Parallel()
	key := []byte("0123456789abcdef0123456789abcdef")
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := livetest.New(t, key)
	dc, err := daemon.New(d.URL, key, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	hub := live.NewHub(live.DaemonSource{Client: dc, Log: quiet}, live.Options{
		MaxSubscribers: 1, Log: quiet,
		RetryMin: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { hub.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	c := d.Accept(t)
	c.Send(live.Event{Seq: 100, Kind: live.KindHello})
	deadline := time.Now().Add(5 * time.Second)
	for !hub.Up() {
		if time.Now().After(deadline) {
			t.Fatal("the hub did not come up")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// A browser takes the only slot.
	browser, _, err := hub.Subscribe(0, func(e live.Event) (live.Event, bool) { return e, true })
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()

	got := make(chan live.Event, 8)
	sctx, scancel := context.WithCancel(context.Background())
	var serr error
	ended := make(chan struct{})
	go func() {
		serr = HubSource{Hub: hub}.Stream(sctx, 0, func(e live.Event) { got <- e })
		close(ended)
	}()
	defer func() { scancel(); <-ended }()
	next := func() live.Event {
		t.Helper()
		select {
		case e := <-got:
			return e
		case <-ended:
			t.Fatalf("the indexer's stream ended: %v", serr)
		case <-time.After(5 * time.Second):
			t.Fatal("no event for the indexer")
		}
		return live.Event{}
	}
	if e := next(); e.Kind != live.KindHello || e.Seq != 100 {
		t.Fatalf("first %+v", e)
	}
	c.Send(live.Event{Seq: 101, Kind: live.KindMessageNew, ChatID: -1, MessageID: 1})
	if e := next(); e.Seq != 101 || e.Kind != live.KindMessageNew {
		t.Fatalf("got %+v", e)
	}
	// The indexer took no browser slot.
	if _, _, err := hub.Subscribe(0, func(e live.Event) (live.Event, bool) { return e, true }); err != live.ErrFull {
		t.Fatalf("a second browser: %v, want ErrFull", err)
	}
	browser.Close()
	other, _, err := hub.Subscribe(0, func(e live.Event) (live.Event, bool) { return e, true })
	if err != nil {
		t.Fatalf("the freed slot: %v", err)
	}
	other.Close()
}

// A change only its event brings to the index (a sender rewritten on a
// re-ingest: no newer edit date, no version row) and published while
// the service was down reaches the index after the restart: the hub
// resumes the daemon's stream where the indexer left it, and the
// daemon replays the event.
func TestIndexerResumesStreamAfterRestart(t *testing.T) {
	t.Parallel()
	key := []byte("0123456789abcdef0123456789abcdef")
	db := testdb.New(t, testdb.Logger, "sample")
	x := testIndex(t)
	d := livetest.New(t, key)
	dc, err := daemon.New(d.URL, key, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	const chat, msg = int64(-1001000000001), int64(410003 << 20)
	edited := func(seq uint64) live.Event {
		return live.Event{Seq: seq, Kind: live.KindMessageEdited, ChatID: chat, MessageID: msg}
	}
	// run starts the service's hub and messages' indexer as main does,
	// and returns the daemon's side of the hub's stream and a stop.
	run := func(wantSince string, hello uint64) (*livetest.Conn, func()) {
		hub := live.NewHub(live.DaemonSource{Client: dc, Log: quiet}, live.Options{
			Log: quiet, RetryMin: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond})
		ix := NewIndexer(db.DB, x, HubSource{Hub: hub}, IndexerOptions{Log: quiet,
			Flush: 50 * time.Millisecond, Pause: time.Millisecond})
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); hub.RunFrom(ctx, ResumeSeq(ctx, x)) }()
		go func() { defer wg.Done(); ix.Run(ctx) }()
		c := d.Accept(t)
		if c.Since != wantSince {
			cancel()
			wg.Wait()
			t.Fatalf("the hub resumed since=%q, want %q", c.Since, wantSince)
		}
		c.Send(live.Event{Seq: hello, Kind: live.KindHello})
		return c, func() { cancel(); wg.Wait() }
	}
	sender := func() int64 {
		doc, ok := getDoc(t, x, "g-3")
		if !ok || doc.SenderID == nil {
			return 0
		}
		return *doc.SenderID
	}

	c, stop := run("", 100)
	waitFor(t, "the backfill", 30*time.Second, func() bool {
		st, err := x.LoadState(context.Background())
		return err == nil && st.Group.Done && st.Private.Done
	})
	exec(t, db, "UPDATE telegram_group_messages SET text = 'seen live' WHERE id = 3")
	c.Send(edited(101))
	waitFor(t, "the live edit", 10*time.Second, func() bool {
		doc, ok := getDoc(t, x, "g-3")
		return ok && doc.Text == "seen live"
	})
	stop()

	// Down: a re-ingest rewrites the sender, and the daemon publishes it.
	exec(t, db, "UPDATE telegram_group_messages SET sender_user_id = 9299000001 WHERE id = 3")

	c, stop = run("101", 101)
	defer stop()
	c.Send(edited(102))
	waitFor(t, "the sender changed during the downtime", 10*time.Second, func() bool {
		return sender() == 9299000001
	})
}
