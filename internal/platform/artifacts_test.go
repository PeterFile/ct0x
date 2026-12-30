package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
)

type artifactTestStore struct {
	domain.Store
	reader domain.Reader
}

func (store artifactTestStore) View(_ context.Context, visit func(domain.Reader) error) error {
	return visit(store.reader)
}

type artifactTestReader struct {
	domain.Reader
	version domain.ArtifactVersion
}

func (r artifactTestReader) ArtifactFile(project, version domain.ID, resource string) (domain.ArtifactResource, error) {
	v := r.version
	if project == v.ProjectID && version == v.ID {
		if resource == "" {
			return domain.ArtifactResource{Path: v.Path, Size: v.Size, Digest: v.Digest, Chunks: v.Chunks}, nil
		}
		for _, f := range v.Resources {
			if f.Path == resource {
				return f, nil
			}
		}
	}
	return domain.ArtifactResource{}, domain.NotFound
}

func TestArtifactReadVerifiesRequestedChunksOnly(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	blobs, err := artifactfs.New(root, 40<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer blobs.Close()
	s := Service{blobs: blobs}
	ctx := t.Context()
	text := []byte("<script>local()</script>")
	input := make([]byte, 2*artifactChunkSize+650)
	for i := range input {
		input[i] = byte(i % 251)
	}
	main, err := s.storeArtifact(ctx, bytes.NewReader(text), int64(len(text)))
	if err != nil {
		t.Fatal(err)
	}
	clip, err := s.storeArtifact(ctx, bytes.NewReader(input), int64(len(input)))
	if err != nil {
		t.Fatal(err)
	}
	if clip.Digest != fmt.Sprintf("%x", sha256.Sum256(input)) {
		t.Fatalf("wrong full digest %s", clip.Digest)
	}
	clip.Path = "assets/video.mp4"
	s.db = artifactTestStore{reader: artifactTestReader{version: domain.ArtifactVersion{Scope: domain.Scope{ProjectID: "p", ChannelID: "c"}, ID: "v",
		Path: "index.html", Size: main.Size, Digest: main.Digest, Chunks: main.Chunks, Resources: []domain.ArtifactResource{clip}}}}
	assertRead := func(resource string, offset, length int64, want []byte) {
		t.Helper()
		got, err := s.ArtifactContent(ctx, "p", "v", resource)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = got.WriteRange(&out, offset, length)
		if err != nil || !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("wrong %q at %d: %d bytes, %v", resource, offset, out.Len(), err)
		}
	}
	assertRead("", 0, int64(len(text)), text)
	assertRead(clip.Path, 0, clip.Size, input)
	assertRead(clip.Path, artifactChunkSize-10, 32, input[artifactChunkSize-10:artifactChunkSize+22])
	if _, err = s.ArtifactContent(ctx, "other", "v", clip.Path); !errors.Is(err, domain.NotFound) {
		t.Fatal(err)
	}
	for _, path := range []string{"../assets/video.mp4", "assets/other.mp4", clip.Digest, "assets//video.mp4"} {
		if _, err := s.ArtifactContent(ctx, "p", "v", path); !errors.Is(err, domain.NotFound) {
			t.Fatalf("read outside manifest %s: %v", path, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "blobs", clip.Chunks[0].Hash)); err != nil {
		t.Fatal(err)
	}
	assertRead(clip.Path, clip.Size-32, 32, input[len(input)-32:])
	got, err := s.ArtifactContent(ctx, "p", "v", clip.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.WriteRange(io.Discard, 0, 1); err == nil {
		t.Fatal("missing block looked readable")
	}
	if err := got.WriteRange(io.Discard, clip.Size, 1); !errors.Is(err, domain.Invalid) {
		t.Fatal(err)
	}
}

func TestArtifactSizeEvidence(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	blobs, err := artifactfs.New(root, 40<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer blobs.Close()
	s := Service{blobs: blobs}
	for _, size := range []int64{0, 2, 4} {
		if _, err := s.storeArtifact(t.Context(), bytes.NewBufferString("abc"), size); !errors.Is(err, domain.PreconditionFailed) {
			t.Errorf("accepted mismatched size %d: %v", size, err)
		}
	}
	if _, err := s.storeArtifact(t.Context(), bytes.NewReader(nil), artifactSizeLimit+1); !errors.Is(err, artifactfs.ErrTooLarge) {
		t.Fatal(err)
	}
	empty, err := s.storeArtifact(t.Context(), bytes.NewReader(nil), 0)
	if err != nil || empty.Digest != fmt.Sprintf("%x", sha256.Sum256(nil)) {
		t.Fatalf("empty file %+v, %v", empty, err)
	}
}
