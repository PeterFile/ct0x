//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrRange = errors.New("文件分块或目录分页参数无效")

type FileChunk struct {
	Data     []byte
	Size     int64
	Revision string
}

func fileRevision(stat unix.Stat_t) string {
	return textHash(fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d:%d",
		stat.Dev, stat.Ino, stat.Mode, stat.Size, stat.Mtim.Sec, stat.Mtim.Nsec, stat.Ctim.Sec, stat.Ctim.Nsec))
}

func (r *Root) ReadChunk(ctx context.Context, name string, offset int64, length int, revision string) (FileChunk, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return FileChunk{}, err
	}
	if !validPath(name, false) {
		return FileChunk{}, ErrPath
	}
	if offset < 0 || length <= 0 || (offset > 0 && revision == "") || (revision != "" && !validHash(revision)) {
		return FileChunk{}, ErrRange
	}
	if err := r.checkRoot(); err != nil {
		return FileChunk{}, err
	}
	dirName, leaf := path.Dir(name), path.Base(name)
	parent, err := r.openDir(dirName)
	if err != nil {
		return FileChunk{}, err
	}
	defer parent.Close()
	if err := checkReservedTarget(parent, leaf); err != nil {
		return FileChunk{}, err
	}
	before, err := parent.Lstat(leaf)
	if err != nil {
		return FileChunk{}, err
	}
	if !before.Mode().IsRegular() {
		return FileChunk{}, ErrNotRegular
	}
	if err := checkHostCredentialTarget(parent, leaf, before); err != nil {
		return FileChunk{}, err
	}
	dir, err := parent.Open(".")
	if err != nil {
		return FileChunk{}, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return FileChunk{}, errors.Join(ErrConflict, err)
	}
	file := os.NewFile(uintptr(fd), leaf)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return FileChunk{}, err
	}
	if !sameFileState(before, info) {
		return FileChunk{}, ErrConflict
	}
	var opened unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil {
		return FileChunk{}, err
	}
	current := fileRevision(opened)
	if revision != "" && revision != current {
		return FileChunk{}, ErrConflict
	}
	if offset > opened.Size {
		return FileChunk{}, ErrRange
	}
	data := make([]byte, min(int64(length), opened.Size-offset))
	if _, err := file.ReadAt(data, offset); err != nil {
		return FileChunk{}, errors.Join(ErrConflict, err)
	}
	var named, held unix.Stat_t
	if err := unix.Fstat(fd, &held); err != nil {
		return FileChunk{}, err
	}
	if err := unix.Fstatat(int(dir.Fd()), leaf, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return FileChunk{}, errors.Join(ErrConflict, err)
	}
	if current != fileRevision(held) || current != fileRevision(named) {
		return FileChunk{}, ErrConflict
	}
	if err := r.verifyDir(dirName, parent); err != nil {
		return FileChunk{}, err
	}
	if err := ctx.Err(); err != nil {
		return FileChunk{}, err
	}
	return FileChunk{Data: data, Size: opened.Size, Revision: current}, nil
}

type DirectoryQuery struct {
	Limit    int
	After    string
	Revision string
}

type DirectoryPage struct {
	Items     []Entry
	NextAfter string
	Revision  string
}

func (r *Root) List(ctx context.Context, name string, page DirectoryQuery) (DirectoryPage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return DirectoryPage{}, err
	}
	if !validPath(name, true) {
		return DirectoryPage{}, ErrPath
	}
	if page.Limit < 0 || page.Limit > MaxEntries || (page.Revision != "" && !validHash(page.Revision)) ||
		(page.After != "" && (!validPath(page.After, false) || strings.Contains(page.After, "/") || page.Revision == "")) {
		return DirectoryPage{}, ErrRange
	}
	if page.Limit == 0 {
		page.Limit = MaxEntries
	}
	if err := r.checkRoot(); err != nil {
		return DirectoryPage{}, err
	}
	dir, err := r.openDir(name)
	if err != nil {
		return DirectoryPage{}, err
	}
	defer dir.Close()
	if err := checkHostCredentialTarget(dir, ".", nil); err != nil {
		return DirectoryPage{}, err
	}
	file, err := dir.Open(".")
	if err != nil {
		return DirectoryPage{}, err
	}
	defer file.Close()
	var before unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &before); err != nil {
		return DirectoryPage{}, err
	}
	revision := fileRevision(before)
	if page.Revision != "" && page.Revision != revision {
		return DirectoryPage{}, ErrConflict
	}
	namespace, err := namespaceInfo(dir, ".")
	if err != nil {
		return DirectoryPage{}, err
	}
	entries, err := listPage(ctx, file, dir, namespace, page)
	if err != nil {
		return DirectoryPage{}, err
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &after); err != nil {
		return DirectoryPage{}, err
	}
	if fileRevision(after) != revision {
		return DirectoryPage{}, ErrConflict
	}
	if err := r.verifyDir(name, dir); err != nil {
		return DirectoryPage{}, err
	}
	result := DirectoryPage{Items: entries, Revision: revision}
	if len(entries) > page.Limit {
		result.Items = entries[:page.Limit]
		result.NextAfter = result.Items[len(result.Items)-1].Name
	}
	return result, nil
}

func listPage(ctx context.Context, file *os.File, dir *os.Root, namespace os.FileInfo, page DirectoryQuery) ([]Entry, error) {
	items := make([]Entry, 0, page.Limit+1)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		names, readErr := file.Readdirnames(128)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, readErr
		}
		for _, name := range names {
			if name <= page.After || reservedComponent(name) {
				continue
			}
			pos, _ := slices.BinarySearchFunc(items, name, func(entry Entry, key string) int { return strings.Compare(entry.Name, key) })
			if pos == cap(items) {
				continue
			}
			info, err := dir.Lstat(name)
			if err != nil {
				return nil, errors.Join(ErrConflict, err)
			}
			if reservedEntry(name, info, namespace) {
				continue
			}
			if !validPath(name, false) {
				return nil, ErrPath
			}
			if len(items) < cap(items) {
				items = append(items, Entry{})
			}
			copy(items[pos+1:], items[pos:])
			items[pos] = Entry{Name: name, Mode: info.Mode(), Size: info.Size()}
		}
		if errors.Is(readErr, io.EOF) {
			return items, nil
		}
	}
}
