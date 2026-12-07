// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const hex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestStorePath(t *testing.T) {
	for _, c := range []struct{ dir, hex, ext, want string }{
		{"data/storage/files", hex, "jpg",
			"data/storage/files/01/23/45/67/89/" + hex + ".jpg"},
		{"/s", hex, "", "/s/01/23/45/67/89/" + hex},
		// The extension is reduced to [a-z0-9], at most 10.
		{"/s", hex, "../M P4x", "/s/01/23/45/67/89/" + hex + ".mp4x"},
		{"/s", hex, "abcdefghijklmnop", "/s/01/23/45/67/89/" + hex + ".abcdefghij"},
		// Not a SHA-256: no path, never one built from it.
		{"/s", "", "jpg", ""},
		{"/s", hex[:63], "jpg", ""},
		{"/s", "../../../../../../etc/passwd" + strings.Repeat("0", 36), "", ""},
	} {
		if got := StorePath(c.dir, c.hex, c.ext); got != c.want {
			t.Errorf("StorePath(%q, %q, %q) = %q, want %q", c.dir, c.hex, c.ext, got, c.want)
		}
	}
}

// A blob cut short or empty counts as not stored, like a missing one;
// one of its row's size or larger, or an empty one of empty content,
// is served.
func TestUsableBlob(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "full")
	empty := filepath.Join(dir, "empty")
	sub := filepath.Join(dir, "dir")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(full, make([]byte, 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(full, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what, path, hex string
		size            uint64
		want            bool
	}{
		{"a blob of the row's size", full, hex, 1000, true},
		{"a blob of a row whose size is unknown", full, hex, 0, true},
		{"a blob larger than the row's size", full, hex, 900, true},
		{"a blob smaller than the row's size", full, hex, 1001, false},
		{"an empty blob of non-empty content, size unknown", empty, hex, 0, false},
		{"an empty blob of a row with a size", empty, hex, 5, false},
		{"an empty blob of empty content", empty, emptySHA256, 0, true},
		{"an empty blob of empty content, upper-case hex", empty, strings.ToUpper(emptySHA256), 0, true},
		{"a symlink to a full blob", link, hex, 1000, true},
		{"a missing blob", filepath.Join(dir, "none"), hex, 0, false},
		{"a directory", sub, hex, 0, false},
		{"no path", "", hex, 0, false},
	} {
		if got := UsableBlob(c.path, c.hex, c.size); got != c.want {
			t.Errorf("%s: UsableBlob = %v, want %v", c.what, got, c.want)
		}
	}
}

func TestSafeFilename(t *testing.T) {
	if got := SafeFilename("a\"b\\c/d\r\ne\x01f.pdf"); got != "abcdef.pdf" {
		t.Errorf("got %q", got)
	}
	if got := SafeFilename("Résumé 2026.pdf"); got != "Résumé 2026.pdf" {
		t.Errorf("got %q", got)
	}
}

func TestViewInline(t *testing.T) {
	for _, ty := range []string{"photo", "video", "audio", "voice", "animation", "sticker"} {
		if !ViewInline(ty) {
			t.Errorf("%s not inline", ty)
		}
	}
	for _, ty := range []string{"document", "unknown", ""} {
		if ViewInline(ty) {
			t.Errorf("%s inline", ty)
		}
	}
}

func TestContentType(t *testing.T) {
	for name, want := range map[string]string{
		"x.jpg":       "image/jpeg",
		"x.JPG":       "image/jpeg",
		"a/b/x.mp4":   "video/mp4",
		"x.webm":      "video/webm",
		"x.oga":       "audio/ogg",
		"x.txt":       "text/plain; charset=utf-8",
		"x.tgs":       "application/octet-stream",
		"noext":       "application/octet-stream",
		"report.pdf":  "application/pdf",
		"dir.v1/blob": "application/octet-stream",
	} {
		if got := ContentType(name); got != want {
			t.Errorf("ContentType(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestParseFetchRange(t *testing.T) {
	for _, c := range []struct {
		h    string
		size uint64
		want FetchRange
	}{
		{"", 100, FetchRange{}},
		{"items=0-5", 100, FetchRange{}},
		{"bytes=10-19", 100, FetchRange{10, 10}},
		{"bytes=10-19", 0, FetchRange{10, 10}},
		{"bytes=10-", 0, FetchRange{10, 0}},
		{"bytes=10-19,30-39", 100, FetchRange{10, 10}},
		{"bytes=19-10", 100, FetchRange{}},
		{"bytes=-30", 100, FetchRange{70, 30}},
		{"bytes=-300", 100, FetchRange{0, 100}},
		// A suffix range needs the size.
		{"bytes=-30", 0, FetchRange{}},
		{"bytes=-0", 100, FetchRange{}},
		{"bytes=", 100, FetchRange{}},
		// Past the end is the daemon's to refuse (416).
		{"bytes=500-", 100, FetchRange{500, 0}},
	} {
		if got := ParseFetchRange(c.h, c.size); got != c.want {
			t.Errorf("ParseFetchRange(%q, %d) = %+v, want %+v", c.h, c.size, got, c.want)
		}
	}
}

func TestPolicy(t *testing.T) {
	p := Policy{Enabled: true, StoreCap: 1000}
	for _, c := range []struct {
		size     uint64
		signedIn bool
		via      Via
		want     Decision
	}{
		{999, false, ViaLink, Allowed},
		{0, false, ViaLink, Allowed}, // unknown size counts as small
		{1000, false, ViaLink, NeedsSession},
		{1000, true, ViaLink, Allowed},
		// A page view links small files only, signed in or not.
		{999, false, ViaPage, Allowed},
		{999, true, ViaPage, Allowed},
		{0, true, ViaPage, Allowed},
		{1000, false, ViaPage, NeedsSession},
		{1000, true, ViaPage, OnRequest},
		// The action fetches any size for a signed-in request.
		{1000, true, ViaAction, Allowed},
		{999, true, ViaAction, Allowed},
		{1000, false, ViaAction, NeedsSession},
	} {
		if got := p.MayFetch(c.size, c.signedIn, c.via); got != c.want {
			t.Errorf("MayFetch(%d, %v, %v) = %v, want %v", c.size, c.signedIn, c.via, got, c.want)
		}
	}
	for _, v := range []Via{ViaLink, ViaPage, ViaAction} {
		if (Policy{Enabled: true}).MayFetch(1<<40, false, v) != Allowed {
			t.Error("no cap: every file is small")
		}
		if (Policy{StoreCap: 1000}).MayFetch(1, true, v) != Off {
			t.Error("off without the daemon API")
		}
	}
}

func TestInsideTDLibDir(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	td := filepath.Join(data, "tdlib")
	other := filepath.Join(data, "tdlib-other")
	for _, d := range []string{filepath.Join(td, "videos"), other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	good := filepath.Join(td, "videos", "file_1.mp4")
	write(good)
	write(filepath.Join(other, "f"))
	write(filepath.Join(base, "secret"))
	if err := os.Symlink(filepath.Join(base, "secret"), filepath.Join(td, "videos", "link")); err != nil {
		t.Fatal(err)
	}

	root := TDLibDir(data, "")
	if root != td {
		t.Fatalf("TDLibDir = %q, want %q", root, td)
	}
	if p, ok := InsideTDLibDir(root, good); !ok || p != good {
		t.Errorf("good path refused: %q %v", p, ok)
	}
	for _, p := range []string{
		filepath.Join(td, "videos", "..", "..", "..", "secret"),
		filepath.Join(td, "videos", "link"), // a symlink out
		filepath.Join(other, "f"),           // a sibling with the prefix
		td,                                  // the directory itself
		filepath.Join(td, "videos"),         // not a regular file
		filepath.Join(td, "missing"),
		"videos/file_1.mp4", // relative
		"",
	} {
		if q, ok := InsideTDLibDir(root, p); ok {
			t.Errorf("%q accepted as %q", p, q)
		}
	}
	if _, ok := InsideTDLibDir("", good); ok {
		t.Error("accepted without TG_DATA_DIR")
	}
	if TDLibDir("", "") != "" {
		t.Error("TDLibDir of an empty TG_DATA_DIR")
	}
}

// TDLibDir follows TG_TDLIB_FILES_DIR when it is set, resolving a
// relative one against the working directory as the daemon does, and
// falls back to <TG_DATA_DIR>/tdlib.
func TestTDLibDirFilesDir(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	files := filepath.Join(base, "storage", "tdlib")
	if err := os.MkdirAll(files, 0o700); err != nil {
		t.Fatal(err)
	}
	// A symlink to the files directory resolves to it.
	link := filepath.Join(base, "files-link")
	if err := os.Symlink(files, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ data, files, want string }{
		{data, "", filepath.Join(data, "tdlib")},
		{data, files, files},
		{"", files, files},
		{data, link, files},
		{data, filepath.Join(files, "..", "tdlib"), files},
		// Not created yet: the daemon creates it at start.
		{data, filepath.Join(base, "new", "td"), filepath.Join(base, "new", "td")},
	} {
		if got := TDLibDir(c.data, c.files); got != c.want {
			t.Errorf("TDLibDir(%q, %q) = %q, want %q", c.data, c.files, got, c.want)
		}
	}

	// Relative to the working directory, the repository root in the
	// containers.
	t.Chdir(base)
	if got := TDLibDir("data", "storage/tdlib"); got != files {
		t.Errorf("relative TG_TDLIB_FILES_DIR: %q, want %q", got, files)
	}
	if got := TDLibDir("data", ""); got != filepath.Join(data, "tdlib") {
		t.Errorf("relative TG_DATA_DIR: %q, want %q", got, filepath.Join(data, "tdlib"))
	}

	// A partial file is accepted under the files directory only, not
	// under the old <TG_DATA_DIR>/tdlib.
	root := TDLibDir(data, files)
	inFiles := filepath.Join(files, "f.mp4")
	old := filepath.Join(data, "tdlib", "f.mp4")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{inFiles, old} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := InsideTDLibDir(root, inFiles); !ok {
		t.Error("a file in TG_TDLIB_FILES_DIR refused")
	}
	if _, ok := InsideTDLibDir(root, old); ok {
		t.Error("a file in <TG_DATA_DIR>/tdlib accepted with TG_TDLIB_FILES_DIR set")
	}
}

func TestDocumentPreview(t *testing.T) {
	for _, c := range []struct{ ext, render, ctype string }{
		{"png", RenderImage, "image/png"},
		{"JPG", RenderImage, "image/jpeg"},
		{"svg", RenderImage, "image/svg+xml"},
		{"ico", RenderImage, "image/vnd.microsoft.icon"},
		{"mp4", RenderVideo, "video/mp4"},
		{"mov", RenderVideo, "video/quicktime"},
		{"opus", RenderAudio, "audio/ogg"},
		{"flac", RenderAudio, "audio/flac"},
		{"pdf", RenderPDF, "application/pdf"},
		// Text whatever its own type, html and script included.
		{"log", RenderText, "text/plain; charset=utf-8"},
		{"html", RenderText, "text/plain; charset=utf-8"},
		{"HTM", RenderText, "text/plain; charset=utf-8"},
		{"js", RenderText, "text/plain; charset=utf-8"},
		{"xml", RenderText, "text/plain; charset=utf-8"},
		{"ts", RenderText, "text/plain; charset=utf-8"},
		{"zip", RenderFile, "application/zip"},
		{"xhtml", RenderFile, "application/xhtml+xml; charset=utf-8"},
		{"", RenderFile, "application/octet-stream"},
	} {
		if got := DocumentRender(c.ext); got != c.render {
			t.Errorf("DocumentRender(%q) = %q, want %q", c.ext, got, c.render)
		}
		if got := PreviewType(c.ext); got != c.ctype {
			t.Errorf("PreviewType(%q) = %q, want %q", c.ext, got, c.ctype)
		}
	}
	for ctype, want := range map[string]bool{
		"image/jpeg": true, "image/svg+xml": true, "text/plain; charset=utf-8": true,
		"application/octet-stream": true, "application/xml; charset=utf-8": true,
		"video/mp4": false, "VIDEO/webm": false, "audio/ogg": false,
		"application/pdf": false, " application/PDF ; x=y": false,
	} {
		if SandboxedType(ctype) != want {
			t.Errorf("SandboxedType(%q) = %v", ctype, !want)
		}
	}
	for in, want := range map[string]string{
		"text/html; charset=utf-8":             "text/plain; charset=utf-8",
		"application/xhtml+xml; charset=utf-8": "text/plain; charset=utf-8",
		"image/svg+xml":                        "image/svg+xml",
		"image/jpeg":                           "image/jpeg",
	} {
		if got := InlineType(in); got != want {
			t.Errorf("InlineType(%q) = %q, want %q", in, got, want)
		}
	}
}
