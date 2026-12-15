package workspacefs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

type ProjectSnapshot struct {
	root    NativeInventoryRoot
	entries []NativeInventoryEntry
	samples NativeSamples
}

func ObserveProject(ctx context.Context, root NativeInventoryRoot) (*ProjectSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	dir, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil {
		return nil, err
	}
	key, err := directoryResourceKey(info)
	if err != nil || key != root.ResourceKey {
		return nil, ErrRootChanged
	}
	snapshot := &ProjectSnapshot{root: root}
	var budget nativeInventoryBudget
	buffer := make([]byte, 64<<10)
	err = fs.WalkDir(dir.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := budget.entry(name); err != nil {
			return err
		}
		if privateChangePath(name) || reservedPath(name) || entry.Name() == "node_modules" || entry.Name() == ".venv" || entry.Name() == ".cache" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		before, err := entry.Info()
		if err != nil {
			return err
		}
		if !before.Mode().IsRegular() || before.Sys().(*syscall.Stat_t).Nlink != 1 {
			return nil
		}
		if err := budget.charge(before.Size()); err != nil {
			return err
		}
		f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		actual, err := f.Stat()
		if err != nil || !sameFileState(before, actual) {
			return errors.Join(err, ErrConflict)
		}
		hash := sha256.New()
		dst := snapshot.samples.capture(hash, key, name, before.Size())
		n, err := io.CopyBuffer(dst, nativeInventoryReader{ctx: ctx, src: io.LimitReader(f, before.Size()+1)}, buffer)
		if err != nil {
			return err
		}
		after, err := f.Stat()
		if err != nil || n != before.Size() || !sameFileState(before, after) {
			return errors.Join(err, ErrConflict)
		}
		snapshot.entries = append(snapshot.entries, NativeInventoryEntry{Path: name, Kind: "file", Mode: uint32(before.Mode()), Size: n, SHA256: hex.EncodeToString(hash.Sum(nil))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(snapshot.entries, func(a, b NativeInventoryEntry) int { return cmp.Compare(a.Path, b.Path) })
	return snapshot, nil
}

func (before *ProjectSnapshot) Changes(ctx context.Context, existing map[string]bool) ([]domain.FileChange, bool, error) {
	after, err := ObserveProject(ctx, before.root)
	if err != nil {
		return nil, false, err
	}
	diff := compareNativeEntries(before.root.ResourceKey, before.entries, after.entries)
	files, partial, err := nativePatches(ctx, diff, nil, &before.samples, &after.samples)
	for i := range files {
		file := &files[i]
		file.Attribution = "observed"
		if existing != nil {
			changed := existing[file.Path] || existing[file.OldPath]
			file.Preexisting = &changed
		}
	}
	return files, partial, err
}
