// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
)

// The environment variables the connection is read from. Nothing about
// the connection is ever taken from the command line: a process's
// arguments are readable by every local account (/proc/<pid>/cmdline,
// ps), its environment only by its own user and root.
const (
	envUser     = "DBMIGRATE_USER"
	envPassword = "DBMIGRATE_PASSWORD"
	envHost     = "DBMIGRATE_HOST"
	envPort     = "DBMIGRATE_PORT"
	envDB       = "DBMIGRATE_DB"
	envQuery    = "DBMIGRATE_QUERY"
)

// conn is where the migrations go, as read from the environment.
type conn struct {
	user     string
	password string
	host     string
	port     int
	db       string

	// The migrate parameters of the CLI's database URL ("x-..."), the
	// only part of its query string this runner takes.
	migrationsTable  string
	noLock           bool
	statementTimeout time.Duration

	// lock_wait_timeout for the session, in seconds; 0 keeps the
	// server's. go-sql-driver sets it on each connection it opens, as
	// it does any parameter of a DSN it does not know itself.
	lockWaitTimeout int
}

// where names the server and database for messages; never anything
// that identifies the account or its password.
func (c *conn) where() string {
	return net.JoinHostPort(c.host, strconv.Itoa(c.port)) + "/" + c.db
}

// connFromEnv reads the connection from getenv. DBMIGRATE_QUERY is the
// query string of the CLI's database URL without the '?', e.g.
// "x-migrations-table=web_grants_version", so a call can be moved from
// the CLI unchanged.
func connFromEnv(getenv func(string) string) (*conn, error) {
	c := &conn{
		user:     getenv(envUser),
		password: getenv(envPassword),
		host:     getenv(envHost),
		db:       getenv(envDB),
	}
	var missing []string
	for _, v := range []struct{ name, val string }{
		{envUser, c.user}, {envHost, c.host}, {envPort, getenv(envPort)},
		{envDB, c.db},
	} {
		if v.val == "" {
			missing = append(missing, v.name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s not set", strings.Join(missing, ", "))
	}
	port, err := strconv.Atoi(getenv(envPort))
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("%s is not a port number", envPort)
	}
	c.port = port
	if err := c.parseQuery(getenv(envQuery)); err != nil {
		return nil, err
	}
	return c, nil
}

// parseQuery takes the CLI's x- parameters for the MySQL driver and the
// session's lock_wait_timeout. Any other parameter (a driver setting,
// TLS) is refused rather than silently dropped, since nothing here would
// apply it.
func (c *conn) parseQuery(q string) error {
	vals, err := url.ParseQuery(q)
	if err != nil {
		return fmt.Errorf("%s: %v", envQuery, err)
	}
	for k, vs := range vals {
		v := vs[len(vs)-1]
		switch k {
		case "x-migrations-table":
			c.migrationsTable = v
		case "x-no-lock":
			if v == "" {
				break
			}
			if c.noLock, err = strconv.ParseBool(v); err != nil {
				return fmt.Errorf("%s: could not parse x-no-lock as bool", envQuery)
			}
		case "x-statement-timeout":
			if v == "" {
				break
			}
			ms, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("%s: could not parse x-statement-timeout as int", envQuery)
			}
			c.statementTimeout = time.Duration(ms) * time.Millisecond
		case "lock_wait_timeout":
			// MySQL's own range; the value goes into a SET.
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 31536000 {
				return fmt.Errorf("%s: lock_wait_timeout is not a number of seconds from 1 to 31536000", envQuery)
			}
			c.lockWaitTimeout = n
		default:
			return fmt.Errorf("%s: unsupported parameter %q", envQuery, k)
		}
	}
	return nil
}

// driverConfig is the go-sql-driver configuration the CLI's MySQL
// driver would build from its URL: the driver's defaults, TCP, and
// multiStatements (a migration file may hold several statements), and
// lock_wait_timeout as a session variable the driver sets on every
// connection it opens. The password is set as it is; no URL or DSN is
// ever formed from it.
func (c *conn) driverConfig() *mysql.Config {
	cfg := mysql.NewConfig()
	cfg.User = c.user
	cfg.Passwd = c.password
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(c.host, strconv.Itoa(c.port))
	cfg.DBName = c.db
	cfg.MultiStatements = true
	if c.lockWaitTimeout > 0 {
		cfg.Params = map[string]string{"lock_wait_timeout": strconv.Itoa(c.lockWaitTimeout)}
	}
	return cfg
}

// migrateConfig is the configuration of golang-migrate's MySQL driver,
// as its Open builds it from the CLI's URL. An empty MigrationsTable
// means the default, schema_migrations.
func (c *conn) migrateConfig() *migratemysql.Config {
	return &migratemysql.Config{
		DatabaseName:     c.db,
		MigrationsTable:  c.migrationsTable,
		NoLock:           c.noLock,
		StatementTimeout: c.statementTimeout,
	}
}

// errUsage marks a command line that cannot be run (exit status 2,
// like the CLI's).
var errUsage = errors.New("usage")

// command is what the command line asks for.
type command struct {
	path    string // the migrations directory (the CLI's -path)
	name    string // up, force, version or check
	version int    // force's V
}

// parseArgs reads "-path DIR up", "-path DIR force V" (V may be -1,
// with or without a "--" before it, as the CLI needs), "-path DIR
// version" and "-path DIR check".
func parseArgs(args []string) (*command, error) {
	cmd := &command{}
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		a := args[0]
		switch {
		case a == "-path" || a == "--path":
			if len(args) < 2 {
				return nil, fmt.Errorf("%w: -path needs a directory", errUsage)
			}
			cmd.path, args = args[1], args[2:]
		case strings.HasPrefix(a, "-path=") || strings.HasPrefix(a, "--path="):
			cmd.path, args = a[strings.IndexByte(a, '=')+1:], args[1:]
		default:
			// Only the flag's name: its value may be a secret
			// passed by mistake.
			name, _, _ := strings.Cut(a, "=")
			return nil, fmt.Errorf("%w: unknown flag %s", errUsage, name)
		}
	}
	if cmd.path == "" {
		return nil, fmt.Errorf("%w: -path is required", errUsage)
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("%w: no command", errUsage)
	}
	cmd.name, args = args[0], args[1:]
	switch cmd.name {
	case "up", "version", "check":
		if len(args) != 0 {
			return nil, fmt.Errorf("%w: %s takes no arguments", errUsage, cmd.name)
		}
	case "force":
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) != 1 {
			return nil, fmt.Errorf("%w: force takes one version argument V", errUsage)
		}
		v, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("can't read version argument V")
		}
		if v < -1 {
			return nil, fmt.Errorf("argument V must be >= -1")
		}
		cmd.version = int(v)
	default:
		return nil, fmt.Errorf("%w: unknown command %q", errUsage, cmd.name)
	}
	return cmd, nil
}
