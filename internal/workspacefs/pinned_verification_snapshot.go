//go:build unix

package workspacefs

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type snapshotManifestEntry struct {
	Path   string `json:"path"`
	Type   string `json:"type"`
	Mode   uint32 `json:"mode"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Link   string `json:"link,omitempty"`
}

func SealPinnedDirectorySnapshot(ctx context.Context, directory, packStore string, binding PinnedVerificationBinding) (PinnedVerificationRef, error) {
	var none PinnedVerificationRef
	if !validPinnedVerificationBinding(binding) {
		return none, ErrPinnedVerificationInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedVerificationTimeout)
	defer cancel()
	canonical, _, rootInfo, err := ResolveRoot(directory)
	if err != nil {
		return none, err
	}
	guard, err := newHostCredentialGuard(canonical)
	if err != nil {
		return none, err
	}
	store, err := openPinnedVerificationStore(packStore, canonical)
	if err != nil {
		return none, err
	}
	defer store.Close()

	rootStat, ok := rootInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return none, ErrRootChanged
	}
	srcRoot, err := openRootVerified(canonical, rootInfo)
	if err != nil {
		return none, err
	}
	defer srcRoot.Close()

	tarFile, err := os.CreateTemp("", "aw-snapshot-pack-")
	if err != nil {
		return none, err
	}
	defer func() {
		name := tarFile.Name()
		_ = tarFile.Close()
		_ = os.Remove(name)
	}()

	entries, treeHash, packSize, err := writeDirectorySnapshotTar(ctx, srcRoot, uint64(rootStat.Dev), guard, tarFile)
	if err != nil {
		return none, err
	}
	if packSize <= 0 || len(entries) > pinnedVerificationEntries {
		return none, ErrPinnedVerificationInvalid
	}
	if _, err := tarFile.Seek(0, io.SeekStart); err != nil {
		return none, err
	}
	packBlob, err := store.Put(tarFile)
	if err != nil || packBlob.Size != packSize {
		return none, errors.Join(ErrPinnedVerificationInvalid, err)
	}
	manifest := pinnedVerificationManifest{
		Version:      pinnedVerificationSnapshotVer,
		Kind:         pinnedVerificationSnapshotKind,
		Binding:      binding,
		Tree:         treeHash,
		ObjectFormat: "sha256",
		PackSHA256:   packBlob.Hash,
		PackSize:     packBlob.Size,
	}
	payload, err := json.Marshal(manifest)
	if err != nil {
		return none, err
	}
	if len(payload) > pinnedVerificationManifestMax {
		return none, ErrPinnedVerificationLimit
	}
	manifestBlob, err := store.Put(bytes.NewReader(payload))
	if err != nil {
		return none, err
	}
	return PinnedVerificationRef{SHA256: manifestBlob.Hash, Size: manifestBlob.Size, Tree: treeHash}, nil
}

type hostCredentialGuard struct {
	infos []os.FileInfo
}

func newHostCredentialGuard(canonical string) (hostCredentialGuard, error) {
	protected, err := NativeHostCredentialPaths()
	if err != nil {
		return hostCredentialGuard{}, err
	}
	var ancestors []os.FileInfo
	for dir := canonical; ; {
		info, err := os.Lstat(dir)
		if err != nil {
			return hostCredentialGuard{}, err
		}
		ancestors = append(ancestors, info)
		up := filepath.Dir(dir)
		if up == dir {
			break
		}
		dir = up
	}
	guard := hostCredentialGuard{infos: make([]os.FileInfo, 0, len(protected))}
	for _, candidate := range protected {
		r1, e1 := filepath.Rel(candidate, canonical)
		r2, e2 := filepath.Rel(canonical, candidate)
		if (e1 == nil && filepath.IsLocal(r1)) || (e2 == nil && filepath.IsLocal(r2)) {
			return hostCredentialGuard{}, ErrProtected
		}
		info, err := os.Stat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return hostCredentialGuard{}, err
		}
		for _, anc := range ancestors {
			if os.SameFile(info, anc) {
				return hostCredentialGuard{}, ErrProtected
			}
		}
		guard.infos = append(guard.infos, info)
	}
	return guard, nil
}

func (g hostCredentialGuard) check(info os.FileInfo) error {
	for _, p := range g.infos {
		if os.SameFile(p, info) {
			return ErrProtected
		}
	}
	return nil
}

type boundedTarSink struct {
	w         io.Writer
	written   int64
	overLimit bool
}

func (s *boundedTarSink) Write(p []byte) (int, error) {
	if int64(len(p)) > pinnedVerificationPackBytes-s.written {
		s.overLimit = true
		return 0, ErrPinnedVerificationLimit
	}
	n, err := s.w.Write(p)
	s.written += int64(n)
	return n, err
}

func writeDirectorySnapshotTar(ctx context.Context, srcRoot *os.Root, rootDev uint64, guard hostCredentialGuard, dst io.Writer) ([]snapshotManifestEntry, string, int64, error) {
	sink := &boundedTarSink{w: dst}
	tw := tar.NewWriter(sink)
	entries := []snapshotManifestEntry{}
	var totalBytes int64
	zeroTime := time.Unix(0, 0).UTC()

	var walk func(rel string, dir *os.Root) error
	walk = func(rel string, dir *os.Root) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := dir.Open(".")
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		slices.Sort(names)
		for _, name := range names {
			if name == ".git" || name == stagingDirName {
				continue
			}
			childRel := name
			if rel != "" {
				childRel = rel + "/" + name
			}
			if len(childRel) > pinnedVerificationPathMax {
				return ErrPinnedVerificationLimit
			}
			if len(entries) >= pinnedVerificationEntries {
				return ErrPinnedVerificationLimit
			}
			info, err := dir.Lstat(name)
			if err != nil {
				return err
			}
			if err := guard.check(info); err != nil {
				return err
			}
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok || uint64(st.Dev) != rootDev {
				return ErrPinnedVerificationInvalid
			}
			mode := info.Mode()
			switch {
			case mode.IsDir():
				if reservedPath(childRel) {
					continue
				}
				entries = append(entries, snapshotManifestEntry{Path: childRel, Type: "dir", Mode: uint32(mode.Perm()) & 0755})
				if err := tw.WriteHeader(&tar.Header{
					Name: childRel, Typeflag: tar.TypeDir, Mode: int64(mode.Perm() & 0755), ModTime: zeroTime,
				}); err != nil {
					return err
				}
				subDir, err := dir.OpenRoot(name)
				if err != nil {
					return err
				}
				err = walk(childRel, subDir)
				_ = subDir.Close()
				if err != nil {
					return err
				}
			case mode&os.ModeSymlink != 0:
				target, err := dir.Readlink(name)
				if err != nil {
					return err
				}
				if !validSnapshotSymlinkTarget(childRel, target) {
					return ErrPinnedVerificationInvalid
				}
				resolved, statErr := srcRoot.Stat(childRel)
				if statErr != nil {
					if !errors.Is(statErr, os.ErrNotExist) {
						return errors.Join(ErrPinnedVerificationInvalid, statErr)
					}
				} else {
					if err := guard.check(resolved); err != nil {
						return err
					}
					if rst, ok := resolved.Sys().(*syscall.Stat_t); !ok || uint64(rst.Dev) != rootDev {
						return ErrPinnedVerificationInvalid
					}
				}
				entries = append(entries, snapshotManifestEntry{
					Path: childRel, Type: "symlink", Mode: uint32(os.ModeSymlink | 0777), Link: target,
				})
				if err := tw.WriteHeader(&tar.Header{
					Name: childRel, Typeflag: tar.TypeSymlink, Linkname: target, Mode: 0777, ModTime: zeroTime,
				}); err != nil {
					return err
				}
			case mode.IsRegular():
				size := info.Size()
				if size < 0 || size > pinnedVerificationEntryBytes {
					return ErrPinnedVerificationLimit
				}
				if totalBytes > pinnedVerificationTreeBytes-size {
					return ErrPinnedVerificationLimit
				}
				totalBytes += size
				rf, err := dir.Open(name)
				if err != nil {
					return err
				}
				fInfo, err := rf.Stat()
				if err != nil || !os.SameFile(info, fInfo) || fInfo.Size() != size {
					_ = rf.Close()
					return errors.Join(ErrRootChanged, err)
				}
				perm := uint32(mode.Perm()) & 0755
				if err := tw.WriteHeader(&tar.Header{
					Name: childRel, Typeflag: tar.TypeReg, Mode: int64(perm), Size: size, ModTime: zeroTime,
				}); err != nil {
					_ = rf.Close()
					return err
				}
				fileHash := sha256.New()
				n, copyErr := io.CopyN(io.MultiWriter(tw, fileHash), rf, size)
				var extra [1]byte
				extraN, extraErr := rf.Read(extra[:])
				_ = rf.Close()
				if copyErr != nil || n != size || extraN != 0 || (extraErr != nil && !errors.Is(extraErr, io.EOF)) {
					return errors.Join(ErrRootChanged, copyErr, extraErr)
				}
				entries = append(entries, snapshotManifestEntry{
					Path: childRel, Type: "file", Mode: perm, Size: size, SHA256: hex.EncodeToString(fileHash.Sum(nil)),
				})
			default:
				return ErrPinnedVerificationInvalid
			}
		}
		return nil
	}
	if err := walk("", srcRoot); err != nil {
		if sink.overLimit {
			return nil, "", 0, ErrPinnedVerificationLimit
		}
		return nil, "", 0, err
	}
	if err := tw.Close(); err != nil {
		if sink.overLimit {
			return nil, "", 0, ErrPinnedVerificationLimit
		}
		return nil, "", 0, err
	}
	treeHash, err := digestSnapshotEntries(entries)
	if err != nil {
		return nil, "", 0, err
	}
	return entries, treeHash, sink.written, nil
}

func materializePinnedSnapshot(ctx context.Context, dest string, manifest pinnedVerificationManifest, pack io.Reader) error {
	destInfo, err := os.Lstat(dest)
	if err != nil || !privateStageDir(destInfo) {
		return errors.Join(ErrRootChanged, err)
	}
	destRoot, err := openRootVerified(dest, destInfo)
	if err != nil {
		return err
	}
	defer destRoot.Close()

	packHash := sha256.New()
	limited := &io.LimitedReader{R: pack, N: manifest.PackSize + 1}
	tr := tar.NewReader(io.TeeReader(limited, packHash))

	entries := []snapshotManifestEntry{}
	seen := make(map[string]bool)
	var totalBytes int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.Join(ErrPinnedVerificationInvalid, err)
		}
		if len(entries) >= pinnedVerificationEntries {
			return ErrPinnedVerificationLimit
		}
		rel, ok := validSnapshotEntryPath(hdr.Name)
		if !ok || seen[rel] {
			return ErrPinnedVerificationInvalid
		}
		seen[rel] = true
		if err := ensureSnapshotParentDir(destRoot, path.Dir(rel)); err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := ensureSnapshotParentDir(destRoot, rel); err != nil {
				return err
			}
			entries = append(entries, snapshotManifestEntry{
				Path: rel, Type: "dir", Mode: uint32(hdr.Mode) & 0755,
			})
		case tar.TypeSymlink:
			if !validSnapshotSymlinkTarget(rel, hdr.Linkname) {
				return ErrPinnedVerificationInvalid
			}
			if err := destRoot.Symlink(hdr.Linkname, rel); err != nil {
				return err
			}
			entries = append(entries, snapshotManifestEntry{
				Path: rel, Type: "symlink", Mode: uint32(os.ModeSymlink | 0777), Link: hdr.Linkname,
			})
		case tar.TypeReg:
			if hdr.Size < 0 || hdr.Size > pinnedVerificationEntryBytes {
				return ErrPinnedVerificationLimit
			}
			if totalBytes > pinnedVerificationTreeBytes-hdr.Size {
				return ErrPinnedVerificationLimit
			}
			totalBytes += hdr.Size
			out, err := destRoot.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(0400)|(fs.FileMode(hdr.Mode)&0555))
			if err != nil {
				return err
			}
			fileHash := sha256.New()
			n, copyErr := io.Copy(io.MultiWriter(out, fileHash), tr)
			closeErr := out.Close()
			if copyErr != nil || closeErr != nil || n != hdr.Size {
				return errors.Join(ErrPinnedVerificationInvalid, copyErr, closeErr)
			}
			entries = append(entries, snapshotManifestEntry{
				Path: rel, Type: "file", Mode: uint32(hdr.Mode) & 0755, Size: hdr.Size, SHA256: hex.EncodeToString(fileHash.Sum(nil)),
			})
		default:
			return ErrPinnedVerificationInvalid
		}
	}
	if _, err := io.Copy(io.Discard, io.TeeReader(limited, packHash)); err != nil {
		return errors.Join(ErrPinnedVerificationInvalid, err)
	}
	if limited.N != 1 || hex.EncodeToString(packHash.Sum(nil)) != manifest.PackSHA256 {
		return ErrPinnedVerificationInvalid
	}
	treeHash, err := digestSnapshotEntries(entries)
	if err != nil || treeHash != manifest.Tree {
		return errors.Join(ErrPinnedVerificationInvalid, err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Type == "symlink" {
			if _, err := destRoot.Stat(entry.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return errors.Join(ErrPinnedVerificationInvalid, err)
			}
		}
	}
	return nil
}

func validSnapshotEntryPath(raw string) (string, bool) {
	if raw == "" || len(raw) > pinnedVerificationPathMax || strings.ContainsRune(raw, '\x00') ||
		strings.ContainsRune(raw, '\\') || strings.HasPrefix(raw, "/") {
		return "", false
	}
	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || reservedPath(clean) {
		return "", false
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == ".git" || seg == stagingDirName {
			return "", false
		}
	}
	return clean, true
}

func validSnapshotSymlinkTarget(rel, target string) bool {
	if target == "" || strings.ContainsRune(target, '\x00') || strings.ContainsRune(target, '\\') ||
		strings.HasPrefix(target, "/") || filepath.IsAbs(target) {
		return false
	}
	joined := path.Clean(path.Join(path.Dir(rel), filepath.ToSlash(target)))
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return false
	}
	if joined != "." {
		for _, seg := range strings.Split(joined, "/") {
			if seg == ".git" || seg == stagingDirName {
				return false
			}
		}
	}
	return true
}

func ensureSnapshotParentDir(root *os.Root, rel string) error {
	if rel == "." || rel == "" {
		return nil
	}
	cur := ""
	for _, seg := range strings.Split(rel, "/") {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		info, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := root.Mkdir(cur, 0700); mkErr != nil {
				return mkErr
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return ErrPinnedVerificationInvalid
		}
	}
	return nil
}

func digestSnapshotEntries(entries []snapshotManifestEntry) (string, error) {
	slices.SortFunc(entries, func(a, b snapshotManifestEntry) int {
		return cmp.Compare(a.Path, b.Path)
	})
	raw, err := json.Marshal(entries)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
