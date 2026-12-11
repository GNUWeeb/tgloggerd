// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package logdb

import (
	"fmt"
	"strings"
	"testing"

	"tgloggerd/webapi/internal/scope"
	"tgloggerd/webapi/internal/testdb"
)

// The extension is compared on its column, so a filter seeks its index
// and a sort reads it, while a file without one still reads as the
// empty extension: every operator matches the rows it matched when the
// column was read through COALESCE(file_ext, ”).
func TestFileExtFilter(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, testdb.Logger, "sample").DB
	sortArchive(t, db)
	// Beside the archive's NULL extensions: a few files of each kind
	// of extension, the empty one included, and one rare extension.
	if _, err := db.Exec("UPDATE telegram_files SET file_ext = ELT(1 + id % 5, " +
		"'jpg', 'mp4', '', 'JPG', 'webm') WHERE id BETWEEN 8000001 AND 8000400"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE telegram_files SET file_ext = 'zip' WHERE id = 8000777"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ANALYZE TABLE telegram_files"); err != nil {
		t.Fatal(err)
	}

	ops := map[string]string{"=": "=", "!=": "!=", "LIKE": "LIKE", "NOT LIKE": "NOT LIKE",
		"%LIKE%": "LIKE", "NOT %LIKE%": "NOT LIKE"}
	for op, sqlOp := range ops {
		for _, v := range []string{"", "jpg", "zip", "x", "%", "j%", "%m%", "_"} {
			name := fmt.Sprintf("ext %s %q", op, v)
			b, err := Files.build(scope.Everything(), SearchRequest{Limit: 1000,
				Conds: []Cond{{C: "ext", O: op, V: v, HasV: true}}})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			want := v
			if strings.Contains(op, "%LIKE%") {
				want = likeContains(v)
			}
			var n int64
			if err := db.QueryRow("SELECT COUNT(*) FROM telegram_files WHERE "+
				"COALESCE(file_ext, '') "+sqlOp+" ?", want).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if c, err := countInt(t.Context(), db, b.countSQL, b.countArgs()...); err != nil || c != n {
				t.Errorf("%s: counted %d (%v), want %d", name, c, err, n)
			}
			got := pageIDs(t, db, b)
			wantIDs := queryIDs(t, db, fmt.Sprintf("SELECT id FROM telegram_files WHERE "+
				"COALESCE(file_ext, '') %s '%s' ORDER BY id DESC LIMIT 1000", sqlOp,
				strings.ReplaceAll(strings.ReplaceAll(want, `\`, `\\`), "'", "''")))
			if strings.Join(got, ",") != strings.Join(wantIDs, ",") {
				t.Errorf("%s: %d rows, want %d", name, len(got), len(wantIDs))
			}
		}
	}

	// A rare extension is looked up in its index, not by reading the
	// files newest first until 24 match; so is its count.
	b, err := Files.build(scope.Everything(), SearchRequest{Limit: 24,
		Conds: []Cond{{C: "ext", O: "=", V: "zip", HasV: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for what, q := range map[string]string{"page": b.pageSQL, "count": b.countSQL} {
		plan := planOf(t, db, q, b.pageArgs()...)
		t.Logf("rare extension %s: %v", what, plan)
		if k, _ := keyOf(plan, "f"); k != "idx_files_file_ext" {
			t.Errorf("rare extension %s reads the files by %q: %v", what, k, plan)
		}
	}

	// A sort by extension reads the index, either way.
	for _, dir := range []string{"asc", "desc"} {
		b, err := Files.build(scope.Everything(), SearchRequest{Limit: 24, Sort: "ext", Order: dir})
		if err != nil {
			t.Fatal(err)
		}
		plan := treeOf(t, db, b.pageSQL, b.pageArgs()...)
		t.Logf("ext %s: %s", dir, plan)
		if !readsInOrder(plan, Files, "idx_files_file_ext") {
			t.Errorf("ext %s: not read in the index's order:\n%s", dir, plan)
		}
		got := pageIDs(t, db, b)
		want := queryIDs(t, db, fmt.Sprintf("SELECT id FROM telegram_files "+
			"ORDER BY file_ext %[1]s, id %[1]s LIMIT 24", dir))
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("ext %s: page %v, want %v", dir, got, want)
		}
	}
}
