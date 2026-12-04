//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

var nativeTestBinding = NativeInventoryBinding{TurnID: "turn", ScopeSHA256: strings.Repeat("a", 64), GenerationSHA256: strings.Repeat("b", 64)}

func nativeTestRoot(t *testing.T, path string) NativeInventoryRoot {
	t.Helper()
	root, key, _, err := ResolveRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	return NativeInventoryRoot{Path: root, ResourceKey: key}
}

func TestNativeInventoryDurableBindingAndCorruptReceipt(t *testing.T) {
	ctx := context.Background()
	dir := nativeTestRoot(t, t.TempDir()).Path
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root := nativeTestRoot(t, t.TempDir())
	data := nativeInventoryData{Version: nativeInventoryVersion, BootID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", Binding: nativeTestBinding, Roots: []nativeInventoryTree{
		{Root: root, Mount: 1, Entries: []NativeInventoryEntry{
			{Path: ".", Kind: "directory"}, {Path: "present", Kind: "protected"},
		}},
	}}
	before := NativeInventory{data: &data}
	ref, err := StoreNativeInventory(ctx, dir, before)
	if err != nil || ref.SHA256 == "" || ref.Size <= 0 {
		t.Fatalf("store returned %+v, %v", ref, err)
	}
	after, err := LoadNativeInventory(ctx, dir, ref, nativeTestBinding)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := CompareNativeInventory(before, after)
	if err != nil || len(changes) != 0 {
		t.Fatalf("round-trip changed evidence: %+v, %v", changes, err)
	}
	wrong := nativeTestBinding
	wrong.GenerationSHA256 = strings.Repeat("c", 64)
	if _, err := LoadNativeInventory(ctx, dir, ref, wrong); !errors.Is(err, ErrNativeInventoryIncomplete) {
		t.Fatalf("the wrong generation loaded: %v", err)
	}
	other := data
	other.Roots = slices.Clone(data.Roots)
	other.Roots[0].Mount++
	if _, err := CompareNativeInventory(before, NativeInventory{data: &other}); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("mount replacement compared as unchanged: %v", err)
	}
	other = data
	other.BootID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	if changes, err := CompareNativeInventory(before, NativeInventory{data: &other}); changes != nil || !errors.Is(err, ErrNativeInventoryBootChanged) {
		t.Fatalf("reused mount ID after reboot compared as same mount: %+v, %v", changes, err)
	}
	other.BootID = ""
	if changes, err := CompareNativeInventory(before, NativeInventory{data: &other}); changes != nil || !errors.Is(err, ErrNativeInventoryIncomplete) {
		t.Fatalf("missing boot identity compared as complete: %+v, %v", changes, err)
	}
	other = data
	other.Roots = slices.Clone(data.Roots)
	other.Roots[0].Entries = other.Roots[0].Entries[:1]
	changes, err = CompareNativeInventory(before, NativeInventory{data: &other})
	if err != nil || len(changes) != 1 || changes[0].Before == nil || changes[0].Before.Kind != "protected" || changes[0].After != nil {
		t.Fatalf("lost protected path was not distinguishable from absent: %+v, %v", changes, err)
	}
	path := dir + "/" + nativeInventoryName(ref)
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", int(ref.Size))), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNativeInventory(ctx, dir, ref, nativeTestBinding); !errors.Is(err, ErrNativeInventoryIncomplete) {
		t.Fatalf("corrupt receipt loaded: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNativeInventory(ctx, dir, ref, nativeTestBinding); !errors.Is(err, ErrNativeInventoryIncomplete) {
		t.Fatalf("missing receipt loaded: %v", err)
	}
	if _, err := CompareNativeInventory(before, NativeInventory{}); !errors.Is(err, ErrNativeInventoryIncomplete) {
		t.Fatalf("missing scan compared as unchanged: %v", err)
	}
}
