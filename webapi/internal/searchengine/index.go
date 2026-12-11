// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package searchengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The index: one document per message row that has text, group and
// private messages side by side, told apart by Scope. A document
// carries what the scope filter needs (scope, chat_id) and the few
// columns a search often adds to its text (sender, date, content type,
// deleted), so the engine can narrow its answer by them too; MySQL
// still applies every one of them to the rows it reads.
//
// Beside it, <name>-state holds one document, the indexer's progress
// (State), so a restart resumes the backfill where it stopped. The
// state names the index it describes by the index's uuid, which the
// engine gives every index it makes: a state left from an earlier index
// of the same name (one deleted and made again, or lost with the
// engine's data while its -state index survived) describes documents
// the index does not hold, so it is not trusted, and the indexer starts
// the backfill again.

// The scopes of a document.
const (
	ScopeGroup   = "group"
	ScopePrivate = "private"
)

// mappingVersion is the index layout's version, in the mapping's
// _meta. An index made with another one is not used: delete it (and its
// -state index) and the indexer rebuilds it (webapi/README, "Search
// engine"). Version 2 splits words at punctuation (indexSettings).
const mappingVersion = 2

// maxResultWindow lets a search page as deep as the MySQL search may
// (logdb.MaxOffset plus a page).
const maxResultWindow = 501000

// Doc is the document of one message row.
type Doc struct {
	Scope     string `json:"scope"`
	RowID     int64  `json:"row_id"`
	ChatID    int64  `json:"chat_id"`
	MessageID int64  `json:"message_id"`
	// SenderID is the sending user: sender_user_id of a group message,
	// sender_id of a private one; absent when there is none.
	SenderID    *int64 `json:"sender_id,omitempty"`
	Date        int64  `json:"date"`
	EditDate    int64  `json:"edit_date"`
	Deleted     bool   `json:"deleted"`
	ContentType string `json:"content_type"`
	Outgoing    bool   `json:"outgoing"`
	Text        string `json:"text"`
	// Rechecked: deleted because a recheck against Telegram found the
	// message gone (meta.deleted_on_recheck), so it may come back. The
	// indexer's, not in the document.
	Rechecked bool `json:"-"`
}

// DocID is the document id of a row: the scope's letter and the row
// id, so writing the same row again replaces its document.
func DocID(scope string, rowID int64) string {
	if scope == ScopePrivate {
		return "p-" + strconv.FormatInt(rowID, 10)
	}
	return "g-" + strconv.FormatInt(rowID, 10)
}

// parseDocID is DocID's inverse.
func parseDocID(id string) (scope string, rowID int64, ok bool) {
	p, n, found := strings.Cut(id, "-")
	if !found {
		return "", 0, false
	}
	row, err := strconv.ParseInt(n, 10, 64)
	if err != nil || row <= 0 {
		return "", 0, false
	}
	switch p {
	case "g":
		return ScopeGroup, row, true
	case "p":
		return ScopePrivate, row, true
	}
	return "", 0, false
}

// indexSettings is the messages index's settings and mapping. Text is
// split on Unicode word boundaries, lowercased and folded to ASCII, so
// "Kernel", "kernel" and an accented "kernel" match; nothing
// language-specific, as the archive mixes languages.
//
// Unicode word boundaries keep "git.kernel.org" or "a_b" one word,
// where MySQL's full-text parser splits at every character that is no
// letter or digit, so "kernel" found far fewer rows than on MySQL. The
// words are therefore also split at such characters when indexed
// (word_delimiter_graph), keeping the whole word beside its parts:
// "git.kernel.org" is indexed as itself and as git, kernel and org at
// the positions they take, so "kernel" finds it, and so does
// "kernel.org", which a search splits the same way (the whole word or
// its parts next to each other). Case changes, digits and a trailing
// 's are not split at: MySQL does not either. The index-time graph is
// flattened, as an index cannot store one; a search keeps its graph,
// so a phrase of a split word stays exact.
func indexSettings() map[string]any {
	return textIndexSettings(mappingVersion, map[string]any{
		"scope":        map[string]any{"type": "keyword"},
		"row_id":       map[string]any{"type": "long"},
		"chat_id":      map[string]any{"type": "long"},
		"message_id":   map[string]any{"type": "long"},
		"sender_id":    map[string]any{"type": "long"},
		"date":         map[string]any{"type": "long"},
		"edit_date":    map[string]any{"type": "long"},
		"deleted":      map[string]any{"type": "boolean"},
		"content_type": map[string]any{"type": "keyword"},
		"outgoing":     map[string]any{"type": "boolean"},
		"text": map[string]any{"type": "text", "analyzer": "message_text",
			"search_analyzer": "message_search"},
	})
}

// textIndexSettings are the settings of an index with these document
// fields, a text among them, and its layout version: one shard, no
// replica, the messages' analyzers.
func textIndexSettings(version int, props map[string]any) map[string]any {
	return map[string]any{
		"settings": map[string]any{
			"number_of_shards":   1,
			"number_of_replicas": 0,
			"max_result_window":  maxResultWindow,
			"analysis": map[string]any{
				"filter": map[string]any{
					"word_parts": map[string]any{
						"type":                    "word_delimiter_graph",
						"preserve_original":       true,
						"split_on_case_change":    false,
						"split_on_numerics":       false,
						"stem_english_possessive": false,
					},
				},
				"analyzer": map[string]any{
					"message_text": map[string]any{
						"type":      "custom",
						"tokenizer": "standard",
						"filter": []string{"word_parts", "flatten_graph", "lowercase",
							"asciifolding"},
					},
					"message_search": map[string]any{
						"type":      "custom",
						"tokenizer": "standard",
						"filter":    []string{"word_parts", "lowercase", "asciifolding"},
					},
				},
			},
		},
		"mappings": map[string]any{
			"dynamic":    "strict",
			"_meta":      map[string]any{"version": version},
			"properties": props,
		},
	}
}

// Index is an index of one name, and its state: the messages index,
// or a profile index (ProfileIndex, profiles.go).
type Index struct {
	c    *Client
	name string
	kind string // "" for the messages, else a Profile* kind
}

// layout is the index's settings and their version.
func (x *Index) layout() (map[string]any, int) {
	if x.kind != "" {
		return profileSettings(), profileVersion
	}
	return indexSettings(), mappingVersion
}

var indexName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,200}$`)

// Index is the index of this name: lowercase letters, digits, '_', '.'
// and '-', not starting with a symbol.
func (c *Client) Index(name string) (*Index, error) {
	if !indexName.MatchString(name) || strings.HasSuffix(name, "-state") {
		return nil, fmt.Errorf("%q is not a usable index name", name)
	}
	return &Index{c: c, name: name}, nil
}

// Name is the index's name.
func (x *Index) Name() string { return x.name }

func (x *Index) stateName() string { return x.name + "-state" }

// Ensure creates the index and its state index when they are missing,
// and refuses an index made with another layout.
func (x *Index) Ensure(ctx context.Context) error {
	_, err := x.open(ctx)
	return err
}

// indexInfo is what the engine says of an index: its uuid, new
// whenever an index of the name is made, and its layout version (0 for
// an index without one).
type indexInfo struct {
	UUID    string
	Version int
}

// info reads the index's uuid and layout version. A missing index is an
// error IsNotFound tells.
func (x *Index) info(ctx context.Context) (indexInfo, error) {
	var m map[string]struct {
		Mappings struct {
			Meta struct {
				Version int `json:"version"`
			} `json:"_meta"`
		} `json:"mappings"`
		Settings struct {
			Index struct {
				UUID string `json:"uuid"`
			} `json:"index"`
		} `json:"settings"`
	}
	err := x.c.do(ctx, http.MethodGet, "/"+seg(x.name)+
		"?filter_path=*.mappings._meta.version,*.settings.index.uuid", nil, &m)
	if err != nil {
		return indexInfo{}, err
	}
	in, ok := m[x.name]
	if !ok || in.Settings.Index.UUID == "" {
		return indexInfo{}, fmt.Errorf("search engine: no uuid of index %s in its answer", x.name)
	}
	return indexInfo{UUID: in.Settings.Index.UUID, Version: in.Mappings.Meta.Version}, nil
}

// describes is whether a state naming the index uuid describes the
// index there is: it exists, has this layout and that uuid. A missing
// index is no error.
func (x *Index) describes(ctx context.Context, uuid string) (bool, error) {
	in, err := x.info(ctx)
	if IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, version := x.layout()
	return uuid != "" && in.UUID == uuid && in.Version == version, nil
}

// open is Ensure, returning the index's uuid.
//
// An index of the name without a layout version is not one the service
// made: the engine made it by itself when a write named the index while
// it was missing (its automatic index creation), with a mapping guessed
// from the documents, so it is deleted and made again. Whenever the
// index is made, its state is removed first: a state left from an
// earlier index of the name would claim documents the new one does not
// hold, and without a state the indexer backfills it.
func (x *Index) open(ctx context.Context) (string, error) {
	settings, version := x.layout()
	in, err := x.info(ctx)
	remake := false
	switch {
	case IsNotFound(err):
		remake = true
	case err != nil:
		return "", err
	case in.Version == 0:
		remake = true
	case in.Version != version:
		return "", fmt.Errorf("index %s has layout version %d, not %d: delete it and %s "+
			"to have it rebuilt", x.name, in.Version, version, x.stateName())
	}
	err = x.c.do(ctx, http.MethodHead, "/"+seg(x.stateName()), nil, nil)
	if IsNotFound(err) {
		err = x.create(ctx, x.stateName(), map[string]any{
			"settings": map[string]any{"number_of_shards": 1, "number_of_replicas": 0},
			"mappings": map[string]any{"dynamic": false},
		})
	}
	if err != nil {
		return "", err
	}
	if !remake {
		return in.UUID, nil
	}
	// The state goes before the index is made, so a failure in between
	// leaves no index beside an old state.
	err = x.c.do(ctx, http.MethodDelete, "/"+seg(x.stateName())+"/_doc/"+stateID, nil, nil)
	if err != nil && !IsNotFound(err) {
		return "", err
	}
	if in.UUID != "" {
		// The engine's own index, made by a write.
		err = x.c.do(ctx, http.MethodDelete, "/"+seg(x.name), nil, nil)
		if err != nil && !IsNotFound(err) {
			return "", err
		}
	}
	if err := x.create(ctx, x.name, settings); err != nil {
		return "", err
	}
	in, err = x.info(ctx)
	return in.UUID, err
}

func (x *Index) create(ctx context.Context, name string, body any) error {
	err := x.c.do(ctx, http.MethodPut, "/"+seg(name), body, nil)
	var e *Error
	if errors.As(err, &e) && e.Type == "resource_already_exists_exception" {
		// Another instance made it first.
		return nil
	}
	return err
}

// Drop deletes the index and its state, for tests.
func (x *Index) Drop(ctx context.Context) error {
	for _, n := range []string{x.name, x.stateName()} {
		if err := x.c.do(ctx, http.MethodDelete, "/"+seg(n), nil, nil); err != nil && !IsNotFound(err) {
			return err
		}
	}
	return nil
}

// Refresh makes what was written searchable now instead of within the
// index's refresh interval (a second), for tests.
func (x *Index) Refresh(ctx context.Context) error {
	return x.c.do(ctx, http.MethodPost, "/"+seg(x.name)+"/_refresh", nil, nil)
}

// Op is one write of a bulk: index Doc (or, in a profile index,
// Profile) under ID, or delete ID.
type Op struct {
	ID      string
	Doc     *Doc // nil and no Profile: delete
	Profile *ProfileDoc
	Delete  bool
}

// bulkItem is one write's result in a bulk answer.
type bulkItem struct {
	Status int             `json:"status"`
	Error  json.RawMessage `json:"error"`
}

// Bulk applies the writes in one request. Every write is idempotent
// (index replaces, delete of a missing document is fine), so a bulk
// that failed in part is simply sent again.
func (x *Index) Bulk(ctx context.Context, ops []Op) error {
	if len(ops) == 0 {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, op := range ops {
		meta := map[string]any{"_index": x.name, "_id": op.ID}
		var doc any = op.Doc
		if op.Profile != nil {
			doc = op.Profile
		}
		if op.Delete || (op.Doc == nil && op.Profile == nil) {
			if err := enc.Encode(map[string]any{"delete": meta}); err != nil {
				return err
			}
			continue
		}
		if err := enc.Encode(map[string]any{"index": meta}); err != nil {
			return err
		}
		if err := enc.Encode(doc); err != nil {
			return err
		}
	}
	var ans struct {
		Errors bool                  `json:"errors"`
		Items  []map[string]bulkItem `json:"items"`
	}
	if err := x.c.do(ctx, http.MethodPost, "/_bulk", buf.Bytes(), &ans); err != nil {
		return err
	}
	if !ans.Errors {
		return nil
	}
	for _, it := range ans.Items {
		for action, r := range it {
			if r.Status/100 == 2 {
				continue
			}
			e := &Error{Status: r.Status}
			var detail struct {
				Type   string `json:"type"`
				Reason string `json:"reason"`
			}
			if len(r.Error) > 0 && json.Unmarshal(r.Error, &detail) == nil {
				e.Type, e.Reason = detail.Type, detail.Reason
			}
			if action == "delete" && r.Status == http.StatusNotFound && e.Type == "" {
				// A document that is not there: deleted all the same.
				// A missing index is an error (index_not_found_exception).
				continue
			}
			return fmt.Errorf("search engine: bulk %s: %w", action, e)
		}
	}
	return nil
}

// TableState is the indexer's progress through one message table.
type TableState struct {
	// NextID: rows with an id above it are still to be read by the
	// catch-up pass (the backfill, then the reconcile's new rows).
	NextID int64 `json:"next_id"`
	// Done: the catch-up pass reached the table's end at least once,
	// so every row up to NextID is in the index.
	Done bool `json:"done"`
	// EditID is the last row of the table's versions (its _edits
	// table) whose message the reconcile has read again.
	EditID int64 `json:"edit_id"`
	// Rechecked are the rows, in id order, whose documents say deleted
	// because a recheck found the message gone: such a message can come
	// back, and the daemon then clears deleted_at without a version row
	// or a newer edit date, so nothing else would bring the reconcile
	// to it when its event is lost (Indexer.repairRestored).
	Rechecked []int64 `json:"rechecked,omitempty"`
	// RecheckedSeeded: Rechecked has been read from the table once; a
	// state from before the list existed has not.
	RecheckedSeeded bool `json:"rechecked_seeded,omitempty"`
}

// empty is whether t records no progress.
func (t TableState) empty() bool {
	return t.NextID == 0 && !t.Done && t.EditID == 0 && len(t.Rechecked) == 0 && !t.RecheckedSeeded
}

// State is the indexer's progress, the state index's one document.
type State struct {
	Group   TableState `json:"group"`
	Private TableState `json:"private"`
	// SyncedAt is when the index was last known to be in step with
	// MySQL (Unix seconds): the event stream delivering, or a
	// reconcile finishing. Searches fall back to MySQL when it is too
	// old (Engine.MaxLag).
	SyncedAt int64 `json:"synced_at"`
	// ReconciledAt is when the last reconcile started (Unix seconds);
	// the next one looks for edits and deletions since then.
	ReconciledAt int64 `json:"reconciled_at"`
	// IndexUUID is the uuid of the index this state describes (info);
	// searches trust the state only while the index has it.
	IndexUUID string `json:"index_uuid,omitempty"`
	// RepairDue: the index may lack what the event stream missed (the
	// service started, a resync, dropped events, a failed reconcile)
	// until a reconcile succeeds. Searches do not use it meanwhile.
	RepairDue bool `json:"repair_due,omitempty"`
	// Seq is the seq of the daemon's event stream up to which the
	// indexer has written the rows of the events it took. The service
	// resumes the stream after it when it starts (ResumeSeq), so the
	// events published while it was down are replayed: some changes
	// (a sender rewritten on a re-ingest) reach the index by their
	// event only, no reconcile finds them.
	Seq uint64 `json:"seq,omitempty"`
}

// fresh is whether s records no progress: a new index's state.
func (s State) fresh() bool {
	return s.Group.empty() && s.Private.empty() && s.SyncedAt == 0 && s.ReconciledAt == 0
}

// table is the state of one scope's table.
func (s *State) table(scope string) *TableState {
	if scope == ScopePrivate {
		return &s.Private
	}
	return &s.Group
}

const stateID = "state"

// ResumeSeq is where the service's first connection to the daemon's
// event stream resumes (live.Hub.RunFrom): the seq the indexer of x
// had written the events up to (State.Seq). It is 0 (from now) when
// there is none, or when the state cannot be read within a few
// seconds; the indexer's reconcile then repairs what it can.
func ResumeSeq(ctx context.Context, x *Index) uint64 {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := x.LoadState(ctx)
	if err != nil {
		return 0
	}
	return st.Seq
}

// LoadState reads the indexer's state; a missing one is the zero State
// (nothing indexed yet).
func (x *Index) LoadState(ctx context.Context) (State, error) {
	var s State
	err := x.loadState(ctx, &s)
	return s, err
}

// SaveState writes the indexer's state.
func (x *Index) SaveState(ctx context.Context, s State) error {
	return x.saveState(ctx, s)
}

// loadState reads the state document into v, which stays as it is
// when there is none.
func (x *Index) loadState(ctx context.Context, v any) error {
	var d struct {
		Found  bool            `json:"found"`
		Source json.RawMessage `json:"_source"`
	}
	err := x.c.do(ctx, http.MethodGet, "/"+seg(x.stateName())+"/_doc/"+stateID, nil, &d)
	if IsNotFound(err) || (err == nil && !d.Found) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(d.Source, v)
}

func (x *Index) saveState(ctx context.Context, v any) error {
	return x.c.do(ctx, http.MethodPut, "/"+seg(x.stateName())+"/_doc/"+stateID, v, nil)
}
