package artifactfs

import (
	"bytes"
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

func TestKnownLengthBlobRespectsReadLimit(t *testing.T) {
	const block = 1 << 20
	s, _, dir := fixture(t, block)
	data := bytes.Repeat([]byte("abcdefgh"), block/4)
	source := bytes.NewReader(data)
	if _, err := s.Put(source); !errors.Is(err, ErrTooLarge) || source.Len() != block-1 {
		t.Fatalf("超大内容读取边界有误 %v 剩余 %d", err, source.Len())
	}
	assertFiles(t, dir, 0)
	source.Reset(data)
	if _, err := source.Seek(block, 0); err != nil {
		t.Fatal(err)
	}
	blob, err := s.Put(source)
	must(t, err)
	if blob.Size != block || blob.Hash != digest(string(data[block:])) {
		t.Fatalf("完整块身份错误 %+v", blob)
	}
	again, err := s.PutChunk(t.Context(), data[block:])
	must(t, err)
	if again != blob {
		t.Fatalf("重复块未使用同一身份 %+v", again)
	}
	assertRead(t, s, blob.Hash, string(data[block:]))
	assertFiles(t, dir, 1)
}
