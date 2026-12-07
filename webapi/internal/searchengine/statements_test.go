// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package searchengine

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"tgloggerd/webapi/internal/live"
	"tgloggerd/webapi/internal/testdb"
)

// recorder is a connector recording every statement sent through it.
type recorder struct {
	driver.Connector
	mu   sync.Mutex
	sent []string
}

func (r *recorder) note(q string) {
	r.mu.Lock()
	r.sent = append(r.sent, q)
	r.mu.Unlock()
}

func (r *recorder) Connect(ctx context.Context) (driver.Conn, error) {
	c, err := r.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &recConn{Conn: c, r: r}, nil
}

type recConn struct {
	driver.Conn
	r *recorder
}

func (c *recConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.r.note(q)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c *recConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.r.note(q)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func (c *recConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	c.r.note(q)
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
}

// Every statement an indexer sends is bounded by MAX_EXECUTION_TIME, so
// a slow one gives up instead of holding the indexers' connection.
func TestIndexerStatementsBounded(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample")
	cfg, err := mysql.ParseDSN(db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{Connector: conn}
	pool := sql.OpenDB(rec)
	t.Cleanup(func() { pool.Close() })
	ctx := context.Background()
	o := IndexerOptions{Log: quiet, Pause: time.Millisecond}

	x := testIndex(t)
	ix := NewIndexer(pool, x, nil, o)
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	ix.event(live.Event{Kind: live.KindMessageNew, ChatID: -1001000000001, MessageID: 410003 << 20})
	ix.flush(ctx)
	for _, kind := range []string{ProfileUsers, ProfileGroups} {
		px, err := NewProfileIndexer(pool, testProfileIndex(t, kind), nil, o)
		if err != nil {
			t.Fatal(err)
		}
		if err := px.Pass(ctx); err != nil {
			t.Fatal(err)
		}
		px.pending[9299000001] = struct{}{}
		px.flush(ctx)
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.sent) == 0 {
		t.Fatal("no statement recorded")
	}
	for _, q := range rec.sent {
		if !strings.HasPrefix(q, hint) {
			t.Errorf("a statement without a time limit: %s", q)
		}
	}
}

// The reconcile's edit date probes ask only for chats with messages:
// the groups without any (most of them) are not probed at all.
func TestIndexerEditProbes(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample")
	// 400 groups without messages beside the sample's.
	if _, err := db.Exec("INSERT INTO telegram_groups (id, type, title) " +
		"WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 400) " +
		"SELECT -1003000000000 - i, 'supergroup', CONCAT('empty ', i) FROM n"); err != nil {
		t.Fatal(err)
	}
	cfg, err := mysql.ParseDSN(db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{Connector: conn}
	pool := sql.OpenDB(rec)
	t.Cleanup(func() { pool.Close() })
	ctx := context.Background()
	ix := NewIndexer(pool, testIndex(t), nil, IndexerOptions{Log: quiet, Pause: time.Millisecond})
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	// Edited without an event or a version row: the probe finds it.
	if _, err := db.Exec("UPDATE telegram_group_messages SET text = 'edited quietly', "+
		"edit_date = ? WHERE id = 2", time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	rec.sent = nil
	rec.mu.Unlock()
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if d, _ := getDoc(t, ix.x, "g-2"); d.Text != "edited quietly" {
		t.Errorf("g-2 not repaired: %+v", d)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	// A statement with values is sent twice, tried and then prepared.
	probes := map[string]bool{}
	for _, q := range rec.sent {
		if strings.Contains(q, "m.edit_date >= ?") {
			probes[q] = true
			if strings.Contains(q, "-10030000") {
				t.Errorf("a probe asks for a group without messages: %.200s", q)
			}
		}
	}
	// One per table: the sample's few chats with messages.
	if len(probes) != 2 {
		t.Errorf("%d edit date probes, want 2", len(probes))
	}
}

// More rows deleted on a recheck than a statement should name at once:
// the reconcile watches every one of them (well past the old bound of
// 1000) and reads them back a batch at a time, so each brought back is
// written again when its event was lost.
func TestIndexerReconcileManyRestored(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample")
	cfg, err := mysql.ParseDSN(db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{Connector: conn}
	pool := sql.OpenDB(rec)
	t.Cleanup(func() { pool.Close() })
	ctx := context.Background()
	const rows, batch = 1200, 500
	// Rows 5000 - 6199, each marked deleted by a recheck.
	exec(t, db, "INSERT INTO telegram_group_messages (id, chat_id, message_id, "+
		"sender_user_id, date, content_type, text, deleted_at, meta) "+
		"WITH d (n) AS (VALUES ROW(0), ROW(1), ROW(2), ROW(3), ROW(4), ROW(5), ROW(6), "+
		"ROW(7), ROW(8), ROW(9)), s (n) AS (SELECT a.n * 1000 + b.n * 100 + c.n * 10 + e.n "+
		"FROM d a, d b, d c, d e WHERE a.n < 2) "+
		"SELECT 5000 + n, -1001000000001, (600000 + n) << 20, 9299000001, 1794931200 - n, "+
		"'text', CONCAT('gone for a while ', n), NOW(), "+
		"JSON_OBJECT('deleted_on_recheck', CAST('true' AS JSON)) FROM s WHERE n < ?", rows)

	x := testIndex(t)
	ix := NewIndexer(pool, x, nil, IndexerOptions{Log: quiet, Pause: time.Millisecond,
		Batch: batch})
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(ix.st.Group.Rechecked); n != rows {
		t.Fatalf("%d rows watched, want %d", n, rows)
	}
	// All back (as the daemon undoes a recheck's deletion), no event.
	exec(t, db, "UPDATE telegram_group_messages SET deleted_at = NULL, "+
		"meta = NULLIF(JSON_REMOVE(meta, '$.deleted_on_recheck'), JSON_OBJECT()) "+
		"WHERE id >= 5000")
	rec.mu.Lock()
	rec.sent = nil
	rec.mu.Unlock()
	if err := ix.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := x.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, x, map[string]any{"bool": map[string]any{"filter": []any{
		map[string]any{"term": map[string]any{"scope": ScopeGroup}},
		map[string]any{"term": map[string]any{"deleted": true}},
		map[string]any{"range": map[string]any{"message_id": map[string]any{
			"gte": int64(600000) << 20}}}}}}); n != 0 {
		t.Errorf("%d rows still deleted in the index", n)
	}
	if n := len(ix.st.Group.Rechecked); n != 0 {
		t.Errorf("%d rows still watched", n)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	reads := 0
	for _, q := range rec.sent {
		if i := strings.Index(q, "m.id IN ("); i >= 0 {
			reads++
			if n := strings.Count(q[i:], ",") + 1; n > batch {
				t.Errorf("one read names %d rows, more than a batch", n)
			}
		}
	}
	if reads < (rows+batch-1)/batch {
		t.Errorf("%d reads by id", reads)
	}
}
