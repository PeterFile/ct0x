package artifactfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPutChunkReusesOnlyVerifiedBytes(t *testing.T) {
	s, _, dir := fixture(t, 8)
	original, err := s.PutChunk(t.Context(), []byte("1234"))
	must(t, err)
	assertRead(t, s, original.Hash, "1234")
	stamp := time.Unix(1, 0)
	must(t, os.Chtimes(dir, stamp, stamp))
	reused, err := s.PutChunk(t.Context(), []byte("1234"))
	must(t, err)
	info, err := os.Stat(dir)
	must(t, err)
	if original != reused || !info.ModTime().Equal(stamp) {
		t.Fatalf("duplicate rewrote store %v %v %v", original, reused, info.ModTime())
	}
	assertFiles(t, dir, 1)
	path := filepath.Join(dir, original.Hash)
	must(t, os.Chmod(path, 0600))
	must(t, os.WriteFile(path, []byte("4321"), 0400))
	if _, err := s.PutChunk(t.Context(), []byte("1234")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corruption accepted: %v", err)
	}
	if _, err := s.PutChunk(t.Context(), []byte("123456789")); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.PutChunk(ctx, []byte("unused")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	assertFiles(t, dir, 1)
}
