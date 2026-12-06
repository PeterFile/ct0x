//go:build unix

package artifactfs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func TestReadVersionPagePreservesUTF8AndBinary(t *testing.T) {
	const step = 128 << 10
	s, _, _ := fixture(t, 4<<20)
	ctx := context.Background()
	prefix := strings.Repeat("a", (32<<10)-1) + "🌾"
	content := prefix + strings.Repeat("b", step-1-len(prefix)) + "😀" + strings.Repeat("汉字🌾\n", 100000) + "末页"
	binary := strings.Repeat("b", (1<<20)+17) + "\x00\xff"
	for _, item := range []struct {
		name, input, encoding string
	}{
		{"text", content, "utf-8"}, {"binary", binary, "base64"},
	} {
		t.Run(item.name, func(t *testing.T) {
			blob, err := s.Put(strings.NewReader(item.input))
			must(t, err)
			version := domain.ArtifactVersion{BlobHash: blob.Hash, Size: blob.Size}
			must(t, s.ValidateVersion(ctx, version))
			var output bytes.Buffer
			for offset := int64(0); offset < version.Size; {
				page, err := s.ReadVersionPage(ctx, version, offset, step, false)
				must(t, err)
				if page.Encoding != item.encoding || len(page.Data) == 0 || len(page.Data) > step {
					t.Fatalf("incorrect page encoding %q and size %d at offset %d", page.Encoding, len(page.Data), offset)
				}
				if item.encoding == "utf-8" && (!utf8.Valid(page.Data) || (offset == 0 && len(page.Data) != step-1)) {
					t.Fatalf("text page split a codepoint at offset %d (size %d)", offset, len(page.Data))
				}
				output.Write(page.Data)
				offset += int64(len(page.Data))
			}
			if output.String() != item.input || digest(output.String()) != version.BlobHash {
				t.Fatal("reassembled pages differ from the pinned blob")
			}
			for _, input := range []struct {
				offset int64
				length int
				force  bool
			}{{step - 1, 1, false}, {step, 5, false}, {0, 7, true}} {
				page, err := s.ReadVersionPage(ctx, version, input.offset, input.length, input.force)
				must(t, err)
				want := item.input[input.offset : input.offset+int64(input.length)]
				if page.Encoding != "base64" || string(page.Data) != want {
					t.Fatalf("forced or non-rune-aligned page lost bytes: %+v -> %+v", input, page)
				}
			}
			last, err := s.ReadVersionPage(ctx, version, version.Size, step, false)
			must(t, err)
			if len(last.Data) != 0 {
				t.Fatalf("read beyond EOF: %q", last.Data)
			}
		})
	}
}

func TestReadVersionPageVerifiesWholeBlobAndDescriptorSize(t *testing.T) {
	s, _, dir := fixture(t, 4096)
	ctx := context.Background()
	blob, err := s.Put(strings.NewReader("original"))
	must(t, err)
	version := domain.ArtifactVersion{BlobHash: blob.Hash, Size: blob.Size}
	for _, invalid := range []int64{-1, version.Size + 1} {
		if _, err := s.ReadVersionPage(ctx, version, invalid, 2, false); !errors.Is(err, ErrRange) {
			t.Fatalf("invalid offset %d: %v", invalid, err)
		}
	}
	wrong := version
	wrong.Size--
	if err := s.ValidateVersion(ctx, wrong); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong size at admission: %v", err)
	}
	if _, err := s.ReadVersionPage(ctx, wrong, 0, 2, false); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong size when reading: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.ValidateVersion(canceled, version); !errors.Is(err, context.Canceled) || errors.Is(err, ErrCorrupt) {
		t.Fatalf("admission cancellation: %v", err)
	}
	if _, err := s.ReadVersionPage(canceled, version, 0, 2, false); !errors.Is(err, context.Canceled) || errors.Is(err, ErrCorrupt) {
		t.Fatalf("read cancellation: %v", err)
	}
	file := filepath.Join(dir, blob.Hash)
	must(t, os.Chmod(file, 0600))
	must(t, os.WriteFile(file, []byte("originak"), 0600))
	if err := s.ValidateVersion(ctx, version); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("same-size corruption at admission: %v", err)
	}
	if page, err := s.ReadVersionPage(ctx, version, 0, 2, false); !errors.Is(err, ErrCorrupt) || len(page.Data) != 0 {
		t.Fatalf("same-size corruption outside the requested range yielded data: %+v %v", page, err)
	}
}

func TestConflictPreservesThreeImmutableVersionsAndDiff(t *testing.T) {
	s, _, _ := fixture(t, 4096)
	version := func(id, content string) domain.ArtifactVersion {
		t.Helper()
		blob, err := s.Put(strings.NewReader(content))
		must(t, err)
		return domain.ArtifactVersion{ID: domain.ID(id), ArtifactID: "document", BlobHash: blob.Hash, Size: blob.Size}
	}
	base := version("a", "shared\noriginal\n")
	current := version("b", "shared\naccepted\n")
	conflict := version("c", "shared\nother proposal")
	conflict.ExpectedVersionID, conflict.ObservedVersionID = base.ID, current.ID
	for _, item := range []struct {
		version domain.ArtifactVersion
		content string
	}{
		{base, "shared\noriginal\n"}, {current, "shared\naccepted\n"}, {conflict, "shared\nother proposal"},
	} {
		got, err := s.ReadVersion(item.version)
		if err != nil || got.Content != item.content || got.Version != item.version || got.Encoding != "utf-8" {
			t.Fatalf("read %+v: %+v %v", item, got, err)
		}
	}
	diff, err := s.DiffVersions(current, conflict)
	if err != nil || diff.BaseVersionID != current.ID || diff.VersionID != conflict.ID || !strings.Contains(diff.Diff, "-accepted\n+other proposal\n") || strings.Contains(diff.Diff, "-shared") {
		t.Fatalf("diff=%+v %v", diff, err)
	}
	wrongSize := current
	wrongSize.Size++
	if _, err := s.ReadVersion(wrongSize); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("mismatched size=%v", err)
	}
	binary := version("d", "\xff\x00")
	data, err := s.ReadVersion(binary)
	if err != nil || data.Content != "/wA=" || data.Encoding != "base64" {
		t.Fatalf("binary=%+v %v", data, err)
	}
}
