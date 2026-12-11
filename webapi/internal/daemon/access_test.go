// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAccess is a daemon that takes access reports, or refuses them
// while down is set; with downAfter > 0 it goes down once it has taken
// that many batches.
type fakeAccess struct {
	mu        sync.Mutex
	batches   [][]uint64
	down      bool
	downAfter int
}

func (f *fakeAccess) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []uint64 `json:"ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down || f.downAfter > 0 && len(f.batches) >= f.downAfter {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	f.batches = append(f.batches, in.IDs)
	w.Write([]byte(`{"ids":1,"updated":1}`))
}

func (f *fakeAccess) all() []uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []uint64
	for _, b := range f.batches {
		out = append(out, b...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func newReporter(t *testing.T, h http.Handler, log *bytes.Buffer) *AccessReporter {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, testKey, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return NewAccessReporter(c, slog.New(slog.NewTextHandler(log, nil)))
}

func TestAccessReporterBatches(t *testing.T) {
	f := &fakeAccess{}
	var log bytes.Buffer
	a := newReporter(t, f, &log)

	for id := uint64(1); id <= 2500; id++ {
		a.Record(id)
		a.Record(id) // served twice, reported once
	}
	a.Record(0) // never a file id
	a.Flush(context.Background())

	if len(f.batches) != 3 || len(f.batches[0]) > accessBatch ||
		len(f.batches[1]) > accessBatch || len(f.batches[2]) > accessBatch {
		t.Fatalf("batch sizes wrong: %d batches", len(f.batches))
	}
	got := f.all()
	if len(got) != 2500 || got[0] != 1 || got[2499] != 2500 {
		t.Fatalf("reported %d ids", len(got))
	}

	// Emptied: nothing is sent again.
	a.Flush(context.Background())
	if len(f.batches) != 3 {
		t.Error("ids sent twice")
	}
}

func TestAccessReporterKeepsAndLogsOnce(t *testing.T) {
	f := &fakeAccess{down: true}
	var log bytes.Buffer
	a := newReporter(t, f, &log)

	for i := 0; i < 3; i++ {
		a.Record(uint64(i + 1))
		a.Flush(context.Background())
	}
	if n := strings.Count(log.String(), "access report failed"); n != 1 {
		t.Errorf("failure logged %d times:\n%s", n, log.String())
	}

	// Back: the ids of the failed flushes are reported with the new
	// one, and recovery is logged.
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	a.Record(9)
	a.Flush(context.Background())
	if got := f.all(); len(got) != 4 || got[0] != 1 || got[2] != 3 || got[3] != 9 {
		t.Errorf("after recovery reported %v, want [1 2 3 9]", got)
	}
	if !strings.Contains(log.String(), "access reports work again") {
		t.Errorf("recovery not logged:\n%s", log.String())
	}
	a.Flush(context.Background())
	if len(f.all()) != 4 {
		t.Error("ids sent twice")
	}
}

// A flush that fails part way keeps only the batches not taken.
func TestAccessReporterKeepsUnsent(t *testing.T) {
	f := &fakeAccess{downAfter: 1}
	var log bytes.Buffer
	a := newReporter(t, f, &log)
	for id := uint64(1); id <= 2500; id++ {
		a.Record(id)
	}
	a.Flush(context.Background())
	if len(f.batches) != 1 || len(f.all()) != accessBatch {
		t.Fatalf("taken before the failure: %d batches, %d ids", len(f.batches), len(f.all()))
	}
	if !strings.Contains(log.String(), "kept=1500 dropped=0") {
		t.Errorf("failure not logged with the kept ids:\n%s", log.String())
	}

	f.mu.Lock()
	f.downAfter = 0
	f.mu.Unlock()
	a.Flush(context.Background())
	got := f.all()
	if len(got) != 2500 || got[0] != 1 || got[2499] != 2500 {
		t.Fatalf("reported %d ids", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i] == got[i-1] {
			t.Fatalf("id %d reported twice", got[i])
		}
	}
}

// The kept ids stay within accessMaxPending, beside those recorded
// meanwhile.
func TestAccessReporterKeepBound(t *testing.T) {
	a := NewAccessReporter(&Client{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for id := uint64(1); id < accessMaxPending; id++ {
		a.ids[id] = struct{}{}
	}
	// 5 is pending already; one more fits; the rest do not.
	if n := a.keep([]uint64{5, 1 << 40, 1<<40 + 1, 1<<40 + 2}); n != 2 {
		t.Errorf("kept %d, want 2", n)
	}
	if len(a.ids) != accessMaxPending {
		t.Errorf("%d pending, want %d", len(a.ids), accessMaxPending)
	}
}

func TestAccessReporterRun(t *testing.T) {
	f := &fakeAccess{}
	a := newReporter(t, f, &bytes.Buffer{})
	a.every = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	a.Record(42)
	deadline := time.Now().Add(5 * time.Second)
	for len(f.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if got := f.all(); len(got) != 1 || got[0] != 42 {
		t.Errorf("Run reported %v, want [42]", got)
	}
}

func TestAccessReporterOff(t *testing.T) {
	var a *AccessReporter = NewAccessReporter(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if a != nil {
		t.Fatal("a reporter without a client")
	}
	a.Record(1)
	a.Flush(context.Background())
	a.Run(context.Background())
}
