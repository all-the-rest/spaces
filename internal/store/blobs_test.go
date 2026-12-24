package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestPutDedupAndIntegrity(t *testing.T) {
	s, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("Spaces content-addressed storage")
	sum := sha256.Sum256(content)
	want := hex.EncodeToString(sum[:])

	sha1, n1, err := s.Put(bytes.NewReader(content), want)
	if err != nil || sha1 != want || n1 != int64(len(content)) {
		t.Fatalf("first put: %s %d %v", sha1, n1, err)
	}
	sha2, n2, err := s.Put(bytes.NewReader(content), "")
	if err != nil || sha2 != want || n2 != n1 {
		t.Fatalf("second put: %s %d %v", sha2, n2, err)
	}
	phys, count, err := s.PhysicalStats()
	if err != nil || count != 1 || phys != int64(len(content)) {
		t.Fatalf("physical stats: %d bytes, %d blobs, %v", phys, count, err)
	}
	if err := s.Verify(want); err != nil {
		t.Fatalf("verify: %v", err)
	}
	f, size, err := s.Open(want)
	if err != nil || size != int64(len(content)) {
		t.Fatalf("open: %v %d", err, size)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(got, content) {
		t.Fatal("content mismatch")
	}
}

func TestPutRejectsHashMismatchAndOversize(t *testing.T) {
	s, err := New(t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	wrong := hex.EncodeToString(make([]byte, 32))
	if _, _, err := s.Put(bytes.NewReader([]byte("abc")), wrong); err != ErrHashMismatch {
		t.Fatalf("expected hash mismatch, got %v", err)
	}
	if _, _, err := s.Put(bytes.NewReader(bytes.Repeat([]byte("x"), 9)), ""); err != ErrTooLarge {
		t.Fatalf("expected too large, got %v", err)
	}
	phys, count, err := s.PhysicalStats()
	if err != nil || count != 0 || phys != 0 {
		t.Fatalf("failed uploads left files: %d bytes %d blobs %v", phys, count, err)
	}
}

func TestConcurrentPutSameBlob(t *testing.T) {
	s, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("concurrent-dedup-"), 1024)
	sum := sha256.Sum256(content)
	want := hex.EncodeToString(sum[:])
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sha, _, err := s.Put(bytes.NewReader(content), want)
			if err != nil || sha != want {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent put: %v", err)
	}
	_, count, _ := s.PhysicalStats()
	if count != 1 {
		t.Fatalf("expected 1 physical blob, got %d", count)
	}
}

func TestCleanTemps(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(s.tmpDir, "abandoned")
	if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	n, err := s.CleanTemps(time.Minute)
	if err != nil || n != 1 {
		t.Fatalf("clean temps: %d %v", n, err)
	}
}
