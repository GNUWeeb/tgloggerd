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
//	dbmigrate -path DIR up | force V | version
//
// It keeps the CLI's behaviour (v4.18.1, the mysql database driver and
// the file source): the same version table (schema_migrations, or the
// one DBMIGRATE_QUERY names with x-migrations-table), the same lock,
// the same refusal of a dirty database, and the same messages on
// stderr, so it takes over databases the CLI migrated. Messages name
// the server and database, never the account's password.
package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	_ "github.com/golang-migrate/migrate/v4/source/file"
)

// The CLI's defaults for its -prefetch and -lock-timeout flags.
const (
	prefetch    = 10
	lockTimeout = 15 * time.Second
)

const usage = `usage: dbmigrate -path DIR up | force V | version
The connection comes from DBMIGRATE_USER, DBMIGRATE_PASSWORD,
DBMIGRATE_HOST, DBMIGRATE_PORT, DBMIGRATE_DB and DBMIGRATE_QUERY.`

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
	m, err := open(cmd.path, c)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	defer func() {
		if serr, derr := m.Close(); serr != nil || derr != nil {
			fmt.Fprintln(stderr, errors.Join(serr, derr))
		}
	}()
	m.Log = logger{stderr}
	m.PrefetchMigrations = prefetch
	m.LockTimeout = lockTimeout

	// As the CLI: on Ctrl+C finish the running migration, then stop.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT)
	defer signal.Stop(signals)
	go func() {
		if _, ok := <-signals; ok {
			fmt.Fprintln(stderr, "Stopping after this running migration ...")
			m.GracefulStop <- true
		}
	}()

	if err := execute(m, cmd, stderr); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

// open connects to the database and reads the migrations directory.
func open(path string, c *conn) (*migrate.Migrate, error) {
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
	m, err := migrate.NewWithDatabaseInstance("file://"+path, "mysql", drv)
	if err != nil {
		drv.Close()
		return nil, err
	}
	return m, nil
}

// execute runs the command as the CLI's upCmd, forceCmd and versionCmd
// do.
func execute(m *migrate.Migrate, cmd *command, stderr io.Writer) error {
	switch cmd.name {
	case "up":
		if err := m.Up(); err != nil {
			if !errors.Is(err, migrate.ErrNoChange) {
				return err
			}
			fmt.Fprintln(stderr, err)
		}
	case "force":
		return m.Force(cmd.version)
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
