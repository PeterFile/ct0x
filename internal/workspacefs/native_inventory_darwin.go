package workspacefs

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func nativeInventoryBootID() (string, error) {
	raw, err := unix.Sysctl("kern.bootsessionuuid")
	id := strings.ToLower(raw)
	if err != nil || !validNativeInventoryBootID(id) {
		return "", errors.Join(ErrNativeInventoryUnsupported, err)
	}
	return id, nil
}

type darwinInventory struct {
	ctx    context.Context
	budget *nativeInventoryBudget
	tree   nativeInventoryTree
	device int32
	buffer []byte
}

func captureNativeInventoryRoot(ctx context.Context, root NativeInventoryRoot, budget *nativeInventoryBudget) (nativeInventoryTree, error) {
	var empty nativeInventoryTree
	if len(root.Protected) != 0 {
		return empty, ErrNativeInventoryUnsupported
	}
	dir, err := openNativeInventoryRoot(root)
	if err != nil {
		return empty, err
	}
	defer dir.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil {
		return empty, err
	}
	var volume unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &volume); err != nil {
		return empty, err
	}
	if volume.Flags&unix.MNT_LOCAL == 0 || unix.ByteSliceToString(volume.Fstypename[:]) != "apfs" {
		return empty, ErrNativeInventoryUnsupported
	}
	mount := uint64(uint32(volume.Fsid.Val[0]))<<32 | uint64(uint32(volume.Fsid.Val[1]))
	if mount == 0 {
		return empty, ErrNativeInventoryUnsupported
	}
	s := darwinInventory{ctx: ctx, budget: budget, tree: nativeInventoryTree{Root: root, Mount: mount}, device: st.Dev, buffer: make([]byte, 64<<10)}
	if err := s.visit(dir, ".", st, 0); err != nil {
		return empty, err
	}
	current, err := openNativeInventoryRoot(root)
	if err != nil {
		return empty, err
	}
	defer current.Close()
	var end unix.Stat_t
	if err := unix.Fstat(int(current.Fd()), &end); err != nil || !sameDarwinEntry(st, end) {
		return empty, errors.Join(ErrRootChanged, err)
	}
	return s.tree, nil
}

func sameDarwinEntry(a, b unix.Stat_t) bool {
	a.Atim, b.Atim = unix.Timespec{}, unix.Timespec{}
	return a == b
}

func (s *darwinInventory) visit(f *os.File, relative string, start unix.Stat_t, depth int) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if depth > nativeInventoryDepth {
		return ErrNativeInventoryLimit
	}
	if err := s.budget.entry(relative); err != nil {
		return err
	}
	fd := int(f.Fd())
	var current unix.Stat_t
	if err := unix.Fstat(fd, &current); err != nil || !sameDarwinEntry(start, current) {
		return errors.Join(ErrConflict, err)
	}
	meta, err := s.metadata(fd, current)
	if err != nil {
		return err
	}
	entry := NativeInventoryEntry{Path: relative, Mode: uint32(current.Mode), UID: current.Uid, GID: current.Gid, Flags: uint64(current.Flags),
		ModSec: current.Mtim.Sec, ModNSec: uint32(current.Mtim.Nsec), MetadataSHA256: meta}
	switch current.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		entry.Kind = "directory"
		for {
			if err := s.ctx.Err(); err != nil {
				return err
			}
			children, readErr := f.ReadDir(256)
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return readErr
			}
			for _, child := range children {
				if err := s.scan(fd, relative, child.Name(), depth+1); err != nil {
					return err
				}
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
		}
	case unix.S_IFREG:
		if current.Nlink != 1 {
			return ErrNativeInventoryUnsupported
		}
		if current.Size > nativeInventoryFile {
			return ErrNativeInventoryLimit
		}
		if err := s.budget.charge(current.Size); err != nil {
			return err
		}
		digest := sha256.New()
		n, err := io.CopyBuffer(s.budget.samples.capture(digest, s.tree.Root.ResourceKey, relative, current.Size, nativeIdentity{device: uint64(current.Dev), inode: current.Ino, modified: current.Mtim.Sec*1e9 + current.Mtim.Nsec}), nativeInventoryReader{ctx: s.ctx, src: io.LimitReader(f, current.Size+1)}, s.buffer)
		if err != nil || n != current.Size {
			return errors.Join(ErrConflict, err)
		}
		entry.Kind, entry.Size, entry.SHA256 = "file", n, hex.EncodeToString(digest.Sum(nil))
	default:
		return ErrNativeInventoryUnsupported
	}
	if err := unix.Fstat(fd, &current); err != nil || !sameDarwinEntry(start, current) {
		return errors.Join(ErrConflict, err)
	}
	s.tree.Entries = append(s.tree.Entries, entry)
	return nil
}

func (s *darwinInventory) scan(parent int, base, name string, depth int) error {
	if !utf8.ValidString(name) || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return ErrNativeInventoryUnsupported
	}
	var before, after unix.Stat_t
	if err := unix.Fstatat(parent, name, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if before.Dev != s.device {
		return ErrNativeInventoryUnsupported
	}
	flags := unix.O_CLOEXEC | unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK
	switch before.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		flags |= unix.O_DIRECTORY
	case unix.S_IFREG:
		if before.Nlink != 1 {
			return ErrNativeInventoryUnsupported
		}
	default:
		return ErrNativeInventoryUnsupported
	}
	fd, err := unix.Openat(parent, name, flags, 0)
	if err != nil {
		return err
	}
	child := os.NewFile(uintptr(fd), name)
	defer child.Close()
	if err := s.visit(child, path.Join(base, name), before, depth); err != nil {
		return err
	}
	if err := unix.Fstatat(parent, name, &after, unix.AT_SYMLINK_NOFOLLOW); err != nil || !sameDarwinEntry(before, after) {
		return errors.Join(ErrConflict, err)
	}
	return nil
}

func (s *darwinInventory) metadata(fd int, st unix.Stat_t) (string, error) {
	digest := sha256.New()
	for _, part := range []uint64{st.Ino, uint64(st.Gen), uint64(st.Btim.Sec), uint64(st.Btim.Nsec), uint64(st.Ctim.Sec), uint64(st.Ctim.Nsec)} {
		binary.BigEndian.PutUint64(s.buffer, part)
		_, _ = digest.Write(s.buffer[:8])
	}
	n, err := unix.Flistxattr(fd, s.buffer)
	if err != nil || n < 0 || n > len(s.buffer) {
		return "", errors.Join(ErrNativeInventoryUnsupported, err)
	}
	if n > 0 {
		if err := s.budget.charge(int64(n)); err != nil {
			return "", err
		}
		names, err := nativeAttributeNames(string(s.buffer[:n]))
		if err != nil {
			return "", err
		}
		for _, name := range names {
			if err := s.ctx.Err(); err != nil {
				return "", err
			}
			n, err := unix.Fgetxattr(fd, name, s.buffer)
			if err != nil || n < 0 || n > len(s.buffer) {
				return "", errors.Join(ErrNativeInventoryUnsupported, err)
			}
			if err := s.budget.charge(int64(n)); err != nil {
				return "", err
			}
			_, _ = io.WriteString(digest, name+"\x00")
			var length [8]byte
			binary.BigEndian.PutUint64(length[:], uint64(n))
			_, _ = digest.Write(length[:])
			_, _ = digest.Write(s.buffer[:n])
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
