package workspacefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDarwinProjectInventoryReconcilesFileAndMetadata(t *testing.T) {
	root := nativeTestRoot(t, t.TempDir())
	if err := os.Mkdir(filepath.Join(root.Path, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	sample := filepath.Join(root.Path, "src", "sample")
	if err := os.WriteFile(sample, []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	capture := func() NativeInventory {
		t.Helper()
		inv, err := CaptureNativeInventory(t.Context(), nativeTestBinding, []NativeInventoryRoot{root})
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	first := capture()
	changes, err := CompareNativeInventory(first, capture())
	if err != nil || len(changes) != 0 {
		t.Fatalf("no-op comparison: %+v %v", changes, err)
	}
	if err := unix.Setxattr(sample, "com.example.workspace", []byte("value"), 0); err != nil {
		t.Fatal(err)
	}
	second := capture()
	changes, err = CompareNativeInventory(first, second)
	if err != nil || len(changes) != 1 || changes[0].Path != "src/sample" || changes[0].Before.MetadataSHA256 == changes[0].After.MetadataSHA256 || changes[0].Before.SHA256 != changes[0].After.SHA256 {
		t.Fatalf("metadata change: %+v %v", changes, err)
	}
	if err := os.WriteFile(sample, []byte("updated"), 0600); err != nil {
		t.Fatal(err)
	}
	changes, err = CompareNativeInventory(second, capture())
	if err != nil || !slices.ContainsFunc(changes, func(c NativeInventoryChange) bool { return c.Path == "src/sample" && c.Before.SHA256 != c.After.SHA256 }) {
		t.Fatalf("content change: %+v %v", changes, err)
	}
}

func TestDarwinProjectInventoryRejectsUnsupportedEvidence(t *testing.T) {
	root := nativeTestRoot(t, t.TempDir())
	outside := filepath.Join(t.TempDir(), "sentinel")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root.Path, "file")
	assertIncomplete := func(ctx context.Context, want error) {
		t.Helper()
		got, err := CaptureNativeInventory(ctx, nativeTestBinding, []NativeInventoryRoot{root})
		if got.data != nil || !errors.Is(err, want) || !errors.Is(err, ErrNativeInventoryIncomplete) {
			t.Fatalf("capture returned %+v %v, want %v", got, err, want)
		}
	}
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		if err := link(outside, path); err != nil {
			t.Fatal(err)
		}
		assertIncomplete(t.Context(), ErrNativeInventoryUnsupported)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(root.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	scanner := darwinInventory{ctx: t.Context(), device: st.Dev + 1}
	if err := scanner.scan(int(file.Fd()), ".", "file", 1); !errors.Is(err, ErrNativeInventoryUnsupported) {
		t.Fatalf("foreign volume accepted: %v", err)
	}
	if err := os.Truncate(path, nativeInventoryFile+1); err != nil {
		t.Fatal(err)
	}
	assertIncomplete(t.Context(), ErrNativeInventoryLimit)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	assertIncomplete(cancelled, context.Canceled)
	if err := os.Rename(root.Path, filepath.Join(t.TempDir(), "prior")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root.Path, 0700); err != nil {
		t.Fatal(err)
	}
	assertIncomplete(t.Context(), ErrRootChanged)
	if body, err := os.ReadFile(outside); err != nil || string(body) != "outside" {
		t.Fatal("sentinel changed")
	}
}
