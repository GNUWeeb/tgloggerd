// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package testdb

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/sqlscan"
)

// The first daemon migration the DDL lint applies to. The ones before
// it are applied everywhere and stay as they are.
const ddlLintFrom = 53

var (
	quoted = regexp.MustCompile("'(?:[^'\\\\]|\\\\.|'')*'|\"(?:[^\"\\\\]|\\\\.|\"\")*\"|`(?:[^`]|``)*`")
	// The statements that change a table's definition. RENAME TABLE
	// takes no ALGORITHM clause: it changes only metadata.
	ddlKind = regexp.MustCompile(`^(ALTER\s+(?:ONLINE\s+|IGNORE\s+)?TABLE|` +
		`CREATE\s+(?:UNIQUE\s+|FULLTEXT\s+|SPATIAL\s+)?INDEX|DROP\s+INDEX|RENAME\s+TABLE)\b`)
	algorithmClause = regexp.MustCompile(`\bALGORITHM\b\s*=?\s*([A-Z]+)`)
	lockClause      = regexp.MustCompile(`\bLOCK\b\s*=?\s*([A-Z]+)`)
)

// lintDDL reports the table changes of a migration file that do not
// say how MySQL is to run them. A table change waits for, and then
// holds, the table's metadata lock; written without ALGORITHM= MySQL
// silently picks a table copy where it cannot do better, which blocks
// every write to the table for as long as the copy takes. So:
//
//   - every ALTER TABLE, CREATE INDEX and DROP INDEX names its
//     ALGORITHM (INSTANT, INPLACE or COPY), and MySQL then refuses it
//     rather than fall back to a slower one;
//   - INSTANT takes no LOCK clause (MySQL refuses the pair);
//   - INPLACE names the weakest lock that works, LOCK=NONE or, where
//     MySQL needs it (ADD FULLTEXT), LOCK=SHARED;
//   - COPY, and INPLACE with LOCK=EXCLUSIVE, block writes for the whole
//     change, and need a comment before the statement that says why.
//
// The quoted parts of a statement (strings, identifiers) are left out
// before the clauses are looked for.
func lintDDL(src string) ([]string, error) {
	st, err := sqlscan.Split(src)
	if err != nil {
		return nil, err
	}
	var errs []string
	for i, s := range st {
		code := strings.ToUpper(quoted.ReplaceAllString(s.Code, "''"))
		code = strings.Join(strings.Fields(code), " ")
		kind := ddlKind.FindStringSubmatch(code)
		if kind == nil || strings.HasPrefix(kind[1], "RENAME") {
			continue
		}
		what := fmt.Sprintf("statement %d (%s)", i+1, strings.Join(strings.Fields(kind[1]), " "))
		alg := algorithmClause.FindStringSubmatch(code)
		lock := lockClause.FindStringSubmatch(code)
		if alg == nil {
			errs = append(errs, what+": no ALGORITHM= clause (INSTANT, INPLACE or COPY)")
			continue
		}
		switch alg[1] {
		case "INSTANT":
			if lock != nil {
				errs = append(errs, what+": ALGORITHM=INSTANT takes no LOCK clause")
			}
		case "INPLACE":
			switch {
			case lock == nil || lock[1] == "DEFAULT":
				errs = append(errs, what+": ALGORITHM=INPLACE needs LOCK=NONE, or LOCK=SHARED where MySQL needs it")
			case lock[1] == "EXCLUSIVE" && !s.Commented:
				errs = append(errs, what+": LOCK=EXCLUSIVE blocks the table; say why in a comment before it")
			}
		case "COPY":
			if !s.Commented {
				errs = append(errs, what+": ALGORITHM=COPY rebuilds the table with writes blocked; "+
					"say why in a comment before it")
			}
		default:
			errs = append(errs, what+": ALGORITHM="+alg[1]+"; name INSTANT, INPLACE or COPY")
		}
	}
	return errs, nil
}

// The daemon's migrations from ddlLintFrom on say how each table
// change runs (lintDDL).
func TestMigrationDDL(t *testing.T) {
	n := 0
	for _, f := range migrationFiles(t, "migrations") {
		if f.version < ddlLintFrom {
			continue
		}
		b, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		errs, err := lintDDL(string(b))
		if err != nil {
			t.Errorf("%s: %v", f.path, err)
		}
		for _, e := range errs {
			t.Errorf("%s: %s", f.path, e)
		}
		n++
	}
	t.Logf("%d files from %06d checked", n, ddlLintFrom)
}

// The lint passes 000052, which was written the way it asks, and
// catches what it should.
func TestLintDDL(t *testing.T) {
	for _, name := range []string{"000052_files_generated_from.up.sql",
		"000052_files_generated_from.down.sql"} {
		root, err := repoRoot()
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(root + "/migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if errs, err := lintDDL(string(b)); err != nil || len(errs) != 0 {
			t.Errorf("%s: %q, %v", name, errs, err)
		}
	}
	for _, c := range []struct {
		src  string
		errs int
	}{
		{"CREATE TABLE t (id INT);", 0},
		{"RENAME TABLE a TO b;", 0},
		{"UPDATE t SET algorithm = 'x';", 0},
		{"ALTER TABLE t ADD COLUMN c INT, ALGORITHM=INSTANT;", 0},
		{"ALTER TABLE t ADD COLUMN locked INT, ALGORITHM=INSTANT;", 0},
		{"alter table t add column c int, algorithm = instant;", 0},
		{"ALTER TABLE t ADD KEY k (c), ALGORITHM INPLACE, LOCK NONE;", 0},
		{"ALTER TABLE t ADD FULLTEXT KEY k (c), ALGORITHM=INPLACE, LOCK=SHARED;", 0},
		{"CREATE INDEX k ON t (c) ALGORITHM=INPLACE LOCK=NONE;", 0},
		{"DROP INDEX k ON t ALGORITHM=INPLACE LOCK=NONE;", 0},
		{"-- TEXT cannot be changed in place.\nALTER TABLE t MODIFY c TEXT, ALGORITHM=COPY;", 0},
		{"ALTER TABLE t ADD COLUMN c INT;", 1},
		{"ALTER TABLE t ADD COLUMN c INT COMMENT 'ALGORITHM=INSTANT';", 1},
		{"ALTER TABLE t ADD COLUMN `algorithm` INT;", 1},
		{"ALTER TABLE t ADD COLUMN c INT, ALGORITHM=INSTANT, LOCK=NONE;", 1},
		{"ALTER TABLE t ADD KEY k (c), ALGORITHM=INPLACE;", 1},
		{"ALTER TABLE t ADD KEY k (c), ALGORITHM=INPLACE, LOCK=DEFAULT;", 1},
		{"ALTER TABLE t ADD KEY k (c), ALGORITHM=INPLACE, LOCK=EXCLUSIVE;", 1},
		{"ALTER TABLE t MODIFY c TEXT, ALGORITHM=COPY;", 1},
		{"ALTER TABLE t ADD KEY k (c), ALGORITHM=DEFAULT;", 1},
		{"CREATE UNIQUE INDEX k ON t (c);", 1},
		{"DROP INDEX k ON t;", 1},
		{"ALTER TABLE a ADD c INT; ALTER TABLE b ADD d INT, ALGORITHM=INSTANT; ALTER TABLE c ADD e INT;", 2},
	} {
		errs, err := lintDDL(c.src)
		if err != nil || len(errs) != c.errs {
			t.Errorf("lintDDL(%q) = %q, %v; want %d errors", c.src, errs, err, c.errs)
		}
	}
}
