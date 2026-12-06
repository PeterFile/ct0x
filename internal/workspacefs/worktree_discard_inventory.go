//go:build unix

package workspacefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

type WorktreeDiscardTarget = domain.WorktreeDiscardTarget

type WorktreeDiscardInventory struct {
	Target WorktreeDiscardTarget
	Count  int
	Paths  []string
}

type worktreeDiscardContents struct {
	SHA256 string
	Count  int
	Paths  []string
}

type discardInventory struct {
	root     *os.Root
	mount    uint64
	digest   hash.Hash
	contents worktreeDiscardContents
}

func inspectWorktreeDiscardContents(ctx context.Context, path string) (worktreeDiscardContents, error) {
	return scanWorktreeDiscardContents(ctx, path, true)
}

func checkWorktreeDiscardMounts(ctx context.Context, path string) error {
	_, err := scanWorktreeDiscardContents(ctx, path, false)
	return err
}

func scanWorktreeDiscardContents(ctx context.Context, path string, collect bool) (worktreeDiscardContents, error) {
	var empty worktreeDiscardContents
	before, err := os.Lstat(path)
	if err != nil || !before.IsDir() {
		return empty, errors.Join(ErrRootChanged, err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(before, actual) {
		return empty, errors.Join(ErrRootChanged, err)
	}
	mount, err := worktreeDiscardMount(path, before)
	if err != nil {
		return empty, err
	}
	scan := discardInventory{root: root, mount: mount}
	if collect {
		scan.digest = sha256.New()
	}
	if err := scan.dir(ctx, ".", actual); err != nil {
		return empty, err
	}
	end, err := os.Lstat(path)
	if err != nil || !sameFileState(before, end) {
		return empty, errors.Join(ErrWorktreeReviewChanged, err)
	}
	if collect {
		scan.contents.SHA256 = fmt.Sprintf("%x", scan.digest.Sum(nil))
	}
	return scan.contents, nil
}

func (s *discardInventory) dir(ctx context.Context, relative string, before os.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := s.root.OpenFile(relative, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	actual, err := dir.Stat()
	if err != nil || !sameFileState(before, actual) {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		name := filepath.Join(relative, entry.Name())
		if name == ".git" {
			info, err := s.root.Lstat(name)
			if err != nil || !info.Mode().IsRegular() {
				return errors.Join(ErrRootChanged, err)
			}
			mount, err := worktreeDiscardMount(filepath.Join(s.root.Name(), name), info)
			if err != nil || mount != s.mount {
				return errors.Join(ErrWorktreeDiscardMount, err)
			}
			continue
		}
		if err := s.entry(ctx, name); err != nil {
			return err
		}
	}
	end, err := dir.Stat()
	if err != nil || !sameFileState(actual, end) {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	return nil
}

func (s *discardInventory) entry(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := s.root.Lstat(name)
	if err != nil {
		return err
	}
	mount, err := worktreeDiscardMount(filepath.Join(s.root.Name(), name), info)
	if err != nil || mount != s.mount {
		return errors.Join(ErrWorktreeDiscardMount, err)
	}
	if s.digest == nil {
		if info.IsDir() {
			return s.dir(ctx, name, info)
		}
		return nil
	}
	discardHashField(s.digest, name)
	discardHashField(s.digest, fmt.Sprint(info.Mode()))
	switch {
	case info.IsDir():
		return s.dir(ctx, name, info)
	case info.Mode()&os.ModeSymlink != 0:
		link, err := s.root.Readlink(name)
		if err != nil {
			return err
		}
		after, err := s.root.Lstat(name)
		if err != nil || !sameFileState(info, after) {
			return errors.Join(ErrWorktreeReviewChanged, err)
		}
		discardHashField(s.digest, link)
	case info.Mode().IsRegular():
		sum, err := discardRegularHash(ctx, s.root, name, info)
		if err != nil {
			return err
		}
		discardHashField(s.digest, sum)
	default:
		discardHashField(s.digest, fmt.Sprint(info.Size()))
	}
	s.contents.Count++
	if len(s.contents.Paths) < 30 {
		s.contents.Paths = append(s.contents.Paths, name)
	}
	return nil
}

func discardRegularHash(ctx context.Context, root *os.Root, name string, before os.FileInfo) (string, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !current.Mode().IsRegular() || !sameFileState(before, current) {
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	digest := sha256.New()
	read, err := io.Copy(digest, discardContextReader{ctx: ctx, reader: f})
	if err != nil {
		return "", err
	}
	end, err := root.Lstat(name)
	if err != nil || read != current.Size() || !sameFileState(current, end) {
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}

func discardHashField(digest hash.Hash, value string) {
	fmt.Fprintf(digest, "%d:%s", len(value), value)
}

type discardContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r discardContextReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(data)
}
