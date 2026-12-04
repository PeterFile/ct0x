package workspacefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNativeInventoryKernelScopeAndChanges(t *testing.T) {
	ctx := context.Background()
	root := nativeTestRoot(t, t.TempDir())
	outside := filepath.Join(t.TempDir(), "outside")
	protected := filepath.Join(root.Path, "blocked")
	root.Protected = []string{"blocked"}
	file := filepath.Join(root.Path, "file")
	link := filepath.Join(root.Path, "link")
	mustNativeWrite(t, outside, "external")
	mustNativeWrite(t, protected, "protected")
	mustNativeWrite(t, file, "original")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	before := captureNativeTest(t, root)
	mustNativeWrite(t, outside, "updated external")
	mustNativeWrite(t, protected, "updated protected")
	after := captureNativeTest(t, root)
	if changes, err := CompareNativeInventory(before, after); err != nil || len(changes) != 0 {
		t.Fatalf("protected bytes affected inventory: %+v, %v", changes, err)
	}
	if err := unix.Setxattr(file, "user.workspace-test", []byte("metadata"), 0); err != nil {
		t.Fatal(err)
	}
	after = captureNativeTest(t, root)
	changes, err := CompareNativeInventory(before, after)
	if err != nil || len(changes) != 1 || changes[0].Path != "file" || changes[0].Before == nil || changes[0].After == nil ||
		changes[0].After.MetadataSHA256 == "" || changes[0].Before.SHA256 != changes[0].After.SHA256 {
		t.Fatalf("metadata-only change not witnessed: %+v, %v", changes, err)
	}
	mustNativeWrite(t, file, "edited")
	if err := os.Remove(protected); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("changed", link); err != nil {
		t.Fatal(err)
	}
	after = captureNativeTest(t, root)
	changes, err = CompareNativeInventory(before, after)
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string]NativeInventoryChange)
	for _, change := range changes {
		byPath[change.Path] = change
	}
	blocked := byPath["blocked"]
	if blocked.Before == nil || blocked.Before.Kind != "protected" || blocked.After != nil {
		t.Fatalf("protected deletion was not distinguished: %+v", blocked)
	}
	for _, name := range []string{"file", "link"} {
		c := byPath[name]
		if c.Before == nil || c.After == nil || c.Before.SHA256 == c.After.SHA256 {
			t.Fatalf("change to %s not witnessed: %+v", name, c)
		}
	}
	if err := os.Link(outside, filepath.Join(root.Path, "external-hardlink")); err != nil {
		t.Fatal(err)
	}
	if got, err := CaptureNativeInventory(ctx, nativeTestBinding, []NativeInventoryRoot{root}); got.data != nil || !errors.Is(err, ErrNativeInventoryUnsupported) {
		t.Fatalf("external hard link produced a complete receipt: %+v %v", got, err)
	}
}

func TestNativeInventoryRejectsReplacedRootsAndLimits(t *testing.T) {
	ctx := context.Background()
	root := nativeTestRoot(t, t.TempDir())
	captureNativeTest(t, root)
	file := filepath.Join(root.Path, "too-large")
	mustNativeWrite(t, file, "small")
	if err := os.Truncate(file, nativeInventoryFile+1); err != nil {
		t.Fatal(err)
	}
	if got, err := CaptureNativeInventory(ctx, nativeTestBinding, []NativeInventoryRoot{root}); got.data != nil || !errors.Is(err, ErrNativeInventoryLimit) {
		t.Fatalf("oversized sparse file produced complete evidence: %+v %v", got, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := CaptureNativeInventory(cancelled, nativeTestBinding, []NativeInventoryRoot{root}); got.data != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled capture produced complete evidence: %+v %v", got, err)
	}
	old := filepath.Join(t.TempDir(), "original")
	if err := os.Rename(root.Path, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := CaptureNativeInventory(ctx, nativeTestBinding, []NativeInventoryRoot{root}); got.data != nil || !errors.Is(err, ErrRootChanged) {
		t.Fatalf("replaced root produced complete evidence: %+v %v", got, err)
	}
}

func captureNativeTest(t *testing.T, root NativeInventoryRoot) NativeInventory {
	t.Helper()
	inventory, err := CaptureNativeInventory(context.Background(), nativeTestBinding, []NativeInventoryRoot{root})
	if err != nil {
		t.Fatal(err)
	}
	return inventory
}

func mustNativeWrite(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}
