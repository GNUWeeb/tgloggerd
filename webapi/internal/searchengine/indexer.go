// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package searchengine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"tgloggerd/webapi/internal/live"
)

// The indexer keeps the index in step with the message tables, from
// three sides:
//
//   - The daemon's event stream (message.new, .edited, .deleted): each
//     event names a row by chat and message id; the indexer reads the
//     row again by the tables' unique (chat_id, message_id) keys and
//     writes its document, gathering the events of half a second into
//     one read and one bulk.
//     The state keeps the seq up to which the events are written
//     (State.Seq), and the service resumes the daemon's stream after
//     it when it starts (ResumeSeq, live.Hub.RunFrom), so the events
//     of a downtime the daemon still holds are replayed.
//   - The catch-up pass: the rows above the state's NextID, in primary
//     key order, a batch at a time with a pause between batches, so
//     the live MySQL is never starved. From an empty state it is the
//     backfill of the whole archive; once done it picks up the rows the
//     stream missed. It never filters on created_at, which has no
//     index.
//   - The reconcile, every Reconcile (more often while no stream
//     delivers): the catch-up pass, then the rows deleted
//     (deleted_at's index) and edited (the (chat_id, edit_date)
//     indexes, a batch of the chats with messages at a time) since the
//     last reconcile began, less a margin, and the rows with a version
//     recorded since the last reconcile (below). It repairs what the
//     stream missed: a disconnect, a resync, a downtime of the
//     service.
//
// An edit carries Telegram's edit date, not when the daemon logged it,
// so an edit logged late (after an outage of the daemon) has an edit
// date older than any window, and the edit date probes miss it when
// its event was lost. Every edit that changes a message's content also
// adds a row to the version table (telegram_*_message_edits) in the
// same transaction, and those rows' ids follow the order they were
// logged in: the daemon writes them from one thread only. So the
// reconcile also follows the version tables by id, from a cursor in
// the state (TableState.EditID), and reads again the messages of the
// versions past it. That covers an edit the server hid (edit_hide) as
// well: it has no edit date (0), but its version, stamped 0, is
// recorded like any other. Should versions ever be written from several
// threads at once, an id could become visible after a higher one, and
// the cursor would have to re-read an overlap.
//
// A message a recheck marked deleted can come back: the daemon then
// clears deleted_at with neither a version row nor a newer edit date,
// so the reconcile keeps the rows it wrote as deleted on a recheck in
// the state (TableState.Rechecked) and reads them again each time
// (repairRestored).
//
// Every write is idempotent (document id from scope and row id), so a
// row written twice, by an event and by the reconcile, is harmless.
// One indexer per index: run it in one instance of the service only.

// IndexerOptions are the indexer's limits; zero fields take defaults.
type IndexerOptions struct {
	// Batch is the rows read per query of the catch-up pass and the
	// reconcile (default 1000); Pause the wait between two (default
	// 200 ms).
	Batch int
	Pause time.Duration
	// Reconcile is the time between two reconciles (default 10
	// minutes), NoStream the time while no event stream delivers
	// (default 1 minute), Margin how far before the last reconcile's
	// start the next one looks for edits and deletions (default 5
	// minutes).
	Reconcile time.Duration
	NoStream  time.Duration
	Margin    time.Duration
	// Flush is how long events are gathered before their rows are read
	// (default 500 ms).
	Flush time.Duration
	Log   *slog.Logger
}

func (o *IndexerOptions) defaults() {
	if o.Batch <= 0 {
		o.Batch = 1000
	}
	if o.Pause <= 0 {
		o.Pause = 200 * time.Millisecond
	}
	if o.Reconcile <= 0 {
		o.Reconcile = 10 * time.Minute
	}
	if o.NoStream <= 0 {
		o.NoStream = time.Minute
	}
	if o.Margin <= 0 {
		o.Margin = 5 * time.Minute
	}
	if o.Flush <= 0 {
		o.Flush = 500 * time.Millisecond
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
}

// Indexer keeps one index in step with the message tables.
type Indexer struct {
	db  *sql.DB
	x   *Index
	src live.Source // nil: no event stream, the reconcile alone
	o   IndexerOptions
	now func() time.Time

	events   chan live.Event
	up       atomic.Bool // the stream delivers
	overflow atomic.Bool // events were dropped: reconcile

	// Owned by Run's goroutine.
	opened     bool // st is the state of the index as open found it
	checked    time.Time
	checkEvery time.Duration
	st         State
	saved      time.Time // when st was last written
	pending    map[msgKey]struct{}
	reconcile  time.Time // when the next reconcile is due
	// taken is the seq of the last event taken from the stream; a
	// flush that empties pending moves the state's Seq to it.
	taken uint64
}

// NewIndexer is an indexer reading db (the logger's schema) into x, fed
// by src (nil for none).
func NewIndexer(db *sql.DB, x *Index, src live.Source, o IndexerOptions) *Indexer {
	o.defaults()
	return &Indexer{
		db: db, x: x, src: src, o: o, now: time.Now,
		events:     make(chan live.Event, 4096),
		pending:    map[msgKey]struct{}{},
		checkEvery: checkEvery,
	}
}

// msgKey names a row as the events do.
type msgKey struct{ chat, msg int64 }

// table is one message table as the indexer reads it.
type table struct {
	scope, name string
	sel         string // the columns scanDocs reads, in its order
	// versions is the table of the messages' earlier versions, and
	// versionOf its column naming the message row.
	versions, versionOf string
	// deletedAt is the index on deleted_at alone.
	deletedAt string
}

// rechecked is 1 for a row the daemon marked deleted because a recheck
// against Telegram found it gone (meta.deleted_on_recheck, JSON true),
// else 0.
const rechecked = "COALESCE(JSON_UNQUOTE(JSON_EXTRACT(m.meta, '$.deleted_on_recheck')) = 'true', 0)"

var tables = []table{
	{ScopeGroup, "telegram_group_messages", "m.id, m.chat_id, m.message_id, " +
		"m.sender_user_id, m.date, m.edit_date, m.deleted_at IS NOT NULL, " +
		"m.content_type, COALESCE(m.text, ''), 0, " + rechecked,
		"telegram_group_message_edits", "group_message_id", "idx_group_messages_deleted_at"},
	{ScopePrivate, "telegram_private_messages", "m.id, m.chat_id, m.message_id, " +
		"m.sender_id, m.date, m.edit_date, m.deleted_at IS NOT NULL, " +
		"m.content_type, COALESCE(m.text, ''), m.is_outgoing, " + rechecked,
		"telegram_private_message_edits", "private_message_id", "idx_private_messages_deleted_at"},
}

// tableOf is the table of a chat: groups have negative chat ids.
func tableOf(chat int64) *table {
	if chat < 0 {
		return &tables[0]
	}
	return &tables[1]
}

// hint bounds every statement of the indexer, so a slow one gives up
// instead of holding a connection the pages need.
const hint = "SELECT /*+ MAX_EXECUTION_TIME(10000) */ "

func scanDocs(rs *sql.Rows, scope string) ([]Doc, error) {
	defer rs.Close()
	var out []Doc
	for rs.Next() {
		d := Doc{Scope: scope}
		var sender sql.NullInt64
		var ctype sql.NullString
		if err := rs.Scan(&d.RowID, &d.ChatID, &d.MessageID, &sender, &d.Date, &d.EditDate,
			&d.Deleted, &ctype, &d.Text, &d.Outgoing, &d.Rechecked); err != nil {
			return nil, err
		}
		if sender.Valid {
			d.SenderID = &sender.Int64
		}
		d.ContentType = ctype.String
		out = append(out, d)
	}
	return out, rs.Err()
}

// query reads the rows of t matching where, and notes the ones deleted
// on a recheck among them (noteRechecked): every row the indexer
// writes is read here.
func (ix *Indexer) query(ctx context.Context, t *table, where string, args ...any) ([]Doc, error) {
	rs, err := ix.db.QueryContext(ctx, hint+t.sel+" FROM "+t.name+" m WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	docs, err := scanDocs(rs, t.scope)
	if err == nil {
		ix.noteRechecked(t, docs)
	}
	return docs, err
}

// recheckedMax bounds the rows a table's state watches for a return
// (TableState.Rechecked); past it the oldest are let go. The reconcile
// reads the list back a batch at a time (repairRestored), so the bound
// is for the state document only, where a row takes about 10 bytes:
// the list keeps every row a recheck marked deleted that stayed so,
// which pile up slowly, and the oldest of them are the least likely to
// come back.
const recheckedMax = 10000

// noteRechecked adds the rows of docs whose documents say deleted on a
// recheck to their table's watch list.
func (ix *Indexer) noteRechecked(t *table, docs []Doc) {
	ts := ix.st.table(t.scope)
	for i := range docs {
		d := &docs[i]
		if !d.Deleted || !d.Rechecked || strings.TrimSpace(d.Text) == "" {
			continue
		}
		at, found := slices.BinarySearch(ts.Rechecked, d.RowID)
		if !found {
			ts.Rechecked = slices.Insert(ts.Rechecked, at, d.RowID)
		}
	}
	if n := len(ts.Rechecked) - recheckedMax; n > 0 {
		ix.o.Log.Warn("search index: too many rows deleted on a recheck to watch; "+
			"letting the oldest go", "table", t.name, "rows", n)
		ts.Rechecked = slices.Delete(ts.Rechecked, 0, n)
	}
}

// ops are the writes for rows read again: a row without text has no
// document (it may have had one before an edit).
func ops(docs []Doc) []Op {
	out := make([]Op, 0, len(docs))
	for i := range docs {
		d := &docs[i]
		if strings.TrimSpace(d.Text) == "" {
			out = append(out, Op{ID: DocID(d.Scope, d.RowID), Delete: true})
			continue
		}
		out = append(out, Op{ID: DocID(d.Scope, d.RowID), Doc: d})
	}
	return out
}

// Run keeps the index in step until ctx ends. It returns only then:
// an engine or database that fails is retried, and an index found
// gone or made again is made and backfilled anew.
func (ix *Indexer) Run(ctx context.Context) {
	log := ix.o.Log
	following := false
	for {
		if !retry(ctx, log, "preparing the index", func() error { return ix.open(ctx) }) {
			return
		}
		if ix.src != nil && !following {
			following = true
			go follow(ctx, ix.src, log, isMessageEvent, ix.st.Seq, &ix.up, func(e live.Event) {
				select {
				case ix.events <- e:
				default:
					// The indexer is behind (a reconcile or a slow
					// engine): the reconcile repairs what is dropped.
					ix.overflow.Store(true)
				}
			})
		}
		if !ix.run(ctx) {
			return
		}
	}
}

// run keeps the open index in step until ctx ends (false) or the index
// is found lost (true: open it again).
func (ix *Indexer) run(ctx context.Context) bool {
	log := ix.o.Log
	// Once the catch-up is done, reconcile at once: what happened while
	// the service was down.
	ix.reconcile = ix.now()

	flush := time.NewTicker(ix.o.Flush)
	defer flush.Stop()
	step := time.NewTimer(0)
	defer step.Stop()
	for ix.opened {
		select {
		case <-ctx.Done():
			ix.save(context.Background(), true)
			return false
		case e := <-ix.events:
			ix.event(e)
			if len(ix.pending) >= 500 {
				ix.flush(ctx)
			}
		case <-flush.C:
			ix.flush(ctx)
			ix.heartbeat(ctx)
			if ix.opened && ix.done() && !ix.now().Before(ix.reconcile) {
				ix.runReconcile(ctx)
			}
		case <-step.C:
			if ix.done() {
				continue
			}
			wait := ix.o.Pause
			if err := ix.catchUpStep(ctx); err != nil && ctx.Err() == nil {
				log.Warn("search index: catch-up", "err", err)
				wait = 10 * time.Second
			}
			if !ix.done() {
				step.Reset(wait)
			} else {
				log.Info("search index: caught up", "index", ix.x.Name(),
					"group_next_id", ix.st.Group.NextID, "private_next_id", ix.st.Private.NextID)
			}
		}
	}
	return true
}

// errIndexLost: the index is gone, or is not the one the state
// describes any more.
var errIndexLost = errors.New("the index is gone or was made again")

// checkEvery is how often a running indexer checks that its index is
// still the one it opened.
const checkEvery = 30 * time.Second

// checkIndex checks, when checkEvery has passed or when forced, that
// the index is still the one the state describes (Index.describes).
// One deleted, or made again (by the engine itself, when a write named
// it while it was missing), is lost: the indexer closes it (opened
// false) for Run to open it again, which makes it with the right
// mapping and backfills it. An engine that does not answer decides
// nothing.
func (ix *Indexer) checkIndex(ctx context.Context, force bool) error {
	if !force && ix.now().Sub(ix.checked) < ix.checkEvery {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ok, err := ix.x.describes(cctx, ix.st.IndexUUID)
	if err != nil {
		return err
	}
	ix.checked = ix.now()
	if !ok {
		ix.o.Log.Warn("search index: the index is gone or was made again; making it "+
			"anew and backfilling it", "index", ix.x.Name())
		ix.opened = false
		return errIndexLost
	}
	return nil
}

// open makes the index when it is missing (Index.open) and reads its
// state, which it binds to the index: a state of another index of the
// name, or none, starts the backfill. A state without an index uuid,
// written before states named their index, is taken as this index's.
func (ix *Indexer) open(ctx context.Context) error {
	uuid, err := ix.x.open(ctx)
	if err != nil {
		return err
	}
	st, err := ix.x.LoadState(ctx)
	if err != nil {
		return err
	}
	if st.IndexUUID != "" && st.IndexUUID != uuid {
		ix.o.Log.Warn("search index: the state is of another index of the name; "+
			"indexing again", "index", ix.x.Name())
		st = State{}
	}
	if !st.fresh() {
		ahead, err := ix.ahead(ctx, &st)
		if err != nil {
			return err
		}
		if ahead != "" {
			// The database was restored from an older dump while the
			// engine kept its data: the index holds rows the database
			// does not, and rows logged from now on take ids the state
			// counts as indexed. Only a rebuild is right.
			ix.o.Log.Warn("search index: the index is ahead of the database (restored "+
				"from an older dump?); rebuilding it", "index", ix.x.Name(), "table", ahead)
			if err := ix.x.Drop(ctx); err != nil {
				return err
			}
			return ix.open(ctx)
		}
	}
	if st.fresh() {
		// A new index: the first reconcile looks for edits and
		// deletions from the backfill's start on. The backfill reads
		// every row as it is then, so the versions recorded so far
		// are in it.
		st = State{ReconciledAt: ix.now().Unix()}
		for i := range tables {
			t := &tables[i]
			n, err := ix.maxID(ctx, t.versions)
			if err != nil {
				return err
			}
			st.table(t.scope).EditID = n
			// The backfill notes the rows deleted on a recheck as it
			// reads them (noteRechecked).
			st.table(t.scope).RecheckedSeeded = true
		}
		ix.o.Log.Info("search index: starting the backfill", "index", ix.x.Name())
	}
	st.IndexUUID = uuid
	// Whatever happened while the service was down is not in the index
	// until the first reconcile: the stream does not replay it.
	st.RepairDue = true
	ix.st = st
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ix.x.SaveState(cctx, ix.st); err != nil {
		return err
	}
	ix.saved = ix.now()
	ix.checked = ix.now()
	ix.opened = true
	return nil
}

// retry runs f until it succeeds or ctx ends (false).
func retry(ctx context.Context, log *slog.Logger, what string, f func() error) bool {
	wait := time.Second
	for {
		err := f()
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		log.Warn("search index: "+what, "err", err, "retry_in", wait)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
		wait = min(wait*2, time.Minute)
	}
}

// done is whether the catch-up pass reached the end of both tables.
func (ix *Indexer) done() bool { return ix.st.Group.Done && ix.st.Private.Done }

// follow keeps the event source connected, from since (0: now) and
// then resuming after the last seq seen, until ctx ends. It hands
// deliver the resyncs and the events of the kinds want takes, and
// keeps up set while the stream delivers.
func follow(ctx context.Context, src live.Source, log *slog.Logger, want func(string) bool,
	since uint64, up *atomic.Bool, deliver func(live.Event)) {
	wait := time.Second
	for ctx.Err() == nil {
		got := false
		err := src.Stream(ctx, since, func(e live.Event) {
			got = true
			if e.Seq > since {
				since = e.Seq
			}
			switch {
			case e.Kind == live.KindHello || e.Kind == live.KindResync:
				up.Store(true)
			case !want(e.Kind):
				return
			}
			deliver(e)
		})
		up.Store(false)
		if ctx.Err() != nil {
			return
		}
		if got {
			wait = time.Second
		}
		log.Debug("search index: event stream ended", "err", err, "retry_in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

// event takes one event of the stream.
func (ix *Indexer) event(e live.Event) {
	switch e.Kind {
	case live.KindResync:
		// Events were missed: reconcile soon.
		ix.repairDue(context.Background())
		ix.taken = e.Seq
	case live.KindMessageNew, live.KindMessageEdited, live.KindMessageDeleted:
		if e.ChatID != 0 && e.MessageID != 0 {
			ix.pending[msgKey{e.ChatID, e.MessageID}] = struct{}{}
		}
		ix.taken = e.Seq
	}
}

// maxPending bounds the events kept while the engine or MySQL fails;
// past it they are dropped and the reconcile repairs them.
const maxPending = 100000

// flush reads the rows of the pending events and writes their
// documents. On failure they stay pending for the next flush.
func (ix *Indexer) flush(ctx context.Context) {
	if ix.overflow.Swap(false) {
		ix.repairDue(ctx)
	}
	if len(ix.pending) == 0 {
		ix.st.Seq = ix.taken
		return
	}
	by := map[*table][]msgKey{}
	for k := range ix.pending {
		t := tableOf(k.chat)
		by[t] = append(by[t], k)
	}
	var all []Op
	for t, keys := range by {
		for len(keys) > 0 {
			n := min(len(keys), 500)
			args := make([]any, 0, 2*n)
			for _, k := range keys[:n] {
				args = append(args, k.chat, k.msg)
			}
			docs, err := ix.query(ctx, t, "(m.chat_id, m.message_id) IN ("+
				strings.TrimSuffix(strings.Repeat("(?, ?), ", n), ", ")+")", args...)
			if err != nil {
				ix.flushFailed(err)
				return
			}
			all = append(all, ops(docs)...)
			keys = keys[n:]
		}
	}
	if err := ix.x.Bulk(ctx, all); err != nil {
		ix.flushFailed(err)
		return
	}
	clear(ix.pending)
	ix.st.Seq = ix.taken
}

func (ix *Indexer) flushFailed(err error) {
	ix.o.Log.Warn("search index: writing the events' rows", "err", err, "pending", len(ix.pending))
	if len(ix.pending) > maxPending {
		clear(ix.pending)
		ix.repairDue(context.Background())
	}
}

// repairDue notes that the index may lack what the stream missed: a
// reconcile at once, and searches use MySQL until one succeeds. The
// state is written at once, so they know.
func (ix *Indexer) repairDue(ctx context.Context) {
	ix.reconcile = ix.now()
	if !ix.st.RepairDue {
		ix.st.RepairDue = true
		ix.save(ctx, true)
	}
}

// heartbeat records that the index is in step while the stream
// delivers, nothing waits and no repair is due: searches check
// SyncedAt.
func (ix *Indexer) heartbeat(ctx context.Context) {
	if err := ix.checkIndex(ctx, false); errors.Is(err, errIndexLost) {
		// Its state would describe the index that was lost.
		return
	}
	if ix.up.Load() && len(ix.pending) == 0 && ix.done() && !ix.st.RepairDue {
		ix.st.SyncedAt = ix.now().Unix()
	}
	ix.save(ctx, false)
}

// stateEvery is how often the state is written when only SyncedAt
// moved.
const stateEvery = 30 * time.Second

// save writes the state when forced or when stateEvery has passed.
func (ix *Indexer) save(ctx context.Context, force bool) {
	if !force && ix.now().Sub(ix.saved) < stateEvery {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ix.x.SaveState(ctx, ix.st); err != nil {
		ix.o.Log.Warn("search index: saving the state", "err", err)
		return
	}
	ix.saved = ix.now()
}

// catchUpStep reads one batch of each table not caught up yet, above
// its NextID, and writes their documents. A row without text is
// skipped: it has no document, and the reconcile removes one an edit
// left behind.
func (ix *Indexer) catchUpStep(ctx context.Context) error {
	for i := range tables {
		t := &tables[i]
		ts := ix.st.table(t.scope)
		if ts.Done {
			continue
		}
		n, err := ix.catchUp(ctx, t, ts)
		if err != nil {
			return err
		}
		if n < ix.o.Batch {
			ts.Done = true
		}
		ix.save(ctx, true)
	}
	return nil
}

// catchUp reads and writes one batch of t above ts.NextID, moving it
// on, and returns the rows read.
func (ix *Indexer) catchUp(ctx context.Context, t *table, ts *TableState) (int, error) {
	docs, err := ix.query(ctx, t, "m.id > ? ORDER BY m.id LIMIT ?", ts.NextID, ix.o.Batch)
	if err != nil {
		return 0, err
	}
	var writes []Op
	for _, op := range ops(docs) {
		if !op.Delete {
			writes = append(writes, op)
		}
	}
	if err := ix.x.Bulk(ctx, writes); err != nil {
		return 0, err
	}
	if len(docs) > 0 {
		ts.NextID = docs[len(docs)-1].RowID
	}
	return len(docs), nil
}

// runReconcile reconciles and schedules the next one.
func (ix *Indexer) runReconcile(ctx context.Context) {
	if err := ix.Reconcile(ctx); err != nil && ctx.Err() == nil {
		if errors.Is(err, errIndexLost) {
			return
		}
		ix.o.Log.Warn("search index: reconcile", "err", err)
		// Until one succeeds, nothing says the index is in step.
		ix.repairDue(ctx)
		ix.reconcile = ix.now().Add(time.Minute)
		return
	}
	every := ix.o.Reconcile
	if !ix.up.Load() {
		every = min(every, ix.o.NoStream)
	}
	ix.reconcile = ix.now().Add(every)
}

// Reconcile repairs what the stream missed: the rows above NextID, and
// the rows deleted or edited since the last reconcile began (less the
// margin). Run's goroutine calls it; tests call it directly instead
// of Run.
func (ix *Indexer) Reconcile(ctx context.Context) error {
	if ix.opened {
		if err := ix.checkIndex(ctx, true); err != nil {
			return err
		}
	} else if err := ix.open(ctx); err != nil {
		return err
	}
	start := ix.now()
	for i := range tables {
		t := &tables[i]
		ts := ix.st.table(t.scope)
		for {
			n, err := ix.catchUp(ctx, t, ts)
			if err != nil {
				return err
			}
			if n < ix.o.Batch {
				break
			}
			if err := ix.pause(ctx); err != nil {
				return err
			}
		}
		ts.Done = true
	}
	since := ix.st.ReconciledAt - int64(ix.o.Margin/time.Second)
	window := max(start.Unix()-since, 1)
	for i := range tables {
		t := &tables[i]
		// Deleted: deleted_at is when the daemon saw it, in the
		// server's clock, so the window is counted there too.
		if err := ix.repair(ctx, t, "m.deleted_at >= NOW() - INTERVAL ? SECOND", window); err != nil {
			return fmt.Errorf("%s, deleted rows: %w", t.name, err)
		}
		if err := ix.repairEdits(ctx, t, since); err != nil {
			return fmt.Errorf("%s, edited rows: %w", t.name, err)
		}
		if err := ix.repairVersioned(ctx, t, ix.st.table(t.scope)); err != nil {
			return fmt.Errorf("%s, versions: %w", t.versions, err)
		}
		if err := ix.repairRestored(ctx, t, ix.st.table(t.scope)); err != nil {
			return fmt.Errorf("%s, rows deleted on a recheck: %w", t.name, err)
		}
	}
	// What the stream sent meanwhile is written by the next flush; a
	// dropped event asks for another reconcile (flush).
	ix.st.ReconciledAt = start.Unix()
	ix.st.SyncedAt = start.Unix()
	ix.st.RepairDue = false
	ix.o.Log.Debug("search index: reconciled", "index", ix.x.Name())
	ix.save(ctx, true)
	return nil
}

func (ix *Indexer) pause(ctx context.Context) error { return sleep(ctx, ix.o.Pause) }

// sleep waits d, or less when ctx ends (its error).
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// repair writes the documents of the rows matching cond, a batch at a
// time in id order.
func (ix *Indexer) repair(ctx context.Context, t *table, cond string, args ...any) error {
	var after int64
	for {
		a := append(append([]any{}, args...), after, ix.o.Batch)
		docs, err := ix.query(ctx, t, cond+" AND m.id > ? ORDER BY m.id LIMIT ?", a...)
		if err != nil {
			return err
		}
		if err := ix.x.Bulk(ctx, ops(docs)); err != nil {
			return err
		}
		if len(docs) < ix.o.Batch {
			return nil
		}
		after = docs[len(docs)-1].RowID
		if err := ix.pause(ctx); err != nil {
			return err
		}
	}
}

// chatsPerProbe is how many chats one edit probe asks for, each a
// range of the (chat_id, edit_date) index.
const chatsPerProbe = 200

// repairEdits rewrites the rows of t edited at or after since (Unix
// seconds), chat by chat through the (chat_id, edit_date) index: there
// is none on edit_date alone. Only chats with messages are probed: for
// groups those with a msg_count, which the daemon raises in the
// transaction that stores each message (most groups have none).
//
// The versions' cursor (repairVersioned) finds the edits that change a
// message's content; these probes are the safety net for a content
// change with a newer edit date whose version row was not written, as
// when the daemon finds the superseded version already recorded (it
// refuses a duplicate) after a stale copy briefly put the older text
// back.
func (ix *Indexer) repairEdits(ctx context.Context, t *table, since int64) error {
	q := hint + "id FROM telegram_groups WHERE msg_count > 0"
	if t.scope == ScopePrivate {
		q = hint + "DISTINCT chat_id FROM telegram_private_messages"
	}
	rs, err := ix.db.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	var chats []int64
	for rs.Next() {
		var c int64
		if err := rs.Scan(&c); err != nil {
			rs.Close()
			return err
		}
		chats = append(chats, c)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	for len(chats) > 0 {
		n := min(len(chats), chatsPerProbe)
		in := make([]string, n)
		for i, c := range chats[:n] {
			// Ids read from the database itself, as numbers.
			in[i] = strconv.FormatInt(c, 10)
		}
		cond := "m.chat_id IN (" + strings.Join(in, ", ") + ") AND m.edit_date >= ?"
		if err := ix.repair(ctx, t, cond, since); err != nil {
			return err
		}
		chats = chats[n:]
	}
	return nil
}

// ahead names a table whose state is past the table's last row (by
// the catch-up's NextID, or the versions' cursor), "" when none is.
// Rows are never removed from these tables, so only a database put
// back to an earlier state does that.
func (ix *Indexer) ahead(ctx context.Context, st *State) (string, error) {
	for i := range tables {
		t := &tables[i]
		ts := st.table(t.scope)
		for _, c := range []struct {
			name string
			at   int64
		}{{t.name, ts.NextID}, {t.versions, ts.EditID}} {
			if c.at == 0 {
				continue
			}
			n, err := ix.maxID(ctx, c.name)
			if err != nil {
				return "", err
			}
			if c.at > n {
				return c.name, nil
			}
		}
	}
	return "", nil
}

// maxID is the highest id of a table (0 when empty).
func (ix *Indexer) maxID(ctx context.Context, name string) (int64, error) {
	var n int64
	err := ix.db.QueryRowContext(ctx, hint+"COALESCE(MAX(id), 0) FROM "+name).Scan(&n)
	return n, err
}

// repairVersioned rewrites the rows of t with a version recorded past
// ts.EditID, a batch of versions at a time in id order, and moves the
// cursor on.
func (ix *Indexer) repairVersioned(ctx context.Context, t *table, ts *TableState) error {
	for {
		rs, err := ix.db.QueryContext(ctx, hint+"id, "+t.versionOf+" FROM "+t.versions+
			" WHERE id > ? ORDER BY id LIMIT ?", ts.EditID, ix.o.Batch)
		if err != nil {
			return err
		}
		var last int64
		n := 0
		seen := map[int64]bool{}
		var in []string
		for rs.Next() {
			var id, row int64
			if err := rs.Scan(&id, &row); err != nil {
				rs.Close()
				return err
			}
			n++
			last = id
			if !seen[row] {
				seen[row] = true
				// Ids read from the database itself, as numbers.
				in = append(in, strconv.FormatInt(row, 10))
			}
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return err
		}
		if len(in) > 0 {
			docs, err := ix.query(ctx, t, "m.id IN ("+strings.Join(in, ", ")+")")
			if err != nil {
				return err
			}
			if err := ix.x.Bulk(ctx, ops(docs)); err != nil {
				return err
			}
		}
		if n > 0 {
			ts.EditID = last
		}
		if n < ix.o.Batch {
			return nil
		}
		if err := ix.pause(ctx); err != nil {
			return err
		}
	}
}

// repairRestored rewrites the rows of ts.Rechecked that are back. A
// recheck that finds a message gone marks it deleted; when a later copy
// of it arrives the daemon clears deleted_at again, but writes no
// version row and leaves edit_date alone, so when that event is lost
// neither the deleted rows' window nor the edits find it. The rows
// still deleted stay on the list; the others leave it. The first time
// (RecheckedSeeded false) the list is read from the table, through
// deleted_at's index: rows the daemon brought back before that are not
// found this way.
func (ix *Indexer) repairRestored(ctx context.Context, t *table, ts *TableState) error {
	if !ts.RecheckedSeeded {
		rs, err := ix.db.QueryContext(ctx, hint+"m.id FROM "+t.name+" m FORCE INDEX ("+
			t.deletedAt+") WHERE m.deleted_at IS NOT NULL AND m.text IS NOT NULL AND "+
			rechecked+" ORDER BY m.id")
		if err != nil {
			return err
		}
		var ids []int64
		for rs.Next() {
			var id int64
			if err := rs.Scan(&id); err != nil {
				rs.Close()
				return err
			}
			ids = append(ids, id)
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			if at, found := slices.BinarySearch(ts.Rechecked, id); !found {
				ts.Rechecked = slices.Insert(ts.Rechecked, at, id)
			}
		}
		ts.Rechecked = ts.Rechecked[max(len(ts.Rechecked)-recheckedMax, 0):]
		ts.RecheckedSeeded = true
	}
	// A batch at a time, each a primary key lookup well within the
	// statement time limit, with the usual pause between two.
	watched := slices.Clone(ts.Rechecked)
	var keep []int64
	for len(watched) > 0 {
		n := min(len(watched), ix.o.Batch)
		in := make([]string, n)
		for i, id := range watched[:n] {
			// Ids read from the database itself, as numbers.
			in[i] = strconv.FormatInt(id, 10)
		}
		watched = watched[n:]
		docs, err := ix.query(ctx, t, "m.id IN ("+strings.Join(in, ", ")+")")
		if err != nil {
			return err
		}
		var back []Doc
		for _, d := range docs {
			switch {
			case d.Deleted && d.Rechecked:
				keep = append(keep, d.RowID)
			case !d.Deleted:
				back = append(back, d)
			}
		}
		if err := ix.x.Bulk(ctx, ops(back)); err != nil {
			return err
		}
		if len(watched) > 0 {
			if err := ix.pause(ctx); err != nil {
				return err
			}
		}
	}
	slices.Sort(keep)
	ts.Rechecked = keep
	return nil
}
