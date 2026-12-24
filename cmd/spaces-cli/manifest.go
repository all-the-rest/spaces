package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FileEntry matches the Spaces manifest entry format.
type FileEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	MIME   string `json:"mime,omitempty"`
}

type Manifest []FileEntry

type WalkOptions struct {
	// SkipHidden skips dotfiles and dot-directories (server validation rejects
	// paths starting with ".").
	SkipHidden bool
	// MaxFileBytes, when > 0, rejects individual files above this size.
	MaxFileBytes int64
}

// ValidateRelPath enforces the same relative-path rules as core.NormalizePath,
// plus the "no leading dot segment" rule from core.ValidateProject.
func ValidateRelPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, "..") || strings.ContainsRune(p, '\x00') {
		return fmt.Errorf("unsafe path %q", p)
	}
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return fmt.Errorf("unsafe path %q", p)
		}
	}
	return nil
}

// HashFile streams a file through SHA-256 without loading it fully into memory.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 64*1024)
	n, err := io.CopyBuffer(h, f, buf)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// WalkManifest walks root and returns a sorted manifest of relative slash paths,
// SHA-256 hashes and sizes. Symlinks and other non-regular entries are skipped.
func WalkManifest(root string, opts WalkOptions) (Manifest, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	var m Manifest
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		name := d.Name()
		if opts.SkipHidden && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // never follow symlinks outside the directory tree
		}
		if err := ValidateRelPath(rel); err != nil {
			return err
		}
		if opts.MaxFileBytes > 0 {
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if fi.Size() > opts.MaxFileBytes {
				return fmt.Errorf("%s: %d bytes exceeds limit of %d bytes", rel, fi.Size(), opts.MaxFileBytes)
			}
		}
		sha, size, err := HashFile(path)
		if err != nil {
			return fmt.Errorf("hash %s: %w", rel, err)
		}
		mt := mime.TypeByExtension(filepath.Ext(rel))
		if mt == "" {
			mt = "application/octet-stream"
		}
		m = append(m, FileEntry{Path: rel, SHA256: sha, Size: size, MIME: mt})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(m, func(i, j int) bool { return m[i].Path < m[j].Path })
	return m, nil
}

// Hash returns the deterministic SHA-256 of the JSON-encoded manifest,
// matching core.Manifest.Hash on the server.
func (m Manifest) Hash() string {
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (m Manifest) Find(path string) (FileEntry, bool) {
	for _, e := range m {
		if e.Path == path {
			return e, true
		}
	}
	return FileEntry{}, false
}

func (m Manifest) TotalBytes() int64 {
	var total int64
	for _, e := range m {
		total += e.Size
	}
	return total
}

// Compare computes path-level changes between a remote manifest and local files.
func Compare(remote, local Manifest) (added, modified, deleted Manifest) {
	r := map[string]FileEntry{}
	for _, e := range remote {
		r[e.Path] = e
	}
	l := map[string]FileEntry{}
	for _, e := range local {
		l[e.Path] = e
	}
	for _, e := range local {
		old, ok := r[e.Path]
		switch {
		case !ok:
			added = append(added, e)
		case old.SHA256 != e.SHA256:
			modified = append(modified, e)
		}
	}
	for _, e := range remote {
		if _, ok := l[e.Path]; !ok {
			deleted = append(deleted, e)
		}
	}
	return added, modified, deleted
}
