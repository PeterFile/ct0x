package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

func ValidRepositorySetupPath(name string) bool {
	if !validPath(name, false) || len(name) > 2048 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for component := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(component, ".git") {
			return false
		}
	}
	return true
}

func ReadRepositorySetup(ctx context.Context, source string, expected os.FileInfo, base, name string) ([]byte, error) {
	if !ValidRepositorySetupPath(name) || !commitID.MatchString(base) {
		return nil, ErrPath
	}
	root, err := Open(source, expected)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	tree, err := git(ctx, source, "--literal-pathspecs", "ls-tree", "-lz", "--full-tree", base, "--", name)
	if err != nil {
		return nil, err
	}
	index, err := git(ctx, source, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", name)
	if err != nil {
		return nil, err
	}
	var entry pinnedVerificationEntry
	if tree != "" || index != "" {
		entry, err = parsePinnedVerificationEntry([]byte(strings.TrimSuffix(tree, "\x00")), len(base))
		if err != nil || entry.path != name || entry.mode == "120000" || entry.size <= 0 || entry.size > 64<<10 ||
			index != entry.mode+" "+entry.oid+" 0\t"+name+"\x00" {
			return nil, ErrConflict
		}
	}
	script, err := root.readRepositorySetup(name, entry)
	if err != nil {
		return nil, err
	}
	if entry.path != "" {
		blob, err := git(ctx, source, "cat-file", "blob", entry.oid)
		if err != nil || script == nil || blob != string(script) {
			return nil, ErrConflict
		}
	}
	current, err := git(ctx, source, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || strings.TrimSuffix(current, "\n") != base || root.checkRoot() != nil {
		return nil, ErrRootChanged
	}
	return script, nil
}

func (root *Root) readRepositorySetup(name string, entry pinnedVerificationEntry) ([]byte, error) {
	dir, err := openDirAt(root.root, path.Dir(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	before, err := dir.Lstat(path.Base(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || entry.path == "" || !before.Mode().IsRegular() || before.Sys().(*syscall.Stat_t).Nlink != 1 || before.Size() != entry.size || (before.Mode()&0100 != 0) != (entry.mode == "100755") {
		return nil, ErrConflict
	}
	file, err := dir.OpenFile(path.Base(name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !sameFileState(before, actual) || actual.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, ErrConflict
	}
	data, err := io.ReadAll(io.LimitReader(file, entry.size+1))
	if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, ErrPath
	}
	after, err := root.root.Lstat(name)
	if err != nil || !sameFileState(before, after) || after.Sys().(*syscall.Stat_t).Nlink != 1 || int64(len(data)) != after.Size() {
		return nil, ErrConflict
	}
	return data, nil
}
