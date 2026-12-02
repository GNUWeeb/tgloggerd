// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

// Command dbmigrate applies the SQL migrations (migrations/,
// web/migrations/) to MySQL with the golang-migrate library, as run.sh
// did with the migrate CLI, but reads the connection from the
// environment instead of a database URL on its command line, where any
// local account could read the password:
//
//	DBMIGRATE_USER=... DBMIGRATE_PASSWORD=... DBMIGRATE_HOST=... \
//	DBMIGRATE_PORT=... DBMIGRATE_DB=... [DBMIGRATE_QUERY=...] \
//	dbmigrate -path DIR up | force V | version | check
//
// It keeps the CLI's behaviour (v4.18.1, the mysql database driver and
// the file source): the same version table (schema_migrations, or the
// one DBMIGRATE_QUERY names with x-migrations-table), the same lock,
// the same refusal of a dirty database, and the same messages on
// stderr, so it takes over databases the CLI migrated. Messages name
// the server and database, never the account's password.
//
// Beyond the CLI:
//
//   - check reports, without changing anything, whether up could run:
//     not when the version is dirty, has no file in DIR (the database is
//     newer than the files), or another migration holds the lock. It
//     exits 3 then, and lists the versions up would apply otherwise.
//   - up runs each file's first statement on its own (headDriver), and
//     when that statement fails on a lock wait timeout, which leaves
//     nothing behind, it puts the version back and tries the file again
//     a few times before it gives up.
//   - SIGTERM stops it as SIGINT does: after the running migration.
package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source"
	"github.com/golang-migrate/migrate/v4/source/file"
)

// The CLI's defaults for its -prefetch and -lock-timeout flags.
const (
	prefetch    = 10
	lockTimeout = 15 * time.Second
)

// How up retries a file whose first statement timed out waiting for a
// lock: lockAttempts runs in all, lockPause apart. Each run waits up to
// the session's lock_wait_timeout, so with a timeout of a few seconds
// the table is free for other sessions most of the time.
var (
	lockAttempts = 10
	lockPause    = 5 * time.Second
)

// exitRepair is check's status when up cannot run until the database
// is repaired by hand (migrations/README, "Recovery").
const exitRepair = 3

const usage = `usage: dbmigrate -path DIR up | force V | version | check
The connection comes from DBMIGRATE_USER, DBMIGRATE_PASSWORD,
DBMIGRATE_HOST, DBMIGRATE_PORT, DBMIGRATE_DB and DBMIGRATE_QUERY.`

// errRepair marks a state check refuses (exit status exitRepair).
var errRepair = errors.New("needs repair")

// errLockHeld is check's message for the migration lock held.
const errLockHeld = "can't acquire lock: another migration holds the lock " +
	"(it may still be running after its client was stopped)"

// logger prints golang-migrate's progress like the CLI without
// -verbose: as it is, on stderr.
type logger struct{ w io.Writer }

func (l logger) Printf(format string, v ...any) { fmt.Fprintf(l.w, format, v...) }
func (l logger) Verbose() bool                  { return false }

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stderr))
}

func run(args []string, getenv func(string) string, stderr io.Writer) int {
	cmd, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		if errors.Is(err, errUsage) {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		return 1
	}
	c, err := connFromEnv(getenv)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	r, err := open(cmd.path, c)
	if err != nil {
		// Opening takes the lock for a moment, to create the version
		// table if it is missing: a migration holding it fails every
		// command, and is one of the states check reports.
		if cmd.name == "check" && errors.Is(err, database.ErrLocked) {
			fmt.Fprintln(stderr, "error:", errLockHeld)
			return exitRepair
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	defer func() {
		if serr, derr := r.m.Close(); serr != nil || derr != nil {
			fmt.Fprintln(stderr, errors.Join(serr, derr))
		}
	}()
	m := r.m
	m.Log = logger{stderr}
	m.PrefetchMigrations = prefetch
	m.LockTimeout = lockTimeout

	// As the CLI on Ctrl+C, and on a stop (SIGTERM) as well: finish
	// the running migration, then stop. A migration cut short leaves
	// its version dirty, though MySQL usually runs it to its end.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	go func() {
		if _, ok := <-signals; ok {
			fmt.Fprintln(stderr, "Stopping after this running migration ...")
			r.stopping.Store(true)
			close(r.stop)
			m.GracefulStop <- true
		}
	}()

	if err := execute(r, cmd, stderr); err != nil {
		if errors.Is(err, errRepair) {
			return exitRepair
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

// runner is an open migrations directory and database.
type runner struct {
	m   *migrate.Migrate
	src source.Driver
	db  *sql.DB
	c   *conn

	stopping atomic.Bool   // a stop was asked for
	stop     chan struct{} // closed then
}

// open connects to the database and reads the migrations directory.
func open(path string, c *conn) (*runner, error) {
	connector, err := mysql.NewConnector(c.driverConfig())
	if err != nil {
		return nil, fmt.Errorf("mysql at %s: %w", c.where(), err)
	}
	db := sql.OpenDB(connector)
	drv, err := migratemysql.WithInstance(db, c.migrateConfig())
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("mysql at %s: %w", c.where(), err)
	}
	src, err := (&file.File{}).Open("file://" + path)
	if err != nil {
		drv.Close()
		return nil, err
	}
	m, err := migrate.NewWithInstance("file", src, "mysql", headDriver{drv})
	if err != nil {
		src.Close()
		drv.Close()
		return nil, err
	}
	return &runner{m: m, src: src, db: db, c: c, stop: make(chan struct{})}, nil
}

// execute runs the command as the CLI's upCmd, forceCmd and versionCmd
// do, and check.
func execute(r *runner, cmd *command, stderr io.Writer) error {
	m := r.m
	switch cmd.name {
	case "up":
		if err := r.up(stderr); err != nil {
			if !errors.Is(err, migrate.ErrNoChange) {
				return err
			}
			fmt.Fprintln(stderr, err)
		}
	case "force":
		return m.Force(cmd.version)
	case "check":
		return r.check(stderr)
	case "version":
		v, dirty, err := m.Version()
		if err != nil {
			return err
		}
		if dirty {
			fmt.Fprintf(stderr, "%v (dirty)\n", v)
		} else {
			fmt.Fprintln(stderr, v)
		}
	}
	return nil
}

// up applies the migrations as Migrate.Up, and retries a file whose
// first statement timed out waiting for a lock (lockTimeoutInHead): Up
// left its version dirty, but the file changed nothing, so the version
// goes back to the one before it and Up runs again, at most
// lockAttempts times in all. Any other failure, and a stop, end it.
func (r *runner) up(stderr io.Writer) error {
	for attempt := 1; ; attempt++ {
		err := r.m.Up()
		if err == nil || !lockTimeoutInHead(err) || attempt >= lockAttempts ||
			r.stopping.Load() {
			return err
		}
		v, dirty, verr := r.m.Version()
		if verr != nil || !dirty {
			return err
		}
		prev := -1
		if p, perr := r.src.Prev(v); perr == nil {
			prev = int(p)
		} else if !errors.Is(perr, os.ErrNotExist) {
			return err
		}
		back := "no version"
		if prev >= 0 {
			back = "version " + strconv.Itoa(prev)
		}
		fmt.Fprintf(stderr, "migration %d timed out waiting for a lock before it changed anything; "+
			"back to %s, trying again in %s (attempt %d of %d)\n",
			v, back, lockPause, attempt+1, lockAttempts)
		if ferr := r.m.Force(prev); ferr != nil {
			return errors.Join(err, ferr)
		}
		select {
		case <-time.After(lockPause):
		case <-r.stop:
			return nil
		}
	}
}

// check reports whether up could run, as the runbook's first step
// (migrations/README, "Recovery"), and changes nothing: it refuses
// (errRepair) a dirty version, a version with no file here, the
// database being newer than every file included, and a lock held by
// another migration, which is also what a migration still running
// after its client was stopped looks like. Otherwise it prints the
// version and the versions up would apply.
func (r *runner) check(stderr io.Writer) error {
	var versions []uint
	v, err := r.src.First()
	for err == nil {
		versions = append(versions, v)
		v, err = r.src.Next(v)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	table := r.c.migrationsTable
	if table == "" {
		table = migratemysql.DefaultMigrationsTable
	}
	aid, err := database.GenerateAdvisoryLockId(fmt.Sprintf("%s:%s", r.c.db, table))
	if err != nil {
		return err
	}
	var free sql.NullInt64
	if err := r.db.QueryRow("SELECT IS_FREE_LOCK(?)", aid).Scan(&free); err != nil {
		return fmt.Errorf("mysql at %s: %w", r.c.where(), err)
	}

	cur, dirty, err := r.m.Version()
	fresh := errors.Is(err, migrate.ErrNilVersion)
	if err != nil && !fresh {
		return err
	}
	var problems []string
	if !free.Valid || free.Int64 != 1 {
		problems = append(problems, errLockHeld)
	}
	if dirty {
		problems = append(problems, fmt.Sprintf("Dirty database version %d. Fix and force version.", cur))
	}
	known := fresh
	for _, x := range versions {
		known = known || x == cur
	}
	switch {
	case known:
	case len(versions) > 0 && cur > versions[len(versions)-1]:
		problems = append(problems, fmt.Sprintf("no migration found for version %d: "+
			"the database is newer than the newest migration here (%d)", cur, versions[len(versions)-1]))
	default:
		problems = append(problems, fmt.Sprintf("no migration found for version %d", cur))
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(stderr, "error:", p)
		}
		return errRepair
	}

	var pending []string
	for _, x := range versions {
		if fresh || x > cur {
			pending = append(pending, strconv.FormatUint(uint64(x), 10))
		}
	}
	state := "no version"
	if !fresh {
		state = fmt.Sprintf("version %d", cur)
	}
	switch {
	case len(pending) == 0:
		fmt.Fprintf(stderr, "%s, up to date\n", state)
	case len(pending) > 12:
		fmt.Fprintf(stderr, "%s, to apply: %s ... %s (%d migrations)\n", state,
			pending[0], pending[len(pending)-1], len(pending))
	default:
		fmt.Fprintf(stderr, "%s, to apply: %s\n", state, strings.Join(pending, " "))
	}
	return nil
}
