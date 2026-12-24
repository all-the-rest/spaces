package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
)

func benchApp(b *testing.B) (*App, Principal) {
	b.Helper()
	cfg, _ := config.Load()
	cfg.DataDir = b.TempDir()
	cfg.InactivityInterval = time.Hour
	a, err := New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { a.Close() })
	if _, err := a.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES('usr_admin','bench:admin','admin@example.test','Admin',1,'2026-01-01T00:00:00.000000000Z')`); err != nil {
		b.Fatal(err)
	}
	p := Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}}
	for _, s := range AllScopes() {
		p.Scopes[s] = true
	}
	return a, p
}

// zeroReader streams n bytes without allocating the payload.
type zeroReader struct{ remaining int64 }

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > z.remaining {
		p = p[:z.remaining]
	}
	for i := range p {
		p[i] = 'x'
	}
	z.remaining -= int64(len(p))
	return len(p), nil
}

func BenchmarkLargeFileStreaming(b *testing.B) {
	a, _ := benchApp(b)
	const size = 16 << 20
	h := sha256.Sum256(bytes.Repeat([]byte("x"), 4096))
	expected := hex.EncodeToString(h[:]) // not equal to 16MiB; blob Put validates only if expected given
	_ = expected
	b.SetBytes(size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sha, n, err := a.Blob.Put(&zeroReader{remaining: size}, "")
		if err != nil || n != size || len(sha) != 64 {
			b.Fatalf("put: %d %v", n, err)
		}
	}
}

func BenchmarkDeduplication(b *testing.B) {
	a, p := benchApp(b)
	pr, err := a.CreateProject(p, "all-the-rest", "dedup", "", "GREEN", "static", "")
	if err != nil {
		b.Fatal(err)
	}
	content := []byte("deduped content")
	sum := sha256.Sum256(content)
	sha := hex.EncodeToString(sum[:])
	if _, _, err := a.Blob.Put(bytes.NewReader(content), sha); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := a.WriteFiles(p, pr.ID, "patch", []FileInput{{Path: fmt.Sprintf("f-%d.txt", i), SHA256: sha, Size: int64(len(content))}}, ""); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	phys, count, _ := a.Blob.PhysicalStats()
	if count != 1 || phys != int64(len(content)) {
		b.Fatalf("dedup failed: %d blobs, %d bytes", count, phys)
	}
}

func BenchmarkProjectListing(b *testing.B) {
	a, p := benchApp(b)
	for i := 0; i < 100; i++ {
		if _, err := a.CreateProject(p, "all-the-rest", fmt.Sprintf("p-%03d", i), "", "GREEN", "static", ""); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		list, err := a.ListProjects(p, "all-the-rest", "", 50, 0)
		if err != nil || len(list) != 50 {
			b.Fatalf("list: %d %v", len(list), err)
		}
	}
}

func BenchmarkSnapshotCreation(b *testing.B) {
	a, p := benchApp(b)
	pr, err := a.CreateProject(p, "all-the-rest", "snap-bench", "", "GREEN", "static", "")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := a.WriteFiles(p, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte(fmt.Sprintf("<h1>%d</h1>", i))}}, ""); err != nil {
			b.Fatal(err)
		}
		if _, _, err := a.createSnapshotInternal(pr.ID, "manual", "bench", "", false); err != nil {
			b.Fatal(err)
		}
	}
}
