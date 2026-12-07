// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4/database"

	"tgloggerd/webapi/internal/sqlscan"
)

// errLockWaitTimeout is MySQL's ER_LOCK_WAIT_TIMEOUT, for a metadata
// lock (lock_wait_timeout) and a row lock (innodb_lock_wait_timeout)
// alike.
const errLockWaitTimeout = 1205

// headFailed is a migration's failure that left nothing behind: the
// statement that failed is the file's first one, after at most some
// SETs of session variables, so the file changed nothing and running it
// again from the start is safe.
type headFailed struct{ err error }

func (e *headFailed) Error() string { return e.err.Error() }
func (e *headFailed) Unwrap() error { return e.err }

// headDriver runs each migration file as golang-migrate's MySQL driver
// does, as multi-statement batches on its one connection, but in two:
// the head, the file's first statement with the session SETs before it,
// and then the rest. MySQL stops a batch at its first failing
// statement, so a failure of the head is known to have changed nothing:
// a single DDL statement is atomic, a single data statement in
// autocommit is rolled back, and session variables are no change to the
// schema. Such a failure comes back as a *headFailed, and a lock wait
// timeout there is safe to retry (see up). A failure in the rest leaves
// the file partly applied, as before.
//
// A file sqlscan cannot split for certain runs whole, as one batch, and
// never counts as a head failure.
type headDriver struct {
	database.Driver
}

func (d headDriver) Run(migration io.Reader) error {
	body, err := io.ReadAll(migration)
	if err != nil {
		return err
	}
	st, err := sqlscan.Split(string(body))
	if err != nil || len(st) == 0 {
		return d.Driver.Run(bytes.NewReader(body))
	}
	k := 0
	for k < len(st)-1 && sessionSet(st[k].Code) {
		k++
	}
	if k == len(st)-1 {
		// Nothing after the head: the file runs whole, as before.
		if err := d.Driver.Run(bytes.NewReader(body)); err != nil {
			return &headFailed{err}
		}
		return nil
	}
	head := st[k].End
	if err := d.Driver.Run(bytes.NewReader(body[:head])); err != nil {
		return &headFailed{err}
	}
	return d.Driver.Run(bytes.NewReader(body[head:]))
}

// sessionSet is whether a statement only sets variables of the session
// (SET foreign_key_checks = 0, SET @x = 1). Anything that may reach
// beyond the session, or that names something that does, is not.
var (
	setStatement = regexp.MustCompile(`^SET\s`)
	notSession   = regexp.MustCompile(`\b(GLOBAL|PERSIST|PERSIST_ONLY|PASSWORD|ROLE|RESOURCE)\b`)
)

func sessionSet(code string) bool {
	c := strings.ToUpper(code)
	return setStatement.MatchString(c) && !notSession.MatchString(c)
}

// lockTimeoutInHead is whether err is a lock wait timeout of a file's
// head (headDriver), which changed nothing.
func lockTimeoutInHead(err error) bool {
	var hf *headFailed
	if !errors.As(err, &hf) {
		return false
	}
	inner := hf.err
	// golang-migrate's database.Error carries the server's error but
	// does not unwrap to it.
	var de database.Error
	if errors.As(inner, &de) {
		inner = de.OrigErr
	}
	var me *mysql.MySQLError
	return errors.As(inner, &me) && me.Number == errLockWaitTimeout
}
