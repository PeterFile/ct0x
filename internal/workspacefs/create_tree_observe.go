//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type CreateTreeEffect struct {
	Path    string
	Kind    string
	Dev     uint64
	Ino     uint64
	Mode    os.FileMode
	Size    int64
	SHA256  string
	Entries []string
}

type treeAnchor struct {
	parent   *os.Root
	ancestor string
	suffix   []string
	present  bool
}

func (r *Root) locateTreeAnchor(ctx context.Context, name string) (treeAnchor, error) {
	if !validPath(name, false) {
		return treeAnchor{}, ErrPath
	}
	if err := r.checkRoot(); err != nil {
		return treeAnchor{}, err
	}
	parent, err := r.openDir(".")
	if err != nil {
		return treeAnchor{}, err
	}
	defer func() {
		if parent != nil {
			_ = parent.Close()
		}
	}()
	ancestor := "."
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if err := ctx.Err(); err != nil {
			return treeAnchor{}, err
		}
		if err := checkReservedTarget(parent, part); err != nil {
			return treeAnchor{}, err
		}
		info, err := parent.Lstat(part)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return treeAnchor{}, err
		}
		if info == nil || i == len(parts)-1 {
			suffix := parts[i:]
			if err := checkHostCredentialTarget(parent, path.Join(suffix...), info); err != nil {
				return treeAnchor{}, err
			}
			result := treeAnchor{parent: parent, ancestor: ancestor, suffix: suffix, present: info != nil}
			parent = nil
			return result, nil
		}
		if !info.IsDir() {
			return treeAnchor{}, ErrNotDirectory
		}
		if err := checkHostCredentialTarget(parent, part, info); err != nil {
			return treeAnchor{}, err
		}
		child, err := openDirAt(parent, part)
		if err != nil {
			return treeAnchor{}, err
		}
		held, err := child.Stat(".")
		if err != nil || !os.SameFile(info, held) {
			return treeAnchor{}, errors.Join(ErrConflict, err, child.Close())
		}
		if err := parent.Close(); err != nil {
			return treeAnchor{}, errors.Join(err, child.Close())
		}
		parent, ancestor = child, path.Join(ancestor, part)
	}
	return treeAnchor{}, ErrPath
}

func treeIdentity(name, kind string, info os.FileInfo) (CreateTreeEffect, error) {
	identity, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return CreateTreeEffect{}, ErrConflict
	}
	return CreateTreeEffect{Path: name, Kind: kind, Dev: uint64(identity.Dev), Ino: uint64(identity.Ino), Mode: info.Mode().Perm()}, nil
}

func treeNames(ctx context.Context, dir *os.File, maxBytes int64) ([]string, error) {
	var names []string
	remaining := max(maxBytes, 4096)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := dir.Readdirnames(32)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		for _, name := range batch {
			if !utf8.ValidString(name) {
				return nil, ErrPath
			}
			remaining -= int64(len(name)) + 1
			if remaining < 0 {
				return nil, ErrTooLarge
			}
			names = append(names, name)
		}
		if errors.Is(err, io.EOF) {
			slices.Sort(names)
			return names, nil
		}
	}
}

func observeTreeEntry(ctx context.Context, parent *os.Root, leaf, name string, maxBytes int64) (CreateTreeEffect, error) {
	if err := ctx.Err(); err != nil {
		return CreateTreeEffect{}, err
	}
	info, err := parent.Lstat(leaf)
	if err != nil {
		return CreateTreeEffect{}, err
	}
	if err := checkHostCredentialTarget(parent, leaf, info); err != nil {
		return CreateTreeEffect{}, err
	}
	dir, err := parent.Open(".")
	if err != nil {
		return CreateTreeEffect{}, err
	}
	defer dir.Close()
	if info.Mode().IsRegular() {
		file, held, err := openByteFile(ctx, parent, dir, leaf)
		if err != nil {
			return CreateTreeEffect{}, err
		}
		defer file.Close()
		if !os.SameFile(info, held) {
			return CreateTreeEffect{}, ErrConflict
		}
		observed, err := readHeldBytes(ctx, file, dir, leaf, maxBytes)
		if err != nil {
			return CreateTreeEffect{}, err
		}
		effect, err := treeIdentity(name, "file", held)
		effect.Mode, effect.Size, effect.SHA256 = observed.Mode, int64(len(observed.Data)), observed.SHA256
		return effect, err
	}
	if !info.IsDir() {
		return CreateTreeEffect{}, ErrNotRegular
	}
	fd, err := unix.Openat(int(dir.Fd()), leaf, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return CreateTreeEffect{}, errors.Join(ErrConflict, err)
	}
	child := os.NewFile(uintptr(fd), leaf)
	defer child.Close()
	held, err := child.Stat()
	if err != nil || !os.SameFile(info, held) {
		return CreateTreeEffect{}, errors.Join(ErrConflict, err)
	}
	var before, after, named unix.Stat_t
	if err := unix.Fstat(fd, &before); err != nil {
		return CreateTreeEffect{}, err
	}
	entries, err := treeNames(ctx, child, maxBytes)
	if err != nil {
		return CreateTreeEffect{}, err
	}
	statErr := unix.Fstat(fd, &after)
	nameErr := unix.Fstatat(int(dir.Fd()), leaf, &named, unix.AT_SYMLINK_NOFOLLOW)
	if statErr != nil || nameErr != nil || fileRevision(before) != fileRevision(after) || fileRevision(after) != fileRevision(named) {
		return CreateTreeEffect{}, errors.Join(ErrConflict, statErr, nameErr)
	}
	effect, err := treeIdentity(name, "directory", held)
	effect.Mode, effect.Entries = os.FileMode(before.Mode).Perm(), entries
	return effect, err
}

func (r *Root) ObserveCreateTreeEffect(ctx context.Context, name string, maxBytes int64) (CreateTreeEffect, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !validByteLimit(maxBytes) {
		return CreateTreeEffect{}, ErrRange
	}
	target, err := r.locateTreeAnchor(ctx, name)
	if err != nil {
		return CreateTreeEffect{}, err
	}
	defer target.parent.Close()
	var effect CreateTreeEffect
	if target.present {
		effect, err = observeTreeEntry(ctx, target.parent, target.suffix[0], name, maxBytes)
	} else {
		effect, err = CreateTreeEffect{Path: name, Kind: "absent"}, absent(target.parent, target.suffix[0])
	}
	if err == nil {
		err = r.verifyDir(target.ancestor, target.parent)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return CreateTreeEffect{}, err
	}
	return effect, nil
}
