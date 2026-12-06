//go:build unix

package workspacefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	MaxEntries = 200
)

var (
	ErrPath         = errors.New("工作目录相对路径无效")
	ErrTooLarge     = errors.New("文件超过大小上限")
	ErrNotRegular   = errors.New("目标不是普通文件或是符号链接")
	ErrNotDirectory = errors.New("路径祖先不是普通目录或是符号链接")
	ErrConflict     = errors.New("文件内容或物理身份已改变")
)

// Entry describes one directory entry without following a final symlink.
type Entry struct {
	Name string
	Mode os.FileMode
	Size int64
}

// This is a conservative lexical prefilter, not filesystem name equivalence.
// Existing components also require the same-parent physical namespace check.
func reservedComponent(name string) bool {
	return strings.EqualFold(name, stagingDirName)
}

func reservedPath(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if reservedComponent(part) {
			return true
		}
	}
	return false
}

func validPath(name string, directory bool) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00") && (directory || name != ".") && !reservedPath(name)
}

// namespaceInfo asks the target filesystem to resolve the canonical spelling in
// the same parent. No Unicode normalization table can substitute for this lookup.
func namespaceInfo(root *os.Root, parent string) (os.FileInfo, error) {
	info, err := root.Lstat(path.Join(parent, stagingDirName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

func reservedEntry(name string, info, namespace os.FileInfo) bool {
	return reservedComponent(name) || info != nil && namespace != nil && os.SameFile(info, namespace)
}

func checkReservedTarget(parent *os.Root, name string) error {
	namespace, err := namespaceInfo(parent, ".")
	if err != nil {
		return err
	}
	info, err := parent.Lstat(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if reservedEntry(name, info, namespace) {
		return ErrPath
	}
	return nil
}

// openDirAt rejects symlinks and physical namespace aliases in every component,
// then pins the final directory. Stable ancestors remain required; this is not CAS.
func openDirAt(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	if name != "." {
		prefix := ""
		for _, part := range strings.Split(name, "/") {
			prefix = path.Join(prefix, part)
			info, err = root.Lstat(prefix)
			if err != nil {
				return nil, err
			}
			namespace, err := namespaceInfo(root, path.Dir(prefix))
			if err != nil {
				return nil, err
			}
			if reservedEntry(part, info, namespace) {
				return nil, ErrPath
			}
			if !info.IsDir() {
				return nil, ErrNotDirectory
			}
		}
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	held, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, held) {
		return nil, errors.Join(ErrConflict, err, dir.Close())
	}
	return dir, nil
}

func (r *Root) openDir(name string) (*os.Root, error) {
	return openDirAt(r.root, name)
}

func (r *Root) verifyDir(name string, held *os.Root) error {
	if err := r.checkRoot(); err != nil {
		return err
	}
	current, err := r.openDir(name)
	if err != nil {
		return errors.Join(ErrConflict, err)
	}
	defer current.Close()
	a, errA := held.Stat(".")
	b, errB := current.Stat(".")
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return errors.Join(ErrConflict, errA, errB)
	}
	return nil
}

func sameFileState(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

func textHash(text string) string { return byteHash([]byte(text)) }

func byteHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

type ByteSnapshot struct {
	Data     []byte
	SHA256   string
	Mode     os.FileMode
	Revision string
}

func validByteLimit(maxBytes int64) bool { return maxBytes >= 0 && maxBytes < math.MaxInt64 }

func openByteFile(ctx context.Context, parent *os.Root, dir *os.File, name string) (*os.File, os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, ErrNotRegular
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errors.Join(ErrConflict, err)
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil || !sameFileState(info, before) {
		return nil, nil, errors.Join(ErrConflict, err, file.Close())
	}
	if err := checkHostCredentialTarget(parent, name, info); err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	return file, info, nil
}

func readHeldBytes(ctx context.Context, file, dir *os.File, name string, maxBytes int64) (ByteSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return ByteSnapshot{}, err
	}
	fd := int(file.Fd())
	var opened, named unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil {
		return ByteSnapshot{}, err
	}
	revision := fileRevision(opened)
	if err := unix.Fstatat(int(dir.Fd()), name, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil || fileRevision(named) != revision {
		return ByteSnapshot{}, errors.Join(ErrConflict, err)
	}
	if opened.Size > maxBytes {
		return ByteSnapshot{}, ErrTooLarge
	}
	data, err := io.ReadAll(io.NewSectionReader(file, 0, maxBytes+1))
	if err != nil {
		return ByteSnapshot{}, err
	}
	if int64(len(data)) > maxBytes {
		return ByteSnapshot{}, ErrTooLarge
	}
	var held unix.Stat_t
	statErr := unix.Fstat(fd, &held)
	nameErr := unix.Fstatat(int(dir.Fd()), name, &named, unix.AT_SYMLINK_NOFOLLOW)
	if statErr != nil || nameErr != nil {
		return ByteSnapshot{}, errors.Join(ErrConflict, statErr, nameErr)
	}
	if fileRevision(held) != revision || fileRevision(named) != revision || int64(len(data)) != opened.Size {
		return ByteSnapshot{}, ErrConflict
	}
	if err := ctx.Err(); err != nil {
		return ByteSnapshot{}, err
	}
	return ByteSnapshot{Data: data, SHA256: byteHash(data), Mode: os.FileMode(opened.Mode).Perm(), Revision: revision}, nil
}

func readBytesAt(ctx context.Context, parent *os.Root, name string, maxBytes int64) (ByteSnapshot, error) {
	dir, err := parent.Open(".")
	if err != nil {
		return ByteSnapshot{}, err
	}
	defer dir.Close()
	file, _, err := openByteFile(ctx, parent, dir, name)
	if err != nil {
		return ByteSnapshot{}, err
	}
	defer file.Close()
	return readHeldBytes(ctx, file, dir, name, maxBytes)
}

func (r *Root) ObserveBytes(ctx context.Context, name string, maxBytes int64) (snapshot ByteSnapshot, exists bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer func() {
		if err != nil {
			err = fmt.Errorf("读取工作目录文件失败: %w", err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return ByteSnapshot{}, false, err
	}
	if !validPath(name, false) {
		return ByteSnapshot{}, false, ErrPath
	}
	if !validByteLimit(maxBytes) {
		return ByteSnapshot{}, false, ErrRange
	}
	if err := r.checkRoot(); err != nil {
		return ByteSnapshot{}, false, err
	}
	dirName, leaf := path.Dir(name), path.Base(name)
	parent, err := r.openDir(dirName)
	if err != nil {
		return ByteSnapshot{}, false, err
	}
	defer parent.Close()
	if err := checkReservedTarget(parent, leaf); err != nil {
		return ByteSnapshot{}, false, err
	}
	if err := checkHostCredentialTarget(parent, leaf, nil); err != nil {
		return ByteSnapshot{}, false, err
	}
	observed, err := readBytesAt(ctx, parent, leaf, maxBytes)
	if err != nil && (!errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrConflict)) {
		return ByteSnapshot{}, false, err
	}
	if err := r.verifyDir(dirName, parent); err != nil {
		return ByteSnapshot{}, false, err
	}
	if errors.Is(err, os.ErrNotExist) {
		if _, err := parent.Lstat(leaf); !errors.Is(err, os.ErrNotExist) {
			return ByteSnapshot{}, false, errors.Join(ErrConflict, err)
		}
	}
	return observed, err == nil, ctx.Err()
}
