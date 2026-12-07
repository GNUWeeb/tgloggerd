// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package sqlscan

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func codes(t *testing.T, src string) []string {
	t.Helper()
	st, err := Split(src)
	if err != nil {
		t.Fatalf("Split(%q): %v", src, err)
	}
	var out []string
	for _, s := range st {
		out = append(out, s.Code)
	}
	return out
}

func TestSplit(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string
	}{
		{"", nil},
		{"  \n-- only a comment\n/* and this */\n# and this\n", nil},
		{"DO 0;", []string{"DO 0"}},
		{"DO 0", []string{"DO 0"}},
		{"-- head\nDO 0;\n-- tail\n", []string{"DO 0"}},
		{"SET a = 1; ALTER TABLE t ADD c INT;\nDO 1;", []string{"SET a = 1", "ALTER TABLE t ADD c INT", "DO 1"}},
		// A ';' in a COMMENT string, as 000032 has.
		{"ALTER TABLE t ADD c INT COMMENT 'one; two';\nDO 0;",
			[]string{"ALTER TABLE t ADD c INT COMMENT 'one; two'", "DO 0"}},
		{`SELECT 'it''s; x', "a\"; b", 'c\'; d';`, []string{`SELECT 'it''s; x', "a\"; b", 'c\'; d'`}},
		{"SELECT `a;``b`; DO 0;", []string{"SELECT `a;``b`", "DO 0"}},
		// Comments hide ';' and quotes.
		{"DO 0 -- not; 'here\n; DO 1 # nor; here\n; DO /* ; ' */ 2;",
			[]string{"DO 0", "DO 1", "DO   2"}},
		// "--" starts a comment only before a space or control.
		{"SELECT 1--1; DO 0;", []string{"SELECT 1--1", "DO 0"}},
		{"DO 0;--", []string{"DO 0"}},
		// Empty statements are no statements.
		{";; DO 0;;", []string{"DO 0"}},
		// A word that only starts like DELIMITER.
		{"ALTER TABLE t\ndelimiters INT;", []string{"ALTER TABLE t\ndelimiters INT"}},
	} {
		if got := codes(t, c.src); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Split(%q) = %q, want %q", c.src, got, c.want)
		}
	}
}

func TestSplitOffsets(t *testing.T) {
	src := "-- head\nSET x = 1;\n/* c */ ALTER TABLE t ADD c INT;\n-- tail\n"
	st, err := Split(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(st) != 2 {
		t.Fatalf("%d statements", len(st))
	}
	if got := src[st[0].Start:st[0].End]; got != "-- head\nSET x = 1;" {
		t.Errorf("first = %q", got)
	}
	if got := src[st[1].Start:st[1].End]; got != "\n/* c */ ALTER TABLE t ADD c INT;" {
		t.Errorf("second = %q", got)
	}
	if !st[0].Commented || !st[1].Commented {
		t.Errorf("comments not noted: %+v", st)
	}
	st, _ = Split("DO 0; DO 1;")
	if st[0].Commented || st[1].Commented {
		t.Errorf("comments noted where there are none: %+v", st)
	}
}

func TestSplitUnsupported(t *testing.T) {
	for _, src := range []string{
		"SELECT 'open;",
		"SELECT `open;",
		"DO 0; /* open",
		"/*!40101 SET x = 1 */;",
		"DELIMITER //\nDO 0//",
		"DO 0;\n  delimiter ;\n",
	} {
		if _, err := Split(src); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Split(%q): err = %v", src, err)
		}
	}
}

// Every migration of both trees splits, each into statements that
// together cover the whole file.
func TestSplitMigrations(t *testing.T) {
	n := 0
	for _, dir := range []string{"../../../migrations", "../../../web/migrations"} {
		paths, err := filepath.Glob(filepath.Join(dir, "*.sql"))
		if err != nil || len(paths) == 0 {
			t.Fatalf("no migrations in %s: %v", dir, err)
		}
		for _, p := range paths {
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			st, err := Split(src)
			if err != nil {
				t.Errorf("%s: %v", p, err)
				continue
			}
			if len(st) == 0 {
				t.Errorf("%s: no statement", p)
				continue
			}
			end := 0
			for _, s := range st {
				if s.Start != end || s.End <= s.Start {
					t.Errorf("%s: statement at %d-%d after %d", p, s.Start, s.End, end)
				}
				end = s.End
			}
			if rest, err := Split(src[end:]); err != nil || len(rest) != 0 {
				t.Errorf("%s: statements after the last one: %q", p, src[end:])
			}
			n++
		}
	}
	t.Logf("%d files split", n)
}
