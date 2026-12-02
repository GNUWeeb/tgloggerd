// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4/database"
)

// fakeDriver records the batches it is given and fails the one whose
// number is failAt (from 1) with err, as golang-migrate's MySQL driver
// wraps it.
type fakeDriver struct {
	database.Driver
	batches []string
	failAt  int
	err     error
}

func (f *fakeDriver) Run(r io.Reader) error {
	b, _ := io.ReadAll(r)
	f.batches = append(f.batches, string(b))
	if len(f.batches) == f.failAt {
		return database.Error{OrigErr: f.err, Err: "migration failed", Query: b}
	}
	return nil
}

var lockWait = &mysql.MySQLError{Number: errLockWaitTimeout, Message: "Lock wait timeout exceeded"}

func TestHeadDriverBatches(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string
	}{
		{"DO 0;", []string{"DO 0;"}},
		{"-- c\nALTER TABLE t ADD c INT;\n", []string{"-- c\nALTER TABLE t ADD c INT;\n"}},
		{"ALTER TABLE a ADD c INT;\nALTER TABLE b ADD c INT;\n",
			[]string{"ALTER TABLE a ADD c INT;", "\nALTER TABLE b ADD c INT;\n"}},
		{"SET foreign_key_checks = 0;\nALTER TABLE a ADD c INT;\nSET foreign_key_checks = 1;\n",
			[]string{"SET foreign_key_checks = 0;\nALTER TABLE a ADD c INT;", "\nSET foreign_key_checks = 1;\n"}},
		{"SET @x = 1; SET y = 2;", []string{"SET @x = 1; SET y = 2;"}},
		// Not session SETs: the head ends at the first one.
		{"SET GLOBAL x = 1; DO 0;", []string{"SET GLOBAL x = 1;", " DO 0;"}},
		{"SET PERSIST x = 1; DO 0;", []string{"SET PERSIST x = 1;", " DO 0;"}},
		{"SET @@global.x = 1; DO 0;", []string{"SET @@global.x = 1;", " DO 0;"}},
		// What sqlscan cannot split runs whole.
		{"/*!40101 SET x = 1 */; DO 0;", []string{"/*!40101 SET x = 1 */; DO 0;"}},
		{"", []string{""}},
		{"-- nothing\n", []string{"-- nothing\n"}},
	} {
		f := &fakeDriver{}
		if err := (headDriver{f}).Run(strings.NewReader(c.src)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(f.batches, c.want) {
			t.Errorf("%q: batches %q, want %q", c.src, f.batches, c.want)
		}
	}
}

func TestHeadDriverFailures(t *testing.T) {
	other := &mysql.MySQLError{Number: 1060, Message: "Duplicate column name"}
	for _, c := range []struct {
		src    string
		failAt int
		err    error
		retry  bool
	}{
		// The first statement timed out: nothing was changed.
		{"ALTER TABLE a ADD c INT;\nALTER TABLE b ADD c INT;", 1, lockWait, true},
		{"SET foreign_key_checks = 0;\nALTER TABLE a ADD c INT;\nSET foreign_key_checks = 1;", 1, lockWait, true},
		{"ALTER TABLE a ADD c INT;", 1, lockWait, true},
		// A later statement timed out: the first is in.
		{"ALTER TABLE a ADD c INT;\nALTER TABLE b ADD c INT;", 2, lockWait, false},
		// Another error.
		{"ALTER TABLE a ADD c INT;", 1, other, false},
		// A file run whole, after a statement that changes something.
		{"/*!40101 SET x = 1 */; ALTER TABLE a ADD c INT;", 1, lockWait, false},
	} {
		f := &fakeDriver{failAt: c.failAt, err: c.err}
		err := (headDriver{f}).Run(strings.NewReader(c.src))
		if err == nil {
			t.Fatalf("%q: no error", c.src)
		}
		if got := lockTimeoutInHead(err); got != c.retry {
			t.Errorf("%q failing at batch %d with %v: retry = %v", c.src, c.failAt, c.err, got)
		}
		var de database.Error
		if !errors.As(err, &de) || de.OrigErr != c.err {
			t.Errorf("%q: the driver's error is lost: %v", c.src, err)
		}
	}
	if lockTimeoutInHead(lockWait) || lockTimeoutInHead(nil) {
		t.Error("a lock wait timeout outside headDriver counts as one in a head")
	}
}

func TestSessionSet(t *testing.T) {
	for code, want := range map[string]bool{
		"SET foreign_key_checks = 0":          true,
		"set @x := 1":                         true,
		"SET SESSION lock_wait_timeout=5":     true,
		"SET @@session.sql_mode = ''":         true,
		"SET NAMES utf8mb4":                   true,
		"SET GLOBAL x = 1":                    false,
		"SET @@GLOBAL.x = 1":                  false,
		"SET PERSIST x = 1":                   false,
		"SET PERSIST_ONLY x = 1":              false,
		"SET PASSWORD FOR u = 'x'":            false,
		"SET DEFAULT ROLE r TO u":             false,
		"SET RESOURCE GROUP g":                false,
		"SETTINGS":                            false,
		"UPDATE t SET a = 1":                  false,
		"ALTER TABLE t ALTER c SET INVISIBLE": false,
	} {
		if got := sessionSet(code); got != want {
			t.Errorf("sessionSet(%q) = %v", code, got)
		}
	}
}
