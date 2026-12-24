package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func shaOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestWalkManifest(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "index.html"), "<h1>hi</h1>")
	writeTestFile(t, filepath.Join(root, "assets", "app.js"), "console.log(1)")
	writeTestFile(t, filepath.Join(root, "assets", "style.css"), "body{}")
	writeTestFile(t, filepath.Join(root, ".hidden", "secret.txt"), "nope")
	writeTestFile(t, filepath.Join(root, ".DS_Store"), "nope")
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "index.html"), filepath.Join(root, "link.html")); err != nil {
		t.Fatal(err)
	}

	m, err := WalkManifest(root, WalkOptions{SkipHidden: true})
	if err != nil {
		t.Fatalf("WalkManifest: %v", err)
	}
	want := []FileEntry{
		{Path: "assets/app.js", SHA256: shaOf("console.log(1)"), Size: 14, MIME: "text/javascript; charset=utf-8"},
		{Path: "assets/style.css", SHA256: shaOf("body{}"), Size: 6, MIME: "text/css; charset=utf-8"},
		{Path: "index.html", SHA256: shaOf("<h1>hi</h1>"), Size: 11, MIME: "text/html; charset=utf-8"},
	}
	if len(m) != len(want) {
		t.Fatalf("got %d entries, want %d: %+v", len(m), len(want), m)
	}
	for i, w := range want {
		if m[i].Path != w.Path || m[i].SHA256 != w.SHA256 || m[i].Size != w.Size {
			t.Errorf("entry %d = %+v, want %+v", i, m[i], w)
		}
		if !strings.HasPrefix(m[i].MIME, strings.Split(w.MIME, ";")[0]) {
			t.Errorf("entry %d MIME = %q, want prefix %q", i, m[i].MIME, w.MIME)
		}
	}
	if m.Hash() != m.Hash() || len(m.Hash()) != 64 {
		t.Errorf("invalid manifest hash %q", m.Hash())
	}
}

func TestWalkManifestMaxFileBytes(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "big.bin"), strings.Repeat("x", 128))
	_, err := WalkManifest(root, WalkOptions{SkipHidden: true, MaxFileBytes: 64})
	if err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected limit error, got %v", err)
	}
}

func TestValidateRelPath(t *testing.T) {
	good := []string{"index.html", "a/b/c.png", "assets/app-1.2.js"}
	for _, p := range good {
		if err := ValidateRelPath(p); err != nil {
			t.Errorf("ValidateRelPath(%q) = %v, want nil", p, err)
		}
	}
	bad := []string{"", "/abs.html", "../escape", "a/../b", `a\b`, "a//b", ".", "./a", ".git/config", "foo\x00bar", "a..b"}
	for _, p := range bad {
		if err := ValidateRelPath(p); err == nil {
			t.Errorf("ValidateRelPath(%q) = nil, want error", p)
		}
	}
}

func TestHashFileStreaming(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "large.bin")
	// 1 MiB streamed through a 64 KiB buffer.
	data := strings.Repeat("spaces-content-addressing\n", 1<<15)
	writeTestFile(t, p, data)
	sha, size, err := HashFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(len(data)) || sha != shaOf(data) {
		t.Fatalf("size=%d sha=%s, want %d %s", size, sha, len(data), shaOf(data))
	}
}

func TestCompare(t *testing.T) {
	remote := Manifest{
		{Path: "keep.html", SHA256: "aaa", Size: 1},
		{Path: "change.html", SHA256: "bbb", Size: 2},
		{Path: "gone.html", SHA256: "ccc", Size: 3},
	}
	local := Manifest{
		{Path: "keep.html", SHA256: "aaa", Size: 1},
		{Path: "change.html", SHA256: "ddd", Size: 4},
		{Path: "new.html", SHA256: "eee", Size: 5},
	}
	added, modified, deleted := Compare(remote, local)
	if len(added) != 1 || added[0].Path != "new.html" {
		t.Errorf("added = %+v", added)
	}
	if len(modified) != 1 || modified[0].Path != "change.html" {
		t.Errorf("modified = %+v", modified)
	}
	if len(deleted) != 1 || deleted[0].Path != "gone.html" {
		t.Errorf("deleted = %+v", deleted)
	}
}
