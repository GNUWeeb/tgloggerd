// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// A password holding every character that broke, or needed escaping
// in, the CLI's database URL.
const hardPassword = "p@ss/w:rd%41?x=1&y#z (tab\t)"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func fullEnv() map[string]string {
	return map[string]string{
		envUser:     "tg_logger",
		envPassword: hardPassword,
		envHost:     "mysql",
		envPort:     "3306",
		envDB:       "tgloggerd",
	}
}

func TestConnFromEnv(t *testing.T) {
	c, err := connFromEnv(env(fullEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.user != "tg_logger" || c.password != hardPassword ||
		c.host != "mysql" || c.port != 3306 || c.db != "tgloggerd" {
		t.Fatalf("conn = %+v", c)
	}
	if c.migrationsTable != "" || c.noLock || c.statementTimeout != 0 {
		t.Fatalf("migrate options set without a query: %+v", c)
	}
	if got := c.where(); got != "mysql:3306/tgloggerd" {
		t.Fatalf("where = %q", got)
	}
}

func TestConnFromEnvMissing(t *testing.T) {
	for _, k := range []string{envUser, envHost, envPort, envDB} {
		e := fullEnv()
		delete(e, k)
		_, err := connFromEnv(env(e))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("without %s: err = %v", k, err)
		}
	}
	// An empty password is a valid (if poor) MySQL account.
	e := fullEnv()
	delete(e, envPassword)
	if _, err := connFromEnv(env(e)); err != nil {
		t.Errorf("without a password: %v", err)
	}
}

func TestConnFromEnvPort(t *testing.T) {
	for _, p := range []string{"x", "0", "65536", "-1", "33 06"} {
		e := fullEnv()
		e[envPort] = p
		if _, err := connFromEnv(env(e)); err == nil {
			t.Errorf("port %q accepted", p)
		}
	}
	e := fullEnv()
	e[envHost] = "::1"
	e[envPort] = "13306"
	c, err := connFromEnv(env(e))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.driverConfig().Addr; got != "[::1]:13306" {
		t.Fatalf("IPv6 Addr = %q", got)
	}
}

func TestQuery(t *testing.T) {
	e := fullEnv()
	e[envQuery] = "x-migrations-table=web_grants_version&x-no-lock=true&x-statement-timeout=1500"
	c, err := connFromEnv(env(e))
	if err != nil {
		t.Fatal(err)
	}
	mc := c.migrateConfig()
	if mc.MigrationsTable != "web_grants_version" || !mc.NoLock ||
		mc.StatementTimeout != 1500*time.Millisecond || mc.DatabaseName != "tgloggerd" {
		t.Fatalf("migrate config = %+v", mc)
	}

	if c.driverConfig().Params != nil {
		t.Fatalf("session variables set without lock_wait_timeout: %v", c.driverConfig().Params)
	}
	e[envQuery] = "lock_wait_timeout=10"
	c, err = connFromEnv(env(e))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.driverConfig().Params; len(p) != 1 || p["lock_wait_timeout"] != "10" {
		t.Fatalf("lock_wait_timeout=10: params %v", p)
	}

	for _, q := range []string{
		"tls=true", "multiStatements=false", "x-no-lock=maybe",
		"x-statement-timeout=soon", "x-migrations-table=%zz",
		"lock_wait_timeout=0", "lock_wait_timeout=31536001", "lock_wait_timeout=1;DROP",
		"lock_wait_timeout=", "innodb_lock_wait_timeout=5",
	} {
		e := fullEnv()
		e[envQuery] = q
		if _, err := connFromEnv(env(e)); err == nil {
			t.Errorf("query %q accepted", q)
		}
	}
}

// The password reaches the driver as it is, and the driver's own DSN
// form of the configuration (which the runner never builds, but which
// go-sql-driver uses internally to clone it) keeps it intact.
func TestDriverConfig(t *testing.T) {
	for _, pw := range []string{hardPassword, "@", "/", ":", "%", "%25", "a@b/c:d%e", ""} {
		e := fullEnv()
		e[envPassword] = pw
		c, err := connFromEnv(env(e))
		if err != nil {
			t.Fatal(err)
		}
		cfg := c.driverConfig()
		if cfg.Passwd != pw || cfg.User != "tg_logger" || cfg.Net != "tcp" ||
			cfg.Addr != "mysql:3306" || cfg.DBName != "tgloggerd" {
			t.Fatalf("driver config = %+v", cfg)
		}
		if !cfg.MultiStatements {
			t.Fatal("multiStatements is off; a migration of several statements would fail")
		}
		back, err := mysql.ParseDSN(cfg.FormatDSN())
		if err != nil {
			t.Fatalf("password %q: %v", pw, err)
		}
		if back.Passwd != pw || back.Addr != cfg.Addr || back.DBName != cfg.DBName {
			t.Fatalf("password %q: round trip gave %q %q %q", pw, back.Passwd, back.Addr, back.DBName)
		}
		if _, err := mysql.NewConnector(cfg); err != nil {
			t.Fatalf("password %q: NewConnector: %v", pw, err)
		}
	}
}

func TestParseArgs(t *testing.T) {
	ok := []struct {
		args    []string
		path    string
		name    string
		version int
	}{
		{[]string{"-path", "migrations", "up"}, "migrations", "up", 0},
		{[]string{"--path=web/migrations", "up"}, "web/migrations", "up", 0},
		{[]string{"-path", "/d", "force", "--", "-1"}, "/d", "force", -1},
		{[]string{"-path", "/d", "force", "-1"}, "/d", "force", -1},
		{[]string{"-path", "/d", "force", "31"}, "/d", "force", 31},
		{[]string{"-path=/d", "version"}, "/d", "version", 0},
		{[]string{"-path", "/d", "check"}, "/d", "check", 0},
	}
	for _, tc := range ok {
		cmd, err := parseArgs(tc.args)
		if err != nil {
			t.Errorf("%q: %v", tc.args, err)
			continue
		}
		if cmd.path != tc.path || cmd.name != tc.name || cmd.version != tc.version {
			t.Errorf("%q: got %+v", tc.args, cmd)
		}
	}

	bad := []struct {
		args  []string
		usage bool
	}{
		{nil, true},
		{[]string{"up"}, true},
		{[]string{"-path"}, true},
		{[]string{"-path", "d"}, true},
		{[]string{"-path", "d", "down"}, true},
		{[]string{"-path", "d", "up", "1"}, true},
		{[]string{"-path", "d", "check", "1"}, true},
		{[]string{"-path", "d", "force"}, true},
		{[]string{"-path", "d", "force", "1", "2"}, true},
		{[]string{"-path", "d", "force", "x"}, false},
		{[]string{"-path", "d", "force", "-2"}, false},
		{[]string{"-database", "mysql://u:secret@tcp(h)/db", "-path", "d", "up"}, true},
	}
	for _, tc := range bad {
		_, err := parseArgs(tc.args)
		if err == nil {
			t.Errorf("%q accepted", tc.args)
			continue
		}
		if errors.Is(err, errUsage) != tc.usage {
			t.Errorf("%q: usage = %v, err %v", tc.args, !tc.usage, err)
		}
	}
}

// Nothing the runner prints before connecting may carry the password,
// not even when the command line itself is wrong.
func TestRunNeverPrintsPassword(t *testing.T) {
	cases := [][]string{
		{"-database", "-path", "d", "up"},
		{"-database=mysql://u:" + hardPassword + "@tcp(h)/db", "up"},
		{"-path", "d", "nope"},
		{"-path", "d", "force", "x"},
	}
	for _, args := range cases {
		var out bytes.Buffer
		code := run(args, env(fullEnv()), &out)
		if code == 0 {
			t.Errorf("%q: exit 0", args)
		}
		if strings.Contains(out.String(), hardPassword) || strings.Contains(out.String(), "p@ss") {
			t.Errorf("%q: output holds the password: %q", args, out.String())
		}
	}

	// A bad environment fails before any connection is attempted.
	e := fullEnv()
	e[envPort] = "x"
	var out bytes.Buffer
	if code := run([]string{"-path", "d", "up"}, env(e), &out); code != 1 {
		t.Errorf("bad port: exit %d", code)
	}
	if strings.Contains(out.String(), "p@ss") {
		t.Errorf("bad port: output holds the password: %q", out.String())
	}
}
