// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package server

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"tgloggerd/webapi/internal/mcp"
	"tgloggerd/webapi/internal/scope"
	"tgloggerd/webapi/internal/webdb"
)

// The MCP read record (decisions/2026-12-21-mcp-read-log.md): one
// web_mcp_reads row per tools/call. A call only queues its record; a
// writer of its own writes the queue in batches, so no answer waits for
// the web database, and a record that cannot be written is logged and
// lost without changing any answer.
//
// What may be lost: the records still queued when the process dies
// without a clean stop (at most mcpReadFlushEvery of them, plus a
// batch being written), and records dropped while the queue is full
// (mcpReadQueue calls ahead of the writer; a warning counts them). On
// SIGTERM the service flushes the queue after the last request has
// been answered.
//
// Records older than MCP_READ_LOG_DAYS days are deleted every
// mcpReadPruneEvery, mcpReadPruneBatch rows per statement; 0 keeps
// them all.

const (
	mcpReadQueue      = 4096
	mcpReadBatch      = 500
	mcpReadFlushEvery = time.Second
	mcpReadPruneEvery = time.Hour
	mcpReadPruneBatch = 10000
	// mcpReadWriteTimeout bounds one flush.
	mcpReadWriteTimeout = 30 * time.Second
)

// MCPReadLog queues and writes the read record. A nil *MCPReadLog
// records nothing.
type MCPReadLog struct {
	log  *slog.Logger
	app  *sql.DB
	days int
	q    chan webdb.MCPRead
	// mu makes one flush at a time, so the batches go out in order.
	mu      sync.Mutex
	dropped atomic.Int64
}

// NewMCPReadLog makes the record's writer, keeping records days days
// (0: for ever); Run starts it, Flush writes what is queued.
func NewMCPReadLog(log *slog.Logger, app *sql.DB, days int) *MCPReadLog {
	return &MCPReadLog{log: log, app: app, days: max(days, 0), q: make(chan webdb.MCPRead, mcpReadQueue)}
}

// add queues a record; it never blocks a call. A full queue drops it.
func (l *MCPReadLog) add(r webdb.MCPRead) {
	if l == nil {
		return
	}
	select {
	case l.q <- r:
	default:
		l.dropped.Add(1)
	}
}

// Run writes the queue every mcpReadFlushEvery and prunes old records
// every mcpReadPruneEvery (and once at start), until ctx ends. It does
// not flush at the end: the calls being answered while the server
// shuts down still queue records, which the caller flushes once the
// server has stopped.
func (l *MCPReadLog) Run(ctx context.Context) {
	flush := time.NewTicker(mcpReadFlushEvery)
	defer flush.Stop()
	prune := time.NewTicker(mcpReadPruneEvery)
	defer prune.Stop()
	l.prune(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			// A batch taken from the queue is written even when ctx
			// ends meanwhile, rather than lost.
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mcpReadWriteTimeout)
			if err := l.Flush(fctx); err != nil {
				l.log.Error("mcp read record", "err", err)
			}
			cancel()
		case <-prune.C:
			l.prune(ctx)
		}
	}
}

// Flush writes every queued record, in batches of mcpReadBatch. A
// batch that fails is lost, and the error returned after the rest are
// written.
func (l *MCPReadLog) Flush(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := l.dropped.Swap(0); n > 0 {
		l.log.Warn("mcp read record: queue full, records dropped", "dropped", n)
	}
	var first error
	for {
		batch := make([]webdb.MCPRead, 0, mcpReadBatch)
	fill:
		for len(batch) < mcpReadBatch {
			select {
			case r := <-l.q:
				batch = append(batch, r)
			default:
				break fill
			}
		}
		if len(batch) == 0 {
			return first
		}
		if err := webdb.InsertMCPReads(ctx, l.app, batch); err != nil {
			l.log.Warn("mcp read record: batch lost", "records", len(batch))
			if first == nil {
				first = err
			}
		}
	}
}

// prune deletes the records past the retention, a batch at a time.
func (l *MCPReadLog) prune(ctx context.Context) {
	if l.days == 0 {
		return
	}
	for ctx.Err() == nil {
		n, err := webdb.PruneMCPReads(ctx, l.app, l.days, mcpReadPruneBatch)
		if err != nil {
			if ctx.Err() == nil {
				l.log.Error("mcp read record: prune", "err", err)
			}
			return
		}
		if n < mcpReadPruneBatch {
			return
		}
	}
}

// The record's page size: mcpReadsPage by default, mcpReadsMax at
// most.
const (
	mcpReadsPage = 50
	mcpReadsMax  = 200
)

// mcpReadJSON is one record as the API gives it (McpRead). Items,
// Outcome, Error and DurationMS are nil for a record that names a
// chat the viewer may not see (HiddenChats counts those chats, left
// out of ChatIDs).
type mcpReadJSON struct {
	ID          uint64  `json:"id"`
	CalledAt    string  `json:"called_at"`
	OwnerID     *uint64 `json:"owner_id"`
	Client      string  `json:"client"`
	Tool        string  `json:"tool"`
	ChatIDs     []int64 `json:"chat_ids"`
	HiddenChats int     `json:"hidden_chats"`
	Items       *int    `json:"items"`
	Outcome     *string `json:"outcome"`
	Error       *bool   `json:"error"`
	DurationMS  *int64  `json:"duration_ms"`
}

// readJSON is record x as viewer sc may see it. A token's manager may
// not see every chat the token reads (an admin with hidden groups
// managing a member's token): a chat it may not see is left out and
// counted, and so is what the call got, since a count or an outcome
// next to a chat id tells whether the chat is there and how much of
// it the token reads (decisions/2026-11-22-mcp-scope-hidden-entries.md
// keeps such a chat from the token list in the same way).
func readJSON(sc scope.Scope, x webdb.MCPRead) mcpReadJSON {
	j := mcpReadJSON{ID: x.ID, CalledAt: x.CalledAt.Format(time.RFC3339), Client: x.Client,
		Tool: x.Tool, ChatIDs: []int64{}}
	if x.OwnerID != 0 {
		id := x.OwnerID
		j.OwnerID = &id
	}
	for _, c := range x.ChatIDs {
		if sc.SeesChat(c) {
			j.ChatIDs = append(j.ChatIDs, c)
		} else {
			j.HiddenChats++
		}
	}
	if j.HiddenChats == 0 {
		items, outcome, ms := x.Items, x.Outcome, x.Duration.Milliseconds()
		failed := outcome != string(mcp.OutcomeOK)
		j.Items, j.Outcome, j.Error, j.DurationMS = &items, &outcome, &failed, &ms
	}
	return j
}

// getMcpTokenReads answers GET /api/mcp/tokens/{id}/reads: the token's
// read record, newest first, for whoever manages the token (the tokens
// list's rule); any other token is 404 like an unknown one. before
// (a record id) pages back; next_before is the one to pass for the
// page after, null on the last.
func (s *Server) getMcpTokenReads(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	sc, v, ok := adminActor(w, r, scope.MCPTokens)
	if !ok {
		return
	}
	t, ok := s.managedToken(w, r, sc)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := mcpReadsPage
	if x := q.Get("limit"); x != "" {
		n, err := strconv.Atoi(x)
		if err != nil || n < 1 || n > mcpReadsMax {
			s.refuse(w, r, v, http.StatusBadRequest, "bad_request", "mcp.bad_reads_limit",
				"max", strconv.Itoa(mcpReadsMax))
			return
		}
		limit = n
	}
	var before uint64
	if x := q.Get("before"); x != "" {
		n, err := strconv.ParseUint(x, 10, 64)
		if err != nil || n == 0 {
			s.refuse(w, r, v, http.StatusBadRequest, "bad_request", "mcp.bad_reads_before")
			return
		}
		before = n
	}
	// One more than asked tells whether a page follows.
	rs, err := webdb.MCPReads(r.Context(), s.app, t.ID, before, limit+1)
	if err != nil {
		s.internalError(w, "mcp reads", err)
		return
	}
	var next *uint64
	if len(rs) > limit {
		rs = rs[:limit]
		next = &rs[limit-1].ID
	}
	out := make([]mcpReadJSON, 0, len(rs))
	for _, x := range rs {
		out = append(out, readJSON(sc, x))
	}
	writeJSON(w, http.StatusOK, map[string]any{"token_id": t.ID, "reads": out, "next_before": next})
}
