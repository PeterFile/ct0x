package workspacefs

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	nativeStatMask  = unix.STATX_BASIC_STATS | unix.STATX_MNT_ID_UNIQUE
	nativeAttrLimit = 64 << 10
)

type nativeInventoryScanner struct {
	ctx       context.Context
	tree      nativeInventoryTree
	budget    *nativeInventoryBudget
	excluded  map[string]bool
	protected map[uint64]bool
	buf       []byte
	names     []byte
	attrs     []byte
}

func nativeInventoryBootID() (string, error) {
	const bootIDPath = "/proc/sys/kernel/random/boot_id"
	var proc unix.Statfs_t
	if err := unix.Statfs(bootIDPath, &proc); err != nil || proc.Type != unix.PROC_SUPER_MAGIC {
		return "", errors.Join(ErrNativeInventoryUnsupported, err)
	}
	raw, err := os.ReadFile(bootIDPath)
	id := strings.TrimSpace(string(raw))
	if err != nil || !validNativeInventoryBootID(id) {
		return "", errors.Join(ErrNativeInventoryUnsupported, err)
	}
	return id, nil
}

func captureNativeInventoryRoot(ctx context.Context, root NativeInventoryRoot, budget *nativeInventoryBudget) (nativeInventoryTree, error) {
	var empty nativeInventoryTree
	dir, err := openNativeInventoryRoot(root)
	if err != nil {
		return empty, err
	}
	defer dir.Close()

	var proc unix.Statfs_t
	if err := unix.Statfs("/proc/self/fd", &proc); err != nil || proc.Type != unix.PROC_SUPER_MAGIC {
		return empty, errors.Join(ErrNativeInventoryUnsupported, err)
	}
	start, err := nativeInventoryStat(dir, "", unix.AT_EMPTY_PATH)
	if err != nil {
		return empty, err
	}
	s := nativeInventoryScanner{
		ctx: ctx, tree: nativeInventoryTree{Root: root, Mount: start.Mnt_id}, budget: budget,
		excluded: make(map[string]bool, len(root.Protected)), protected: make(map[uint64]bool, len(root.Protected)),
		buf: make([]byte, 64<<10), names: make([]byte, nativeAttrLimit), attrs: make([]byte, nativeAttrLimit),
	}
	for _, name := range root.Protected {
		s.excluded[name] = true
		if err := s.recordProtected(dir, name, start); err != nil {
			return empty, err
		}
	}
	if err := s.walk(dir, ".", start, 0); err != nil {
		return empty, err
	}
	current, err := openNativeInventoryRoot(root)
	if err != nil {
		return empty, err
	}
	defer current.Close()

	opened, err := nativeInventoryStat(current, "", unix.AT_EMPTY_PATH)
	if err != nil || !sameNativeInventoryEntry(start, opened) {
		return empty, errors.Join(ErrRootChanged, err)
	}
	return s.tree, nil
}

func openNativeInventoryRoot(root NativeInventoryRoot) (*os.File, error) {
	canonical, key, expected, err := ResolveRoot(root.Path)
	if err != nil || canonical != root.Path || key != root.ResourceKey {
		return nil, errors.Join(ErrRootChanged, err)
	}
	handle, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	dir, err := handle.Open(".")
	if err != nil {
		return nil, err
	}
	current, err := dir.Stat()
	if err != nil || !os.SameFile(expected, current) {
		return nil, errors.Join(ErrRootChanged, err, dir.Close())
	}
	return dir, nil
}

func nativeInventoryStat(dir *os.File, name string, flags int) (unix.Statx_t, error) {
	var out unix.Statx_t
	err := unix.Statx(int(dir.Fd()), name, flags|unix.AT_SYMLINK_NOFOLLOW, nativeStatMask, &out)
	if err != nil || out.Mask&nativeStatMask != nativeStatMask || out.Mnt_id == 0 {
		return out, errors.Join(ErrNativeInventoryUnsupported, err)
	}
	return out, nil
}

func sameNativeInventoryEntry(a, b unix.Statx_t) bool {
	return a.Ino == b.Ino && a.Mnt_id == b.Mnt_id && a.Dev_major == b.Dev_major && a.Dev_minor == b.Dev_minor &&
		a.Mode == b.Mode && a.Uid == b.Uid && a.Gid == b.Gid && a.Nlink == b.Nlink && a.Size == b.Size &&
		a.Ctime == b.Ctime && a.Mtime == b.Mtime && a.Attributes == b.Attributes && a.Attributes_mask == b.Attributes_mask
}

func openNativeInventoryEntry(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat2(int(dir.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	switch {
	case errors.Is(err, unix.EXDEV), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EINVAL), errors.Is(err, unix.ELOOP):
		return nil, errors.Join(ErrNativeInventoryUnsupported, err)
	case err != nil:
		return nil, err
	default:
		return os.NewFile(uintptr(fd), name), nil
	}
}

func (s *nativeInventoryScanner) recordProtected(dir *os.File, name string, root unix.Statx_t) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	entry, err := openNativeInventoryEntry(dir, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer entry.Close()
	stat, err := nativeInventoryStat(entry, "", unix.AT_EMPTY_PATH)
	if err != nil || stat.Mnt_id != root.Mnt_id {
		return errors.Join(ErrNativeInventoryUnsupported, err)
	}
	s.protected[stat.Ino] = true
	return nil
}

func (s *nativeInventoryScanner) walk(dir *os.File, relative string, start unix.Statx_t, depth int) error {
	if depth > nativeInventoryDepth {
		return ErrNativeInventoryLimit
	}
	metadata, err := s.metadata(dir, "")
	if err != nil {
		return err
	}
	if err := s.budget.entry(relative); err != nil {
		return err
	}
	s.tree.Entries = append(s.tree.Entries, nativeInventoryRecord(relative, "directory", metadata, start))
	for {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		children, readErr := dir.ReadDir(256)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		for _, child := range children {
			if err := s.scan(dir, child.Name(), path.Join(relative, child.Name()), depth+1); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	end, err := nativeInventoryStat(dir, "", unix.AT_EMPTY_PATH)
	if err != nil || !sameNativeInventoryEntry(start, end) {
		return errors.Join(ErrConflict, err)
	}
	return nil
}

func (s *nativeInventoryScanner) scan(dir *os.File, name, relative string, depth int) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if !utf8.ValidString(relative) || strings.Contains(name, "\\") {
		return ErrNativeInventoryUnsupported
	}
	if s.excluded[relative] {
		return s.exclude(relative)
	}
	f, err := openNativeInventoryEntry(dir, name)
	if err != nil {
		return err
	}
	defer f.Close()
	before, err := nativeInventoryStat(f, "", unix.AT_EMPTY_PATH)
	if err != nil || before.Mnt_id != s.tree.Mount {
		return errors.Join(ErrNativeInventoryUnsupported, err)
	}
	if s.protected[before.Ino] {
		return s.exclude(relative)
	}
	switch before.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		opened, err := reopenNativeInventoryEntry(f, unix.O_DIRECTORY, before)
		if err != nil {
			return err
		}
		defer opened.Close()
		return s.walk(opened, relative, before, depth)
	case unix.S_IFREG, unix.S_IFLNK:
		if before.Nlink != 1 {
			return ErrNativeInventoryUnsupported
		}
	default:
		return ErrNativeInventoryUnsupported
	}
	if err := s.budget.entry(relative); err != nil {
		return err
	}
	if before.Size > nativeInventoryFile || before.Size > uint64(nativeInventoryBytes-s.budget.bytes) {
		return ErrNativeInventoryLimit
	}
	var item NativeInventoryEntry
	if before.Mode&unix.S_IFMT == unix.S_IFLNK {
		item, err = s.link(dir, f, name, relative, before)
	} else {
		item, err = s.file(f, relative, before)
	}
	if err != nil {
		return err
	}
	after, err := nativeInventoryStat(dir, name, 0)
	if err != nil || !sameNativeInventoryEntry(before, after) {
		return errors.Join(ErrConflict, err)
	}
	s.tree.Entries = append(s.tree.Entries, item)
	return nil
}

func (s *nativeInventoryScanner) exclude(relative string) error {
	if err := s.budget.entry(relative); err != nil {
		return err
	}
	s.tree.Entries = append(s.tree.Entries, NativeInventoryEntry{Path: relative, Kind: "protected"})
	return nil
}

func reopenNativeInventoryEntry(f *os.File, flags int, expected unix.Statx_t) (*os.File, error) {
	opened, err := os.OpenFile(nativeInventoryFDPath(f), os.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|flags, 0)
	if err != nil {
		return nil, err
	}
	actual, err := nativeInventoryStat(opened, "", unix.AT_EMPTY_PATH)
	if err != nil || !sameNativeInventoryEntry(expected, actual) {
		return nil, errors.Join(ErrConflict, err, opened.Close())
	}
	return opened, nil
}

func nativeInventoryFDPath(f *os.File) string {
	return "/proc/self/fd/" + strconv.FormatUint(uint64(f.Fd()), 10)
}

func nativeInventoryRecord(relative, kind, metadata string, st unix.Statx_t) NativeInventoryEntry {
	return NativeInventoryEntry{Path: relative, Kind: kind, Mode: uint32(st.Mode), UID: st.Uid, GID: st.Gid,
		Flags: st.Attributes, ModSec: st.Mtime.Sec, ModNSec: st.Mtime.Nsec, MetadataSHA256: metadata}
}

func (s *nativeInventoryScanner) file(f *os.File, relative string, before unix.Statx_t) (NativeInventoryEntry, error) {
	opened, err := reopenNativeInventoryEntry(f, 0, before)
	if err != nil {
		return NativeInventoryEntry{}, err
	}
	defer opened.Close()
	metadata, err := s.metadata(opened, "")
	if err != nil {
		return NativeInventoryEntry{}, err
	}
	digest := sha256.New()
	n, err := io.CopyBuffer(digest, nativeInventoryReader{
		ctx: s.ctx, src: io.LimitReader(opened, int64(before.Size)+1),
	}, s.buf)
	if err != nil || n != int64(before.Size) {
		return NativeInventoryEntry{}, errors.Join(ErrConflict, err)
	}
	if err := s.budget.charge(n); err != nil {
		return NativeInventoryEntry{}, err
	}
	out := nativeInventoryRecord(relative, "file", metadata, before)
	out.Size, out.SHA256 = n, hex.EncodeToString(digest.Sum(nil))
	return out, nil
}

func (s *nativeInventoryScanner) link(dir, f *os.File, name, relative string, before unix.Statx_t) (NativeInventoryEntry, error) {
	n, err := unix.Readlinkat(int(f.Fd()), "", s.buf)
	if err != nil || n == len(s.buf) || uint64(n) != before.Size {
		return NativeInventoryEntry{}, errors.Join(ErrConflict, err)
	}
	if err := s.budget.charge(int64(n)); err != nil {
		return NativeInventoryEntry{}, err
	}
	digest := sha256.Sum256(s.buf[:n])
	metadata, err := s.metadata(dir, name)
	if err != nil {
		return NativeInventoryEntry{}, err
	}
	out := nativeInventoryRecord(relative, "link", metadata, before)
	out.Size, out.SHA256 = int64(n), hex.EncodeToString(digest[:])
	return out, nil
}

func (s *nativeInventoryScanner) metadata(f *os.File, link string) (string, error) {
	var n int
	var err error
	full := ""
	if link == "" {
		n, err = unix.Flistxattr(int(f.Fd()), s.names)
	} else {
		full = nativeInventoryFDPath(f) + "/" + link
		n, err = unix.Llistxattr(full, s.names)
	}
	if err != nil || n > len(s.names) {
		return "", errors.Join(ErrNativeInventoryUnsupported, err)
	}
	if n == 0 {
		return "", nil
	}
	if err := s.budget.charge(int64(n)); err != nil {
		return "", err
	}
	names, err := nativeAttributeNames(string(s.names[:n]))
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	var length [8]byte
	for _, name := range names {
		if err := s.ctx.Err(); err != nil {
			return "", err
		}
		if full == "" {
			n, err = unix.Fgetxattr(int(f.Fd()), name, s.attrs)
		} else {
			n, err = unix.Lgetxattr(full, name, s.attrs)
		}
		if err != nil || n > len(s.attrs) {
			return "", errors.Join(ErrNativeInventoryUnsupported, err)
		}
		if err := s.budget.charge(int64(n)); err != nil {
			return "", err
		}
		_, _ = io.WriteString(digest, name+"\x00")
		binary.BigEndian.PutUint64(length[:], uint64(n))
		_, _ = digest.Write(length[:])
		_, _ = digest.Write(s.attrs[:n])
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func nativeAttributeNames(raw string) ([]string, error) {
	raw, ok := strings.CutSuffix(raw, "\x00")
	if !ok {
		return nil, ErrNativeInventoryUnsupported
	}
	items := strings.Split(raw, "\x00")
	slices.Sort(items)
	for i, name := range items {
		if name == "" || (i > 0 && items[i-1] == name) {
			return nil, fmt.Errorf("%w: 扩展属性的名称无效", ErrNativeInventoryUnsupported)
		}
	}
	return items, nil
}
