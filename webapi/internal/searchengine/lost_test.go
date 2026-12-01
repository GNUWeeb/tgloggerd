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

	"tgloggerd/webapi/internal/logdb"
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
