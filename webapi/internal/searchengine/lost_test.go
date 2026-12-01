// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package searchengine

import (
	"context"
	"net/http"
	"testing"
	"time"

	"tgloggerd/webapi/internal/live"
	"tgloggerd/webapi/internal/logdb"
	"tgloggerd/webapi/internal/testdb"
)

// An index lost or made again is never answered from as complete: its
// state names the index it describes, a new index starts without one,
// and one the engine made by itself is replaced.

// ready is whether a new engine on x (no cached state) answers entity.
func ready(t *testing.T, x *Index, entity string, o EngineOptions) (bool, string) {
	t.Helper()
	o.Log = quiet
	if x.kind == ProfileUsers {
		o.Users = x
	} else if x.kind == ProfileGroups {
		o.Groups = x
	}
	return NewEngine(x, o).Ready(context.Background(), entity)
}

func deleteIndex(t *testing.T, x *Index, name string) {
	t.Helper()
	if err := x.c.do(context.Background(), http.MethodDelete, "/"+seg(name), nil, nil); err != nil {
		t.Fatal(err)
	}
}

func layoutVersion(t *testing.T, x *Index) int {
	t.Helper()
	var m map[string]struct {
		Mappings struct {
			Meta struct {
				Version int `json:"version"`
			} `json:"_meta"`
		} `json:"mappings"`
	}
	if err := x.c.do(context.Background(), http.MethodGet, "/"+seg(x.name)+"/_mapping", nil,
		&m); err != nil {
		t.Fatal(err)
	}
	return m[x.name].Mappings.Meta.Version
}

// The messages index lost while its -state index survives: the state
// describes the lost index, so the new one is behind until backfilled.
func TestIndexRemadeKeepsNoState(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t)
	ctx := context.Background()
	gm := logdb.GroupMessages.Name
	want := allDocs(t, e.x, ScopeGroup)
	if ok, why := ready(t, e.x, gm, EngineOptions{}); !ok {
		t.Fatalf("indexed: not ready (%s)", why)
	}

	deleteIndex(t, e.x, e.x.Name())
	if ok, _ := ready(t, e.x, gm, EngineOptions{}); ok {
		t.Error("ready without an index")
	}
	// The service's next start makes the index again.
	if err := e.x.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, _ := ready(t, e.x, gm, EngineOptions{}); ok {
		t.Error("a new, empty index is ready on the lost one's state")
	}
	if st, err := e.x.LoadState(ctx); err != nil || st.Group.Done || st.Private.Done {
		t.Errorf("the lost index's state is kept: %+v %v", st, err)
	}

	ix := NewIndexer(e.db.DB, e.x, nil, IndexerOptions{Log: quiet, Pause: time.Millisecond})
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := allDocs(t, e.x, ScopeGroup); n != want {
		t.Errorf("backfilled again: %d group documents, want %d", n, want)
	}
	if ok, why := ready(t, e.x, gm, EngineOptions{}); !ok {
		t.Errorf("backfilled again: not ready (%s)", why)
	}
}

// Writes into a missing index make the engine create one by itself,
// with a mapping of its own (no analyzers, no layout version), and so
// does a state written into a missing -state index. That index is
// never answered from, and the next Ensure replaces it.
func TestIndexAutoCreatedReplaced(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t)
	ctx := context.Background()
	gm := logdb.GroupMessages.Name
	want := allDocs(t, e.x, ScopeGroup)
	old, err := e.x.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if err := e.x.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	// What a running indexer of the lost index writes next.
	d := Doc{Scope: ScopeGroup, RowID: 1, ChatID: -1, MessageID: 1, ContentType: "text",
		Text: "hello git.kernel.org"}
	if err := e.x.Bulk(ctx, []Op{{ID: DocID(ScopeGroup, 1), Doc: &d}}); err != nil {
		t.Fatal(err)
	}
	if err := e.x.SaveState(ctx, old); err != nil {
		t.Fatal(err)
	}
	if v := layoutVersion(t, e.x); v != 0 {
		t.Fatalf("the engine's own index has layout version %d", v)
	}
	if ok, _ := ready(t, e.x, gm, EngineOptions{}); ok {
		t.Error("the engine's own index is ready")
	}

	if err := e.x.Ensure(ctx); err != nil {
		t.Fatalf("Ensure of the engine's own index: %v", err)
	}
	if v := layoutVersion(t, e.x); v != mappingVersion {
		t.Errorf("made again with layout version %d, want %d", v, mappingVersion)
	}
	if ok, _ := ready(t, e.x, gm, EngineOptions{}); ok {
		t.Error("ready before the backfill")
	}
	ix := NewIndexer(e.db.DB, e.x, nil, IndexerOptions{Log: quiet, Pause: time.Millisecond})
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := allDocs(t, e.x, ScopeGroup); n != want {
		t.Errorf("backfilled again: %d group documents, want %d", n, want)
	}
	if ok, why := ready(t, e.x, gm, EngineOptions{}); !ok {
		t.Errorf("backfilled again: not ready (%s)", why)
	}
}

// A profile index made again is behind until its pass has filled it.
func TestProfileIndexRemadeKeepsNoState(t *testing.T) {
	t.Parallel()
	e := profileEnv(t)
	ctx := context.Background()
	ux := e.eng.profiles[logdb.Users.Name].x
	users := logdb.Users.Name
	want := profileCount(t, ux)
	if ok, why := ready(t, ux, users, EngineOptions{}); !ok {
		t.Fatalf("indexed: not ready (%s)", why)
	}

	deleteIndex(t, ux, ux.Name())
	if err := ux.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, _ := ready(t, ux, users, EngineOptions{}); ok {
		t.Error("a new, empty profile index is ready on the lost one's state")
	}
	px, err := NewProfileIndexer(e.db.DB, ux, nil, IndexerOptions{Log: quiet, Pause: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := px.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if n := profileCount(t, ux); n != want {
		t.Errorf("filled again: %d documents, want %d", n, want)
	}
	if ok, why := ready(t, ux, users, EngineOptions{}); !ok {
		t.Errorf("filled again: not ready (%s)", why)
	}
}

// The index deleted under a running indexer (or lost with the engine's
// data while the service runs): the next write makes the engine create
// an index by itself, and the indexer's state is written into a new
// -state index. The engine never answers from that index; the indexer
// notices, makes the index again with its mapping and backfills it, and
// only then are searches answered from it, complete.
func TestIndexerRebuildsLostIndex(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample")
	x := testIndex(t)
	ctx := context.Background()
	gm := logdb.GroupMessages.Name
	src := chanSource{ch: make(chan live.Event, 16)}
	ix := NewIndexer(db.DB, x, src, IndexerOptions{Log: quiet, Flush: 50 * time.Millisecond,
		Pause: time.Millisecond})
	ix.checkEvery = 200 * time.Millisecond
	runIndexer(t, ix)
	waitFor(t, "ready", 10*time.Second, func() bool {
		ok, _ := ready(t, x, gm, EngineOptions{})
		return ok
	})
	want := allDocs(t, x, ScopeGroup)

	if err := x.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	const chat, msg = int64(-1001000000001), int64(490001 << 20)
	exec(t, db, "INSERT INTO telegram_group_messages (id, chat_id, message_id, sender_user_id, "+
		"date, content_type, text) VALUES (100, ?, ?, 9299000001, 1794931200, 'text', "+
		"'written after the index was lost')", chat, msg)
	src.ch <- live.Event{Kind: live.KindMessageNew, ChatID: chat, MessageID: msg}

	waitFor(t, "the index made again and backfilled", 20*time.Second, func() bool {
		ok, _ := ready(t, x, gm, EngineOptions{})
		if !ok {
			return false
		}
		if v := layoutVersion(t, x); v != mappingVersion {
			t.Fatalf("answering from an index of layout version %d", v)
		}
		if n := allDocs(t, x, ScopeGroup); n != want+1 {
			t.Fatalf("answering from an index of %d group documents, want %d", n, want+1)
		}
		return true
	})
}

// The same for a profile index.
func TestProfileIndexerRebuildsLostIndex(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample")
	ux := testProfileIndex(t, ProfileUsers)
	ctx := context.Background()
	users := logdb.Users.Name
	px, err := NewProfileIndexer(db.DB, ux, nil, IndexerOptions{Log: quiet,
		Flush: 50 * time.Millisecond, Pause: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	px.checkEvery = 200 * time.Millisecond
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		px.Run(rctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("the indexer did not stop")
		}
	})
	waitFor(t, "ready", 10*time.Second, func() bool {
		ok, _ := ready(t, ux, users, EngineOptions{})
		return ok
	})
	want := profileCount(t, ux)

	if err := ux.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	// A write as the indexer's own may send next. The indexer may be
	// making the index again at the same moment, so this write may
	// fail; either way the index must end up made right.
	d := ProfileDoc{RowID: 1, Text: "written after the index was lost"}
	_ = ux.Bulk(ctx, []Op{{ID: profileDocID(1), Profile: &d}})
	waitFor(t, "the index made again and filled", 20*time.Second, func() bool {
		ok, _ := ready(t, ux, users, EngineOptions{})
		if !ok {
			return false
		}
		if v := layoutVersion(t, ux); v != profileVersion {
			t.Fatalf("answering from an index of layout version %d", v)
		}
		if n := profileCount(t, ux); n != want {
			t.Fatalf("answering from an index of %d documents, want %d", n, want)
		}
		return true
	})
}

// A database restored from an older dump while the engine kept its
// data: the state is past the tables' last rows, and the index holds
// documents of rows the database no longer has. The index is rebuilt.
func TestIndexAheadOfDatabaseRebuilt(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t)
	ctx := context.Background()
	gm := logdb.GroupMessages.Name
	want := allDocs(t, e.x, ScopeGroup)
	st, err := e.x.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	real := st.Group.NextID
	// As the index was before the restore: rows past the dump's end.
	gone := Doc{Scope: ScopeGroup, RowID: real + 50, ChatID: -1001000000001, MessageID: 1,
		ContentType: "text", Text: "a row the restored database lacks"}
	if err := e.x.Bulk(ctx, []Op{{ID: DocID(ScopeGroup, gone.RowID), Doc: &gone}}); err != nil {
		t.Fatal(err)
	}
	st.Group.NextID = real + 50
	if err := e.x.SaveState(ctx, st); err != nil {
		t.Fatal(err)
	}

	ix := NewIndexer(e.db.DB, e.x, nil, IndexerOptions{Log: quiet, Pause: time.Millisecond})
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.x.LoadState(ctx); st.Group.NextID != real {
		t.Errorf("next id %d after the restore, want the table's last row %d", st.Group.NextID, real)
	}
	if _, ok := getDoc(t, e.x, DocID(ScopeGroup, gone.RowID)); ok {
		t.Error("the document of a row the database lacks is kept")
	}
	if n := allDocs(t, e.x, ScopeGroup); n != want {
		t.Errorf("%d group documents, want %d", n, want)
	}
	if ok, why := ready(t, e.x, gm, EngineOptions{}); !ok {
		t.Errorf("rebuilt: not ready (%s)", why)
	}
}
