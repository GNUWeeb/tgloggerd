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
