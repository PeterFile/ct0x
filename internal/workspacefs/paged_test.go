//go:build unix

package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadChunkPreservesBytesAndRejectsStaleRevision(t *testing.T) {
	root, directory := fixture(t)
	body := bytes.Repeat([]byte{0, 8, 0xff, 0x11}, 100_000)
	filename := filepath.Join(directory, "large.bin")
	must(t, os.WriteFile(filename, body, 0600))
	ctx := context.Background()
	first, err := root.ReadChunk(ctx, "large.bin", 0, 120_000, "")
	must(t, err)
	if first.Size != int64(len(body)) || !bytes.Equal(first.Data, body[:120_000]) || first.Revision == "" {
		t.Fatalf("first chunk = %d bytes of %d, revision %q", len(first.Data), first.Size, first.Revision)
	}
	second, err := root.ReadChunk(ctx, "large.bin", 120_000, 300_000, first.Revision)
	must(t, err)
	if !bytes.Equal(second.Data, body[120_000:]) || second.Revision != first.Revision {
		t.Fatal("continuation changed bytes or revision")
	}
	prior, err := os.Stat(filename)
	must(t, err)
	body[0] = 0xff
	must(t, os.WriteFile(filename, body, 0600))
	must(t, os.Chtimes(filename, prior.ModTime(), prior.ModTime()))
	if got, err := root.ReadChunk(ctx, "large.bin", 120_000, 1, first.Revision); !errors.Is(err, ErrConflict) || got.Data != nil {
		t.Fatalf("continued after the file changed: %d bytes, %v", len(got.Data), err)
	}
}

func TestReadChunkRejectsSymlinksAndUnversionedContinuation(t *testing.T) {
	root, directory := fixture(t)
	external := filepath.Join(t.TempDir(), "outside")
	must(t, os.WriteFile(external, []byte("outside"), 0600))
	must(t, os.Symlink(external, filepath.Join(directory, "outside")))
	must(t, os.Symlink(filepath.Dir(external), filepath.Join(directory, "parent-alias")))
	for _, name := range []string{"outside", "parent-alias/outside", "../outside"} {
		if got, err := root.ReadChunk(context.Background(), name, 0, 64, ""); err == nil || got.Data != nil {
			t.Fatalf("unsafe chunk read for %q returned %d bytes, %v", name, len(got.Data), err)
		}
	}
	must(t, os.WriteFile(filepath.Join(directory, "plain"), []byte("abc"), 0600))
	if got, err := root.ReadChunk(context.Background(), "plain", 1, 1, ""); !errors.Is(err, ErrRange) || got.Data != nil {
		t.Fatalf("unversioned continuation returned %d bytes, %v", len(got.Data), err)
	}
}
