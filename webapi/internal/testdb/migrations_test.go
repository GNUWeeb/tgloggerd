// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package testdb

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"tgloggerd/webapi/internal/sqlscan"
)

// The migration directories, from the repository root.
var migrationDirs = []string{"migrations", "web/migrations"}

var migrationName = regexp.MustCompile(`^([0-9]{6})_([a-z0-9_]+)\.(up|down)\.sql$`)

// migrationFile is one file of a migration directory.
type migrationFile struct {
	version int
	name    string // the part between the version and the direction
	dir     string // "up" or "down"
	path    string
}

// migrationFiles reads a migration directory's file names. Files that
// golang-migrate would not read as migrations are refused, except the
// README.
func migrationFiles(t *testing.T, dir string) []migrationFile {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		t.Fatal(err)
	}
	var out []migrationFile
	for _, e := range ents {
		if e.Name() == "README" {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			t.Errorf("%s/%s: not a migration file (NNNNNN_name.up.sql or .down.sql)", dir, e.Name())
			continue
		}
		v, _ := strconv.Atoi(m[1])
		out = append(out, migrationFile{version: v, name: m[2], dir: m[3],
			path: filepath.Join(root, dir, e.Name())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

// checkNumbering reports what is wrong with a directory's numbering:
// every version from 1 to the newest has exactly one up and one down
// file, under one name. golang-migrate records only the newest version
// a database has and applies only those above it, so a gap that a late
// migration fills would be skipped wherever the newer ones are in
// (retired numbers have files that do nothing, migrations/README).
func checkNumbering(files []migrationFile) []string {
	type pair struct {
		up, down []string
	}
	byVersion := map[int]*pair{}
	newest := 0
	for _, f := range files {
		p := byVersion[f.version]
		if p == nil {
			p = &pair{}
			byVersion[f.version] = p
		}
		if f.dir == "up" {
			p.up = append(p.up, f.name)
		} else {
			p.down = append(p.down, f.name)
		}
		newest = max(newest, f.version)
	}
	var errs []string
	for v := 1; v <= newest; v++ {
		p := byVersion[v]
		switch {
		case p == nil:
			errs = append(errs, fmt.Sprintf("%06d: no migration (a retired number needs a file "+
				"that does nothing, see migrations/README)", v))
		case len(p.up) != 1 || len(p.down) != 1:
			errs = append(errs, fmt.Sprintf("%06d: %d up and %d down files, want one of each",
				v, len(p.up), len(p.down)))
		case p.up[0] != p.down[0]:
			errs = append(errs, fmt.Sprintf("%06d: the up file is %q, the down file %q",
				v, p.up[0], p.down[0]))
		}
	}
	return errs
}

// Each directory is numbered without gaps or duplicates, and every
// file holds a statement: golang-migrate fails an empty file with
// "Query was empty" and leaves the version dirty.
func TestMigrationNumbering(t *testing.T) {
	for _, dir := range migrationDirs {
		files := migrationFiles(t, dir)
		if len(files) == 0 {
			t.Fatalf("%s: no migrations", dir)
		}
		for _, e := range checkNumbering(files) {
			t.Errorf("%s: %s", dir, e)
		}
		for _, f := range files {
			b, err := os.ReadFile(f.path)
			if err != nil {
				t.Fatal(err)
			}
			st, err := sqlscan.Split(string(b))
			if err != nil {
				t.Errorf("%s: %v", f.path, err)
			} else if len(st) == 0 {
				t.Errorf("%s: no statement (a file that is to do nothing holds DO 0;)", f.path)
			}
		}
	}
}

func TestCheckNumbering(t *testing.T) {
	f := func(v int, name, dir string) migrationFile {
		return migrationFile{version: v, name: name, dir: dir}
	}
	good := []migrationFile{f(1, "a", "up"), f(1, "a", "down"), f(2, "b", "up"), f(2, "b", "down")}
	if errs := checkNumbering(good); len(errs) != 0 {
		t.Errorf("good: %q", errs)
	}
	for name, files := range map[string][]migrationFile{
		"gap":       {f(1, "a", "up"), f(1, "a", "down"), f(3, "c", "up"), f(3, "c", "down")},
		"duplicate": append(append([]migrationFile{}, good...), f(2, "c", "up"), f(2, "c", "down")),
		"no down":   {f(1, "a", "up")},
		"renamed":   {f(1, "a", "up"), f(1, "b", "down")},
	} {
		if errs := checkNumbering(files); len(errs) != 1 {
			t.Errorf("%s: %q, want one error", name, errs)
		}
	}
}
