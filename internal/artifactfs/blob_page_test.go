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
)

func TestReadBlobPagePreservesUTF8AndBinary(t *testing.T) {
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
			var output bytes.Buffer
			for offset := int64(0); offset < blob.Size; {
				page, err := s.ReadBlobPage(ctx, blob, offset, step, false)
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
			if output.String() != item.input || digest(output.String()) != blob.Hash {
				t.Fatal("reassembled pages differ from the pinned blob")
			}
			for _, input := range []struct {
				offset int64
				length int
				force  bool
			}{{step - 1, 1, false}, {step, 5, false}, {0, 7, true}} {
				page, err := s.ReadBlobPage(ctx, blob, input.offset, input.length, input.force)
				must(t, err)
				want := item.input[input.offset : input.offset+int64(input.length)]
				if page.Encoding != "base64" || string(page.Data) != want {
					t.Fatalf("forced or non-rune-aligned page lost bytes: %+v -> %+v", input, page)
				}
			}
			last, err := s.ReadBlobPage(ctx, blob, blob.Size, step, false)
			must(t, err)
			if len(last.Data) != 0 {
				t.Fatalf("read beyond EOF: %q", last.Data)
			}
		})
	}
}

func TestReadBlobPageVerifiesWholeBlobAndDescriptorSize(t *testing.T) {
	s, _, dir := fixture(t, 4096)
	ctx := context.Background()
	blob, err := s.Put(strings.NewReader("original"))
	must(t, err)
	for _, invalid := range []int64{-1, blob.Size + 1} {
		if _, err := s.ReadBlobPage(ctx, blob, invalid, 2, false); !errors.Is(err, ErrRange) {
			t.Fatalf("invalid offset %d: %v", invalid, err)
		}
	}
	wrong := blob
	wrong.Size--
	if _, err := s.ReadBlobPage(ctx, wrong, 0, 2, false); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong size when reading: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.ReadBlobPage(canceled, blob, 0, 2, false); !errors.Is(err, context.Canceled) || errors.Is(err, ErrCorrupt) {
		t.Fatalf("read cancellation: %v", err)
	}
	file := filepath.Join(dir, blob.Hash)
	must(t, os.Chmod(file, 0600))
	must(t, os.WriteFile(file, []byte("originak"), 0600))
	if page, err := s.ReadBlobPage(ctx, blob, 0, 2, false); !errors.Is(err, ErrCorrupt) || len(page.Data) != 0 {
		t.Fatalf("same-size corruption outside the requested range yielded data: %+v %v", page, err)
	}
}
