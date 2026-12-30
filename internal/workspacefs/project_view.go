package workspacefs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type ProjectView struct {
	source, work, base NativeInventoryRoot
	protected          map[string]bool
	origins            map[uint64]string
	entries            []NativeInventoryEntry
	changes            map[string]projectViewChange
	budget             patchBudget
}

type projectViewChange struct {
	NativeInventoryChange
	blocked bool
	target  *NativeInventoryEntry
}

type ProjectViewFile = ProjectFile

func (f *ProjectViewFile) patchMode() string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("100%03o", f.Mode)
}

func openProjectViewRoot(root NativeInventoryRoot, private bool) (*Root, error) {
	name, key, info, err := ResolveRoot(root.Path)
	if err != nil || name != root.Path || key != root.ResourceKey || !validNativeRoot(root) || private && !privateStageDir(info) {
		return nil, errors.Join(ErrRootChanged, err)
	}
	return Open(name, info)
}

func separateViewDirectories(roots map[string]os.FileInfo) error {
	for dir := range roots {
		for name := dir; ; name = filepath.Dir(name) {
			info, err := os.Stat(name)
			if err != nil {
				return err
			}
			for path, other := range roots {
				if path != dir && os.SameFile(info, other) {
					return ErrConflict
				}
			}
			if name == filepath.Dir(name) {
				break
			}
		}
	}
	return nil
}

func PrepareProjectView(ctx context.Context, source, work NativeInventoryRoot, recoveryDir string) (*ProjectView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	original, err := openProjectViewRoot(source, false)
	if err != nil {
		return nil, err
	}
	defer original.Close()
	copyDir, err := openProjectViewRoot(work, true)
	if err != nil {
		return nil, err
	}
	defer copyDir.Close()
	recovery, info, err := openNativeInventoryStore(recoveryDir)
	if err != nil {
		return nil, err
	}
	defer recovery.Close()
	roots := map[string]os.FileInfo{source.Path: original.identity, work.Path: copyDir.identity, recoveryDir: info}
	if len(roots) != 3 {
		return nil, ErrConflict
	}
	if err := separateViewDirectories(roots); err != nil {
		return nil, err
	}
	items, err := fs.ReadDir(copyDir.root.FS(), ".")
	if err != nil || len(items) != 0 {
		return nil, errors.Join(ErrStage, err)
	}
	if err := recovery.Mkdir("base", 0700); err != nil {
		return nil, err
	}
	base, err := recovery.OpenRoot("base")
	if err != nil {
		return nil, err
	}
	defer base.Close()
	held, err := base.Stat(".")
	if err != nil {
		return nil, err
	}
	key, err := directoryResourceKey(held)
	if err != nil {
		return nil, err
	}
	view := &ProjectView{source: source, work: work, base: NativeInventoryRoot{Path: filepath.Join(recoveryDir, "base"), ResourceKey: key}}
	view.protected = make(map[string]bool)
	for _, name := range slices.Concat(source.Protected, work.Protected) {
		view.protected[strings.ToLower(name)] = true
	}
	view.origins = make(map[uint64]string)
	initial, err := view.scan(ctx, original, base, copyDir.root)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(copyDir.checkRoot(), nativeInventoryStoreUnchanged(view.base.Path, held)); err != nil {
		return nil, err
	}
	view.entries = initial.entries
	return view, nil
}

func excludedProjectViewPath(name string, protected map[string]bool) bool {
	if !validPath(name, false) || !referencePath(name) || protected[strings.ToLower(name)] {
		return true
	}
	part := strings.ToLower(path.Base(name))
	switch part {
	case ".cache", ".docker", ".pypirc", "id_ecdsa":
		return true
	}
	return strings.HasPrefix(part, ".agent-workspace-apply-") || strings.HasSuffix(part, ".pem")
}

type projectViewScan struct {
	entries  []NativeInventoryEntry
	moved    map[string]string
	excluded bool
}

func (v *ProjectView) scan(ctx context.Context, dir *Root, base, work *os.Root) (projectViewScan, error) {
	var budget nativeInventoryBudget
	var scan projectViewScan
	var copies []*os.Root
	if work != nil {
		copies = []*os.Root{base, work}
	} else {
		scan.moved = make(map[string]string)
	}
	mount, err := worktreeDiscardMount(dir.path, dir.identity)
	if err != nil {
		return projectViewScan{}, err
	}
	buf := make([]byte, 64<<10)
	err = fs.WalkDir(dir.root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) (err error) {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if err := budget.entry(name); err != nil {
			return err
		}
		if excludedProjectViewPath(name, v.protected) {
			scan.excluded = true
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && (!info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1) {
			if work != nil {
				v.protected[strings.ToLower(name)] = true
				return nil
			}
			return ErrNativeInventoryUnsupported
		}
		current, err := worktreeDiscardMount(filepath.Join(dir.path, name), info)
		if err != nil || current != mount {
			return errors.Join(ErrNativeInventoryUnsupported, err)
		}
		if info.IsDir() {
			for _, dest := range copies {
				if err := dest.Mkdir(name, 0700); err != nil {
					return err
				}
			}
			return nil
		}
		if info.Size() > nativeInventoryFile || budget.charge(info.Size()) != nil {
			return ErrNativeInventoryLimit
		}
		hash := sha256.New()
		writers := []io.Writer{hash}
		for _, dest := range copies {
			file, err := dest.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, file.Close()) }()
			if err := file.Chmod(info.Mode().Perm()); err != nil {
				return err
			}
			if dest == work {
				created, err := file.Stat()
				if err != nil {
					return err
				}
				v.origins[created.Sys().(*syscall.Stat_t).Ino] = name
			}
			writers = append(writers, file)
		}
		if err := streamProjectFile(ctx, dir.root, name, info, io.MultiWriter(writers...), buf); err != nil {
			return err
		}
		if work == nil {
			if old := v.origins[info.Sys().(*syscall.Stat_t).Ino]; old != "" && old != name {
				scan.moved[old] = name
			}
		}
		scan.entries = append(scan.entries, NativeInventoryEntry{Path: name, Kind: "file", Size: info.Size(), Mode: uint32(info.Mode().Perm()), SHA256: hex.EncodeToString(hash.Sum(nil))})
		return nil
	})
	if err != nil {
		return projectViewScan{}, err
	}
	slices.SortFunc(scan.entries, func(a, b NativeInventoryEntry) int { return strings.Compare(a.Path, b.Path) })
	return scan, dir.checkRoot()
}

func streamProjectFile(ctx context.Context, dir *os.Root, name string, info os.FileInfo, to io.Writer, buf []byte) error {
	parent, err := openDirAt(dir, path.Dir(name))
	if err != nil {
		return err
	}
	defer parent.Close()
	f, err := parent.OpenFile(path.Base(name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !sameFileState(info, before) || before.Sys().(*syscall.Stat_t).Nlink != 1 {
		return errors.Join(ErrConflict, err)
	}
	n, err := io.CopyBuffer(to, nativeInventoryReader{ctx: ctx, src: io.LimitReader(f, info.Size()+1)}, buf)
	if err != nil {
		return err
	}
	end, err := dir.Lstat(name)
	if err != nil || n != info.Size() || !sameFileState(before, end) || end.Sys().(*syscall.Stat_t).Nlink != 1 {
		return errors.Join(ErrConflict, err)
	}
	return nil
}

func (v *ProjectView) openVersions() (base, work *Root, err error) {
	root, key, _, err := ResolveRoot(v.source.Path)
	if err != nil || root != v.source.Path || key != v.source.ResourceKey {
		return nil, nil, errors.Join(ErrRootChanged, err)
	}
	base, err = openProjectViewRoot(v.base, true)
	if err != nil {
		return nil, nil, err
	}
	work, err = openProjectViewRoot(v.work, true)
	if err != nil {
		return nil, nil, errors.Join(err, base.Close())
	}
	return base, work, nil
}

func (v *ProjectView) Changes(ctx context.Context, existing map[string]bool) ([]domain.FileChange, bool, error) {
	v.changes = nil
	base, work, err := v.openVersions()
	if err != nil {
		return nil, false, err
	}
	defer base.Close()
	defer work.Close()
	snapshot, err := v.scan(ctx, work, nil, nil)
	if err != nil {
		return nil, false, err
	}
	diff := compareNativeEntries(v.work.ResourceKey, v.entries, snapshot.entries)
	if len(diff) > maxChangeFiles {
		return nil, false, ErrNativeInventoryLimit
	}
	v.budget = patchBudget{remaining: maxChangePatch, cells: 16 << 20}
	files := make([]domain.FileChange, 0, len(diff))
	changes := make(map[string]projectViewChange, len(diff))
	var deletes []domain.FileChange
	partial := snapshot.excluded
	for _, change := range diff {
		a, b, err := readViewChange(ctx, base, work, change)
		if err != nil {
			return nil, false, err
		}
		var preexisting *bool
		if existing != nil {
			changed := existing[change.Path]
			preexisting = &changed
		}
		file := v.budget.projectChange(change.Path, a, b, preexisting)
		partial = partial || file.Partial
		if b == nil {
			deletes = append(deletes, file)
		} else {
			files = append(files, file)
		}
		changes[change.Path] = projectViewChange{NativeInventoryChange: change}
	}
	if err := errors.Join(ctx.Err(), base.checkRoot(), work.checkRoot()); err != nil {
		return nil, false, err
	}
	for i, file := range deletes {
		change := changes[file.Path]
		destination := snapshot.moved[file.Path]
		target := changes[destination].After
		needsTarget := destination != "" || len(files) != 0
		if partial || needsTarget && (target == nil || target.SHA256 != change.Before.SHA256) {
			deletes[i].Attribution = "conflict"
			change.blocked = true
		} else {
			change.target = target
		}
		changes[file.Path] = change
	}
	v.changes = changes
	files = append(files, deletes...)
	if snapshot.excluded {
		return files, true, ErrNativeInventoryIncomplete
	}
	return files, partial, nil
}

func (v *ProjectView) AppliedChange(file domain.FileChange, before *ProjectFile, result ProjectApplyResult) domain.FileChange {
	if sameProjectFile(before, result.Current) {
		return file
	}
	change := v.changes[file.Path]
	change.Before = artifactViewEntry(file.Path, result.Current)
	change.After = artifactViewEntry(file.Path, result.Result)
	v.changes[file.Path] = change
	v.budget.remaining += len(file.Patch)
	return v.budget.projectChange(file.Path, result.Current, result.Result, file.Preexisting)
}

func (budget *patchBudget) projectChange(name string, a, b *ProjectFile, preexisting *bool) domain.FileChange {
	record := worktreeChange{code: 'M', path: name}
	var before, after []byte
	if a == nil {
		record.code = 'A'
	} else {
		before = a.Data
	}
	if b == nil {
		record.code = 'D'
	} else {
		after = b.Data
	}
	file := domain.FileChange{WorktreeDiffFile: record.file(), Attribution: "isolated"}
	file.Preexisting = preexisting
	oldMode, newMode := a.patchMode(), b.patchMode()
	switch {
	case len(before) > maxSampleBytes || len(after) > maxSampleBytes:
		file.Partial = true
	case !utf8.Valid(before) || !utf8.Valid(after) || bytes.IndexByte(before, 0) >= 0 || bytes.IndexByte(after, 0) >= 0:
		file.Binary = true
		if oldMode != newMode {
			budget.textPatch(&file, nil, nil, oldMode, newMode)
		}
	default:
		budget.textPatch(&file, before, after, oldMode, newMode)
	}
	if len(file.Patch) > budget.remaining {
		file.Patch, file.Partial = "", true
	}
	budget.remaining -= len(file.Patch)
	return file
}

func (v *ProjectView) Read(ctx context.Context, name string) (*ProjectViewFile, *ProjectViewFile, error) {
	change, ok := v.changes[name]
	if !ok {
		return nil, nil, ErrPath
	}
	if change.blocked {
		return nil, nil, errors.Join(ErrConflict, errors.New("无法核实文件去向，保留原文件"))
	}
	base, work, err := v.openVersions()
	if err != nil {
		return nil, nil, err
	}
	defer base.Close()
	defer work.Close()
	if target := change.target; target != nil {
		if _, err := readViewVersion(ctx, work, target.Path, target); err != nil {
			return nil, nil, errors.Join(ErrConflict, err)
		}
		source, err := openProjectViewRoot(v.source, false)
		if err != nil {
			return nil, nil, err
		}
		defer source.Close()
		if _, err := readViewVersion(ctx, source, target.Path, target); err != nil {
			return nil, nil, errors.Join(ErrConflict, errors.New("移动目标尚未核实，保留原文件"), err)
		}
		from, err := source.root.Lstat(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, errors.Join(ErrConflict, err)
		}
		to, err := source.root.Lstat(target.Path)
		if err != nil || from != nil && os.SameFile(from, to) {
			return nil, nil, errors.Join(ErrConflict, err)
		}
	}
	return readViewChange(ctx, base, work, change.NativeInventoryChange)
}

func readViewChange(ctx context.Context, base, work *Root, change NativeInventoryChange) (*ProjectViewFile, *ProjectViewFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	before, err := readViewVersion(ctx, base, change.Path, change.Before)
	if err != nil {
		return nil, nil, err
	}
	after, err := readViewVersion(ctx, work, change.Path, change.After)
	if err != nil {
		return nil, nil, err
	}
	return before, after, nil
}

func readViewVersion(ctx context.Context, dir *Root, name string, expected *NativeInventoryEntry) (*ProjectViewFile, error) {
	info, err := dir.root.Lstat(name)
	if expected == nil && errors.Is(err, os.ErrNotExist) {
		parent, err := openDirAt(dir.root, path.Dir(name))
		if err == nil {
			return nil, errors.Join(parent.Close(), dir.checkRoot())
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, dir.checkRoot()
		}
		return nil, err
	}
	if err != nil || expected == nil || !info.Mode().IsRegular() || info.Size() != expected.Size || uint32(info.Mode().Perm()) != expected.Mode {
		return nil, errors.Join(ErrConflict, err)
	}
	if info.Size() > maxSamplesBytes {
		return nil, ErrNativeInventoryLimit
	}
	var data bytes.Buffer
	data.Grow(int(info.Size()))
	if err := streamProjectFile(ctx, dir.root, name, info, &data, nil); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data.Bytes())
	if hex.EncodeToString(sum[:]) != expected.SHA256 {
		return nil, ErrConflict
	}
	return &ProjectViewFile{Data: data.Bytes(), Mode: info.Mode().Perm()}, dir.checkRoot()
}
