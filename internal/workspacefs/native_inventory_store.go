//go:build unix

package workspacefs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"
)

func StoreNativeInventory(ctx context.Context, privateDir string, inventory NativeInventory) (NativeInventoryRef, error) {
	if inventory.data == nil || !validNativeBinding(inventory.data.Binding) || !validNativeInventoryBootID(inventory.data.BootID) {
		return NativeInventoryRef{}, ErrNativeInventoryIncomplete
	}
	dir, expected, err := openNativeInventoryStore(privateDir)
	if err != nil {
		return NativeInventoryRef{}, err
	}
	defer dir.Close()

	name := ".native-inventory-" + rand.Text()
	staged, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return NativeInventoryRef{}, err
	}
	defer dir.Remove(name)

	digest := sha256.New()
	writer := &nativeInventoryWriter{ctx: ctx, dst: io.MultiWriter(staged, digest)}
	if err := json.NewEncoder(writer).Encode(inventory.data); err != nil {
		return NativeInventoryRef{}, errors.Join(err, staged.Close())
	}
	if err := errors.Join(staged.Sync(), staged.Close()); err != nil {
		return NativeInventoryRef{}, err
	}
	if err := ctx.Err(); err != nil {
		return NativeInventoryRef{}, err
	}
	ref := NativeInventoryRef{SHA256: hex.EncodeToString(digest.Sum(nil)), Size: writer.count}
	if err := dir.Rename(name, nativeInventoryName(ref)); err != nil {
		return NativeInventoryRef{}, err
	}
	f, err := dir.Open(".")
	if err != nil {
		return NativeInventoryRef{}, err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return NativeInventoryRef{}, err
	}
	if err := nativeInventoryStoreUnchanged(privateDir, expected); err != nil {
		return NativeInventoryRef{}, err
	}
	return ref, nil
}

func LoadNativeInventory(ctx context.Context, privateDir string, ref NativeInventoryRef, binding NativeInventoryBinding) (NativeInventory, error) {
	if !validNativeBinding(binding) || !nativeSHA256(ref.SHA256) || ref.Size <= 0 || ref.Size > nativeInventoryStorage {
		return NativeInventory{}, ErrNativeInventoryIncomplete
	}
	dir, expected, err := openNativeInventoryStore(privateDir)
	if err != nil {
		return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	defer dir.Close()
	f, err := dir.OpenFile(nativeInventoryName(ref), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != ref.Size {
		return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	digest := sha256.New()
	dec := json.NewDecoder(io.TeeReader(nativeInventoryReader{ctx: ctx, src: io.LimitReader(f, ref.Size+1)}, digest))
	dec.DisallowUnknownFields()
	var data nativeInventoryData
	if err := dec.Decode(&data); err != nil {
		return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) || hex.EncodeToString(digest.Sum(nil)) != ref.SHA256 ||
		data.Version != nativeInventoryVersion || data.Binding != binding || !validNativeInventoryData(data) {
		return NativeInventory{}, ErrNativeInventoryIncomplete
	}
	if err := nativeInventoryStoreUnchanged(privateDir, expected); err != nil {
		return NativeInventory{}, errors.Join(ErrNativeInventoryIncomplete, err)
	}
	return NativeInventory{data: &data}, nil
}

func nativeInventoryName(ref NativeInventoryRef) string {
	return "native-inventory-" + ref.SHA256 + ".json"
}

func openNativeInventoryStore(path string) (*os.Root, os.FileInfo, error) {
	canonical, _, info, err := ResolveRoot(path)
	if err != nil || canonical != path || !privateStageDir(info) {
		return nil, nil, errors.Join(ErrRootChanged, err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		return nil, nil, errors.Join(ErrRootChanged, err, root.Close())
	}
	return root, info, nil
}

func nativeInventoryStoreUnchanged(path string, expected os.FileInfo) error {
	canonical, _, current, err := ResolveRoot(path)
	if err != nil || path != canonical || !privateStageDir(current) || !os.SameFile(expected, current) {
		return errors.Join(ErrRootChanged, err)
	}
	return nil
}

func validNativeInventoryData(data nativeInventoryData) bool {
	if !validNativeInventoryBootID(data.BootID) || len(data.Roots) == 0 || len(data.Roots) > nativeInventoryEntries {
		return false
	}
	var budget nativeInventoryBudget
	for i, tree := range data.Roots {
		if !validNativeRoot(tree.Root) || tree.Mount == 0 || len(tree.Entries) == 0 || tree.Entries[0].Path != "." ||
			(i > 0 && data.Roots[i-1].Root.ResourceKey >= tree.Root.ResourceKey) {
			return false
		}
		for j, entry := range tree.Entries {
			if budget.entry(entry.Path) != nil || (j > 0 && tree.Entries[j-1].Path >= entry.Path) {
				return false
			}
		}
	}
	return true
}
