package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

var (
	ErrHashMismatch = errors.New("blob hash mismatch")
	ErrTooLarge     = errors.New("file exceeds size limit")
	ErrNotFound     = errors.New("blob not found")
)

// Store is an immutable, content-addressed SHA-256 file store.
// All operations stream; memory usage is independent of file size.
type Store struct {
	root    string // <dataDir>/blobs
	tmpDir  string // <dataDir>/tmp
	maxSize int64
}

func New(dataDir string, maxSize int64) (*Store, error) {
	root := filepath.Join(dataDir, "blobs")
	tmp := filepath.Join(dataDir, "tmp")
	for _, dir := range []string{root, tmp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return &Store{root: root, tmpDir: tmp, maxSize: maxSize}, nil
}

func (s *Store) Path(sha string) string {
	if len(sha) < 2 {
		return ""
	}
	return filepath.Join(s.root, sha[:2], sha)
}

func validSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil
}

// Put streams r into an atomic blob and returns its SHA-256 and size.
// If expectedSHA is non-empty and differs, the temporary file is discarded.
func (s *Store) Put(r io.Reader, expectedSHA string) (string, int64, error) {
	return s.putLimit(r, expectedSHA, s.maxSize)
}

func (s *Store) putLimit(r io.Reader, expectedSHA string, max int64) (string, int64, error) {
	if expectedSHA != "" && !validSHA(expectedSHA) {
		return "", 0, fmt.Errorf("invalid expected sha256")
	}
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", 0, err
	}
	tmpPath := filepath.Join(s.tmpDir, "upload-"+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		f.Close()
		os.Remove(tmpPath)
	}()

	h := sha256.New()
	limit := max
	if limit <= 0 {
		limit = 1 << 62
	}
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if err != nil {
		return "", 0, err
	}
	if n > limit {
		return "", 0, ErrTooLarge
	}
	sha := hex.EncodeToString(h.Sum(nil))
	if expectedSHA != "" && sha != expectedSHA {
		return "", 0, ErrHashMismatch
	}
	if err := f.Sync(); err != nil {
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	dst := s.Path(sha)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", 0, err
	}
	if _, err := os.Stat(dst); err == nil {
		return sha, n, nil // already present: deduplicated, temp removed by defer
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		if _, statErr := os.Stat(dst); statErr == nil {
			return sha, n, nil // concurrent writer won
		}
		return "", 0, err
	}
	return sha, n, nil
}

// Open returns a read-only handle to a blob. Caller must close it.
func (s *Store) Open(sha string) (*os.File, int64, error) {
	if !validSHA(sha) {
		return nil, 0, ErrNotFound
	}
	f, err := os.Open(s.Path(sha))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// Verify recomputes the SHA-256 of a stored blob in a streaming fashion.
func (s *Store) Verify(sha string) error {
	f, _, err := s.Open(sha)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sha {
		return ErrHashMismatch
	}
	return nil
}

// Delete removes an unreferenced blob.
func (s *Store) Delete(sha string) error {
	if !validSHA(sha) {
		return ErrNotFound
	}
	err := os.Remove(s.Path(sha))
	if os.IsNotExist(err) {
		return ErrNotFound
	}
	return err
}

// PhysicalStats reports the total on-disk size and number of unique blobs.
func (s *Store) PhysicalStats() (int64, int, error) {
	var bytes int64
	var count int
	err := filepath.WalkDir(s.root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		bytes += info.Size()
		count++
		return nil
	})
	return bytes, count, err
}

// CleanTemps removes abandoned temporary upload files older than maxAge.
func (s *Store) CleanTemps(maxAge time.Duration) (int, error) {
	entries, err := os.ReadDir(s.tmpDir)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(filepath.Join(s.tmpDir, e.Name())); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}
