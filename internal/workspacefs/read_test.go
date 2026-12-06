//go:build unix

package workspacefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const fixtureByteBudget = 64 * 1024

func readFixtureBytes(ctx context.Context, root *Root, name string) (ByteSnapshot, error) {
	snapshot, exists, err := root.ObserveBytes(ctx, name, fixtureByteBudget)
	if !exists && err == nil {
		err = os.ErrNotExist
	}
	return snapshot, err
}

func digest(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func assertDisk(t testing.TB, path, text string, mode os.FileMode) {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	if string(data) != text || digest(string(data)) != digest(text) {
		t.Fatalf("disk bytes = %q, want %q", data, text)
	}
	if got := trustedInfo(t, path).Mode().Perm(); got != mode {
		t.Fatalf("disk mode = %o, want %o", got, mode)
	}
}

func TestReadObservation(t *testing.T) {
	r, path := fixture(t)
	must(t, os.Mkdir(filepath.Join(path, "sub"), 0700))
	file := filepath.Join(path, "sub", "文档.txt")
	must(t, os.WriteFile(file, []byte("hello 世界\n"), 0640))
	must(t, os.Chmod(file, 0640))
	got, err := readFixtureBytes(context.Background(), r, "sub/文档.txt")
	must(t, err)
	const want = "hello 世界\n"
	if string(got.Data) != want || got.SHA256 != digest(want) || got.Mode != 0640 || got.Revision == "" {
		t.Fatalf("observation = %+v", got)
	}
	assertDisk(t, file, want, 0640)
}

func TestReadByteBounds(t *testing.T) {
	r, path := fixture(t)
	for _, tc := range []struct {
		name, text string
		want       error
	}{
		{"empty", "", nil},
		{"exact", strings.Repeat("界", fixtureByteBudget/3) + "a", nil},
		{"over", strings.Repeat("x", fixtureByteBudget+1), ErrTooLarge},
		{"binary", "\xff", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			must(t, os.WriteFile(filepath.Join(path, tc.name), []byte(tc.text), 0600))
			got, err := readFixtureBytes(context.Background(), r, tc.name)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Read = %v, want %v", err, tc.want)
			}
			if tc.want == nil && (string(got.Data) != tc.text || got.SHA256 != digest(tc.text)) {
				t.Fatalf("incorrect observation: %+v", got)
			}
			if tc.want != nil && got.Data != nil {
				t.Fatal("failed read exposed a partial observation")
			}
		})
	}
}

func TestReadRejectsPathsAndNonRegular(t *testing.T) {
	r, path := fixture(t)
	must(t, os.WriteFile(filepath.Join(path, "ok"), []byte("ok"), 0600))
	for _, name := range []string{"", ".", "../ok", "a/../ok", "/ok", "./ok", "a//ok", "ok/", "a\\ok", "a\x00b", "\xff"} {
		if _, err := readFixtureBytes(context.Background(), r, name); !errors.Is(err, ErrPath) {
			t.Errorf("Read(%q) = %v, want ErrPath", name, err)
		}
	}
	must(t, os.Mkdir(filepath.Join(path, "dir"), 0700))
	must(t, syscall.Mkfifo(filepath.Join(path, "pipe"), 0600))
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0600))
	must(t, os.Symlink(outside, filepath.Join(path, "escape")))
	must(t, os.Symlink("ok", filepath.Join(path, "alias")))
	for _, name := range []string{"dir", "pipe", "alias", "escape/secret"} {
		if got, err := readFixtureBytes(context.Background(), r, name); err == nil || got.Data != nil {
			t.Errorf("unsafe Read(%q) = %+v, %v", name, got, err)
		}
	}
	if _, err := readFixtureBytes(context.Background(), r, "missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing read = %v", err)
	}
}

func TestListBoundedDirectory(t *testing.T) {
	r, path := fixture(t)
	entries, err := r.List(context.Background(), ".", DirectoryQuery{})
	must(t, err)
	if len(entries.Items) != 0 {
		t.Fatalf("empty directory = %v", entries)
	}
	for i := MaxEntries - 1; i >= 0; i-- {
		must(t, os.WriteFile(filepath.Join(path, fmt.Sprintf("%03d", i)), []byte("x"), 0600))
	}
	entries, err = r.List(context.Background(), ".", DirectoryQuery{})
	must(t, err)
	if len(entries.Items) != MaxEntries {
		t.Fatalf("list size = %d", len(entries.Items))
	}
	for i, entry := range entries.Items {
		if entry.Name != fmt.Sprintf("%03d", i) || !entry.Mode.IsRegular() || entry.Size != 1 {
			t.Fatalf("entry %d = %+v", i, entry)
		}
	}
	must(t, os.Mkdir(filepath.Join(path, "extra"), 0700))
	first, err := r.List(context.Background(), ".", DirectoryQuery{})
	must(t, err)
	if len(first.Items) != MaxEntries || first.NextAfter != "199" {
		t.Fatalf("first page = %d items after %q", len(first.Items), first.NextAfter)
	}
	second, err := r.List(context.Background(), ".", DirectoryQuery{After: first.NextAfter, Revision: first.Revision})
	must(t, err)
	if len(second.Items) != 1 || second.Items[0].Name != "extra" || second.NextAfter != "" {
		t.Fatalf("last page = %+v", second)
	}
	must(t, os.Mkdir(filepath.Join(path, "new"), 0700))
	if _, err := r.List(context.Background(), ".", DirectoryQuery{After: first.NextAfter, Revision: first.Revision}); !errors.Is(err, ErrConflict) {
		t.Fatalf("continuation after directory mutation = %v", err)
	}
	must(t, os.Symlink(t.TempDir(), filepath.Join(path, "extra", "link")))
	entries, err = r.List(context.Background(), "extra", DirectoryQuery{})
	must(t, err)
	if len(entries.Items) != 1 || entries.Items[0].Mode&os.ModeSymlink == 0 {
		t.Fatalf("list followed symlink: %+v", entries)
	}
	for _, name := range []string{"", "../", "extra/link"} {
		if _, err := r.List(context.Background(), name, DirectoryQuery{}); err == nil {
			t.Fatalf("unsafe List(%q) accepted", name)
		}
	}
}

func TestReadRootIdentityAndCancellation(t *testing.T) {
	for _, kind := range []string{"replaced", "handle_closed", "closed", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "root")
			must(t, os.Mkdir(path, 0700))
			must(t, os.WriteFile(filepath.Join(path, "file"), []byte("old"), 0600))
			r, err := Open(path, trustedInfo(t, path))
			must(t, err)
			defer r.Close()
			ctx := context.Background()
			want := ErrRootChanged
			switch kind {
			case "replaced":
				must(t, os.Rename(path, path+"-old"))
				must(t, os.Mkdir(path, 0700))
				must(t, os.WriteFile(filepath.Join(path, "file"), []byte("new"), 0600))
			case "handle_closed":
				must(t, r.root.Close())
			case "closed":
				must(t, r.Close())
				want = ErrClosed
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			}
			if got, err := readFixtureBytes(ctx, r, "file"); !errors.Is(err, want) || got.Data != nil {
				t.Errorf("Read = %+v, %v, want %v", got, err, want)
			}
			if got, err := r.List(ctx, ".", DirectoryQuery{}); !errors.Is(err, want) || len(got.Items) != 0 {
				t.Errorf("List = %v, %v, want %v", got, err, want)
			}
		})
	}
}
