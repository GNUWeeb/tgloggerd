// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

// Package sqlscan splits a migration file into its statements the way
// MySQL reads a multi-statement batch: a ';' ends a statement unless it
// is inside a quoted string, a quoted identifier or a comment (a
// migration's COMMENT strings hold ';' often enough).
//
// It knows only the syntax the migrations use. Anything it cannot read
// for certain, an executable comment (/*! ... */), a DELIMITER line or an
// unterminated quote or comment, is an error, so that a caller deciding
// something from the split falls back to treating the file as a whole.
package sqlscan

import (
	"errors"
	"fmt"
	"strings"
)

// Statement is one statement of a file.
type Statement struct {
	// Start and End delimit the statement in the file: from the end of
	// the previous statement (so it includes the comments before it)
	// to just after its ';', or to the end of the file for a last
	// statement without one.
	Start, End int
	// Code is the statement without its comments (each replaced by a
	// space) and without its ';', trimmed. Quoted strings and
	// identifiers are kept as they are.
	Code string
	// Commented is whether a comment precedes the statement (after the
	// previous one) or is inside it.
	Commented bool
}

// ErrUnsupported is wrapped by every error Split returns.
var ErrUnsupported = errors.New("sqlscan: cannot split")

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
}

// Split returns the statements of src in order. A part that holds only
// whitespace and comments (the comments after the last statement, a
// file of comments only) is no statement and is left out.
func Split(src string) ([]Statement, error) {
	var (
		out       []Statement
		code      strings.Builder
		start     int
		commented bool
		lineStart = true
	)
	flush := func(end int) {
		c := strings.TrimSpace(code.String())
		if c != "" {
			out = append(out, Statement{Start: start, End: end, Code: c, Commented: commented})
			start = end
			commented = false
		}
		code.Reset()
	}
	for i := 0; i < len(src); {
		c := src[i]
		if lineStart {
			rest := strings.TrimLeft(src[i:], " \t")
			if len(rest) > 9 && strings.EqualFold(rest[:9], "delimiter") &&
				(rest[9] == ' ' || rest[9] == '\t') {
				return nil, unsupported("a DELIMITER line at byte %d", i)
			}
		}
		lineStart = c == '\n'
		switch {
		case c == ';':
			flush(i + 1)
			i++
		case c == '\'' || c == '"' || c == '`':
			j, err := skipQuoted(src, i)
			if err != nil {
				return nil, err
			}
			code.WriteString(src[i:j])
			i = j
		case c == '#' || (c == '-' && strings.HasPrefix(src[i:], "--") &&
			(i+2 == len(src) || src[i+2] <= ' ')):
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				j = len(src) - i
			}
			code.WriteByte(' ')
			commented = true
			i += j
		case c == '/' && strings.HasPrefix(src[i:], "/*"):
			if strings.HasPrefix(src[i:], "/*!") {
				return nil, unsupported("an executable comment at byte %d", i)
			}
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				return nil, unsupported("an unterminated comment at byte %d", i)
			}
			code.WriteByte(' ')
			commented = true
			i += 2 + j + 2
		default:
			code.WriteByte(c)
			i++
		}
	}
	flush(len(src))
	return out, nil
}

// skipQuoted returns the index just after the quoted string or
// identifier that starts at src[i]. Strings take backslash escapes
// (MySQL's default SQL mode) and a doubled quote; identifiers only the
// doubled backquote.
func skipQuoted(src string, i int) (int, error) {
	q := src[i]
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			if q != '`' {
				j++
			}
		case q:
			if j+1 < len(src) && src[j+1] == q {
				j++
				continue
			}
			return j + 1, nil
		}
	}
	return 0, unsupported("an unterminated %c quote at byte %d", q, i)
}
