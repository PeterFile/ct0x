//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

type mutationDirs struct {
	source, target, namespace *os.Root
}

func (d mutationDirs) close() error {
	var err error
	for _, held := range []*os.Root{d.target, d.namespace, d.source} {
		if held != nil {
			err = errors.Join(err, held.Close())
		}
	}
	return err
}

func mutationDirIdentity(name string, info os.FileInfo) (FileMutationDirectory, error) {
	effect, err := treeIdentity(name, "directory", info)
	return FileMutationDirectory{Path: name, Dev: effect.Dev, Ino: effect.Ino}, err
}

func readMutationDirID(held *os.Root, name string, private bool) (FileMutationDirectory, error) {
	info, err := held.Stat(".")
	if err != nil {
		return FileMutationDirectory{}, err
	}
	if private && !privateStageDir(info) {
		return FileMutationDirectory{}, ErrStage
	}
	if !info.IsDir() {
		return FileMutationDirectory{}, ErrNotDirectory
	}
	return mutationDirIdentity(name, info)
}

func openQuarantineRoot(workspacePath, quarantinePath string, create bool) (*os.Root, FileMutationDirectory, error) {
	if !validQuarantinePath(quarantinePath) {
		return nil, FileMutationDirectory{}, ErrPath
	}
	evalWorkspace, err := filepath.EvalSymlinks(workspacePath)
	if err != nil {
		return nil, FileMutationDirectory{}, errors.Join(ErrRootChanged, err)
	}
	parentDir, base := filepath.Dir(quarantinePath), filepath.Base(quarantinePath)
	if base == "" || base == "." || base == ".." || base == "/" || base == stagingDirName {
		return nil, FileMutationDirectory{}, ErrPath
	}
	canonicalParent, _, parentInfo, err := ResolveRoot(parentDir)
	if err != nil {
		return nil, FileMutationDirectory{}, err
	}
	canonicalQ := filepath.Join(canonicalParent, base)
	for _, pair := range [][2]string{{evalWorkspace, canonicalQ}, {workspacePath, quarantinePath}, {evalWorkspace, quarantinePath}} {
		r1, e1 := filepath.Rel(pair[0], pair[1])
		r2, e2 := filepath.Rel(pair[1], pair[0])
		if e1 != nil || e2 != nil || filepath.IsLocal(r1) || filepath.IsLocal(r2) {
			return nil, FileMutationDirectory{}, ErrPath
		}
	}
	parentRoot, err := openRootVerified(canonicalParent, parentInfo)
	if err != nil {
		return nil, FileMutationDirectory{}, err
	}
	defer parentRoot.Close()

	if create {
		if err := parentRoot.Mkdir(base, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, FileMutationDirectory{}, err
		}
	}
	info, err := parentRoot.Lstat(base)
	if err != nil || !privateStageDir(info) {
		return nil, FileMutationDirectory{}, errors.Join(ErrStage, err)
	}
	if err := checkHostCredentialTarget(parentRoot, base, info); err != nil {
		return nil, FileMutationDirectory{}, err
	}
	nsRoot, err := parentRoot.OpenRoot(base)
	if err != nil {
		return nil, FileMutationDirectory{}, errors.Join(ErrStage, err)
	}
	held, err := nsRoot.Stat(".")
	if err != nil || !privateStageDir(held) || !os.SameFile(info, held) {
		return nil, FileMutationDirectory{}, errors.Join(ErrStage, err, nsRoot.Close())
	}
	id, err := mutationDirIdentity(base, held)
	if err != nil {
		return nil, FileMutationDirectory{}, errors.Join(err, nsRoot.Close())
	}
	return nsRoot, id, nil
}

func openRootVerified(canonical string, info os.FileInfo) (*os.Root, error) {
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !actual.IsDir() || !os.SameFile(info, actual) {
		return nil, errors.Join(ErrRootChanged, err, root.Close())
	}
	return root, nil
}

func (r *Root) openMutationParent(ctx context.Context, name string) (*os.Root, FileMutationDirectory, error) {
	target, err := r.locateTreeAnchor(ctx, name)
	if err != nil {
		return nil, FileMutationDirectory{}, err
	}
	if len(target.suffix) != 1 {
		return nil, FileMutationDirectory{}, errors.Join(os.ErrNotExist, target.parent.Close())
	}
	identity, err := readMutationDirID(target.parent, target.ancestor, false)
	if err != nil {
		return nil, FileMutationDirectory{}, errors.Join(err, target.parent.Close())
	}
	return target.parent, identity, nil
}

func sameMutationDir(want, actual FileMutationDirectory, expectedDev uint64) bool {
	return actual.Path == want.Path && actual.Ino == want.Ino && actual.Dev == expectedDev
}

func verifyMutationParent(r *Root, held *os.Root, want FileMutationDirectory, leaf string, expectedDev uint64) error {
	actual, err := readMutationDirID(held, want.Path, false)
	if err != nil || !sameMutationDir(want, actual, expectedDev) {
		return errors.Join(ErrConflict, err)
	}
	if err := r.verifyDir(want.Path, held); err != nil {
		return err
	}
	if err := checkReservedTarget(held, leaf); err != nil {
		return err
	}
	return checkHostCredentialTarget(held, leaf, nil)
}

func (r *Root) verifyMutationRoot(want FileMutationDirectory, allowRemountedVolume bool) (uint64, error) {
	if err := r.checkRoot(); err != nil {
		return 0, err
	}
	identity, err := mutationDirIdentity(".", r.identity)
	if err != nil {
		return 0, errors.Join(ErrRootChanged, err)
	}
	expectedDev := want.Dev
	if allowRemountedVolume {
		expectedDev = identity.Dev
	}
	if !sameMutationDir(want, identity, expectedDev) {
		return 0, ErrRootChanged
	}
	return expectedDev, nil
}

func (d mutationDirs) verify(ctx context.Context, r *Root, plan FileMutationPlan, expectedDev uint64, allowRemountedVolume bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	actualDev, err := r.verifyMutationRoot(plan.Root, allowRemountedVolume)
	if err != nil {
		return err
	}
	if actualDev != expectedDev {
		return ErrRootChanged
	}
	if err := verifyMutationParent(r, d.source, plan.SourceParent, path.Base(plan.SourceBefore.Path), expectedDev); err != nil {
		return err
	}
	if plan.Stage != nil {
		return d.verifyStage(plan.Stage, expectedDev)
	}
	if d.namespace != nil {
		if err := verifyStaging(d.target, d.namespace); err != nil {
			return err
		}
	}
	return verifyMutationParent(r, d.target, plan.DestinationParent, path.Base(plan.Destination), expectedDev)
}

func (d mutationDirs) verifyStage(stage *FileMutationStage, expectedDev uint64) error {
	if d.namespace == nil || d.target == nil {
		return ErrStage
	}
	current, err := d.namespace.Lstat(stage.Container.Path)
	if err != nil || !privateStageDir(current) {
		return errors.Join(ErrStage, err)
	}
	named, err := mutationDirIdentity(stage.Container.Path, current)
	if err != nil || !sameMutationDir(stage.Container, named, expectedDev) {
		return errors.Join(ErrStage, err)
	}
	for _, binding := range []struct {
		held *os.Root
		want FileMutationDirectory
	}{{d.namespace, stage.Namespace}, {d.target, stage.Container}} {
		actual, err := readMutationDirID(binding.held, binding.want.Path, true)
		if err != nil || !sameMutationDir(binding.want, actual, expectedDev) {
			return errors.Join(ErrStage, err)
		}
	}
	return nil
}

func (d mutationDirs) checkStageEntries(stage *FileMutationStage, occupied bool) error {
	dir, err := d.target.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if occupied && len(names) == 1 && names[0] == stage.Slot || !occupied && len(names) == 0 {
		return nil
	}
	return ErrStage
}

func (d mutationDirs) requireEmptyTarget(plan FileMutationPlan) error {
	if err := absent(d.target, path.Base(plan.targetPath())); err != nil {
		return err
	}
	if plan.Stage != nil {
		return d.checkStageEntries(plan.Stage, false)
	}
	return nil
}

func mutationAbsentAt(dir *os.File, name string) error {
	err := unix.Fstatat(int(dir.Fd()), name, &unix.Stat_t{}, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.Join(ErrConflict, err)
}

func mutationNamedRevision(dir, file *os.File, name string) (string, error) {
	var held, named unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &held); err != nil {
		return "", err
	}
	if err := unix.Fstatat(int(dir.Fd()), name, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return "", err
	}
	revision := fileRevision(held)
	if revision != fileRevision(named) {
		return "", ErrConflict
	}
	return revision, nil
}

type mutationEntry struct {
	file     *os.File
	effect   CreateTreeEffect
	revision string
}

func inspectHeldMutationEntry(ctx context.Context, file, dir *os.File, name string, limit int64) (CreateTreeEffect, string, error) {
	actual, err := readHeldBytes(ctx, file, dir, path.Base(name), limit)
	if err != nil {
		return CreateTreeEffect{}, "", err
	}
	info, err := file.Stat()
	if err != nil {
		return CreateTreeEffect{}, "", err
	}
	current, err := mutationNamedRevision(dir, file, path.Base(name))
	if err != nil || current != actual.Revision {
		return CreateTreeEffect{}, "", errors.Join(ErrConflict, err)
	}
	state, err := treeIdentity(name, "file", info)
	state.SHA256, state.Size, state.Mode = actual.SHA256, int64(len(actual.Data)), actual.Mode
	return state, current, err
}

func inspectMutationEntry(ctx context.Context, parent *os.Root, name string, limit int64) (mutationEntry, error) {
	dir, err := parent.Open(".")
	if err != nil {
		return mutationEntry{}, err
	}
	defer dir.Close()
	file, _, err := openByteFile(ctx, parent, dir, path.Base(name))
	if errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrConflict) {
		return mutationEntry{effect: missingMutationEntry(name)}, mutationAbsentAt(dir, path.Base(name))
	}
	if err != nil {
		return mutationEntry{}, err
	}
	effect, revision, err := inspectHeldMutationEntry(ctx, file, dir, name, limit)
	if err != nil {
		return mutationEntry{}, errors.Join(err, file.Close())
	}
	return mutationEntry{file: file, effect: effect, revision: revision}, nil
}

func (e mutationEntry) recheck(parent *os.Root) error {
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	leaf := path.Base(e.effect.Path)
	if e.file == nil {
		return mutationAbsentAt(dir, leaf)
	}
	revision, err := mutationNamedRevision(dir, e.file, leaf)
	if err != nil || revision != e.revision {
		return errors.Join(ErrConflict, err)
	}
	return nil
}

func validFileMutationPlan(plan FileMutationPlan) bool {
	before := plan.SourceBefore
	if !validPath(before.Path, false) || before.Kind != "file" || before.Size < 0 || !validHash(before.SHA256) ||
		len(before.Entries) != 0 || before.Ino == 0 || before.Dev != plan.SourceParent.Dev ||
		plan.Root.Path != "." || plan.Root.Ino == 0 || plan.Root.Dev != before.Dev ||
		plan.SourceParent.Path != path.Dir(before.Path) || plan.SourceParent.Ino == 0 {
		return false
	}
	switch plan.Kind {
	case FileMutationRename:
		return plan.Stage == nil && validPath(plan.Destination, false) && plan.Destination != before.Path &&
			plan.DestinationParent.Path == path.Dir(plan.Destination) && plan.DestinationParent.Ino != 0 &&
			plan.DestinationParent.Dev == before.Dev
	case FileMutationDelete:
		stage := plan.Stage
		if plan.Destination != "" || plan.DestinationParent != (FileMutationDirectory{}) || stage == nil || stage.Slot != fileMutationSlot {
			return false
		}
		ns := stage.Namespace.Path
		token := stage.Container.Path
		return ns != "" && !filepath.IsAbs(ns) && path.Base(ns) == ns && ns != "." && ns != ".." && ns != stagingDirName &&
			stage.Namespace.Ino != 0 && stage.Namespace.Dev == before.Dev &&
			validPath(token, false) && !filepath.IsAbs(token) && path.Base(token) == token &&
			stage.Container.Ino != 0 && stage.Container.Dev == before.Dev
	}
	return false
}

func (r *Root) openMutationPlan(ctx context.Context, plan FileMutationPlan, opts FileMutationObserveOptions) (mutationDirs, uint64, error) {
	var out mutationDirs
	expectedDev, err := r.verifyMutationRoot(plan.Root, opts.AllowRemountedVolume)
	if err != nil {
		return out, 0, err
	}
	source, sourceID, err := r.openMutationParent(ctx, plan.SourceBefore.Path)
	if err != nil {
		return out, 0, err
	}
	out.source = source
	if !sameMutationDir(plan.SourceParent, sourceID, expectedDev) {
		return mutationDirs{}, 0, errors.Join(ErrConflict, out.close())
	}
	if plan.Stage == nil {
		out.target, _, err = r.openMutationParent(ctx, plan.Destination)
	} else {
		var nsID FileMutationDirectory
		out.namespace, nsID, err = openQuarantineRoot(r.path, opts.QuarantineRoot, false)
		if err == nil && !sameMutationDir(plan.Stage.Namespace, nsID, expectedDev) {
			err = ErrStage
		}
		if err == nil {
			out.target, err = openDirAt(out.namespace, plan.Stage.Container.Path)
		}
		if err != nil {
			err = errors.Join(ErrStage, err)
		}
	}
	if err != nil {
		return mutationDirs{}, 0, errors.Join(err, out.close())
	}
	if err := out.verify(ctx, r, plan, expectedDev, opts.AllowRemountedVolume); err != nil {
		return mutationDirs{}, 0, errors.Join(err, out.close())
	}
	return out, expectedDev, nil
}

func (d mutationDirs) observe(ctx context.Context, r *Root, plan FileMutationPlan, expectedDev uint64, allowRemountedVolume bool, maxBytes int64) (FileMutationObservation, *os.File, error) {
	source, err := inspectMutationEntry(ctx, d.source, plan.SourceBefore.Path, maxBytes)
	if err != nil {
		return FileMutationObservation{}, nil, err
	}
	if source.file != nil {
		defer source.file.Close()
	}
	target, err := inspectMutationEntry(ctx, d.target, plan.targetPath(), maxBytes)
	if err != nil {
		return FileMutationObservation{}, nil, err
	}
	result := FileMutationObservation{Source: source.effect}
	if plan.Stage != nil {
		result.Stage = &target.effect
		err = d.checkStageEntries(plan.Stage, target.file != nil)
	} else {
		result.Destination = &target.effect
	}
	err = errors.Join(err, d.verify(ctx, r, plan, expectedDev, allowRemountedVolume), target.recheck(d.target), source.recheck(d.source))
	if err != nil {
		if target.file != nil {
			err = errors.Join(err, target.file.Close())
		}
		return FileMutationObservation{}, nil, err
	}
	return result, target.file, nil
}

func (r *Root) ObserveFileMutation(ctx context.Context, plan FileMutationPlan, maxBytes int64) (FileMutationObservation, error) {
	return r.ObserveFileMutationWithOptions(ctx, plan, maxBytes, FileMutationObserveOptions{})
}

func (r *Root) VerifyFileMutation(ctx context.Context, plan FileMutationPlan, maxBytes int64) (FileMutationObservation, error) {
	return r.VerifyFileMutationWithOptions(ctx, plan, maxBytes, FileMutationObserveOptions{})
}

func (r *Root) ObserveFileMutationWithOptions(ctx context.Context, plan FileMutationPlan, maxBytes int64, opts FileMutationObserveOptions) (FileMutationObservation, error) {
	return r.observeFileMutation(ctx, plan, opts, maxBytes, false)
}

func (r *Root) VerifyFileMutationWithOptions(ctx context.Context, plan FileMutationPlan, maxBytes int64, opts FileMutationObserveOptions) (FileMutationObservation, error) {
	return r.observeFileMutation(ctx, plan, opts, maxBytes, true)
}

func (r *Root) RootDevice() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.identity == nil {
		return 0
	}
	st, ok := r.identity.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return uint64(st.Dev)
}

func (r *Root) observeFileMutation(ctx context.Context, plan FileMutationPlan, opts FileMutationObserveOptions, maxBytes int64, sync bool) (_ FileMutationObservation, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !validByteLimit(maxBytes) {
		return FileMutationObservation{}, ErrRange
	}
	if !validFileMutationPlan(plan) {
		return FileMutationObservation{}, ErrPath
	}
	if plan.Kind == FileMutationDelete && !validQuarantinePath(opts.QuarantineRoot) {
		return FileMutationObservation{}, ErrPath
	}
	if plan.SourceBefore.Size > maxBytes {
		return FileMutationObservation{}, ErrTooLarge
	}
	dirs, expectedDev, err := r.openMutationPlan(ctx, plan, opts)
	if err != nil {
		return FileMutationObservation{}, err
	}
	defer func() { err = errors.Join(err, dirs.close()) }()
	observed, target, err := dirs.observe(ctx, r, plan, expectedDev, opts.AllowRemountedVolume, maxBytes)
	if err != nil {
		return FileMutationObservation{}, err
	}
	if target != nil {
		defer target.Close()
	}
	if !sync {
		return observed, nil
	}
	if !observed.MatchesAfterWithDevice(plan, expectedDev) {
		return observed, ErrConflict
	}
	if !opts.ReadOnlyMount {
		var syncErr error
		if target != nil {
			syncErr = r.io.sync(target)
		}
		syncErr = errors.Join(syncErr, syncTreeDir(dirs.source, r.io.sync), syncTreeDir(dirs.target, r.io.sync))
		if plan.Stage != nil {
			syncErr = errors.Join(syncErr, syncTreeDir(dirs.namespace, r.io.sync))
		}
		if syncErr != nil {
			return observed, syncErr
		}
	}
	confirmed, checked, err := dirs.observe(ctx, r, plan, expectedDev, opts.AllowRemountedVolume, maxBytes)
	if checked != nil {
		defer checked.Close()
	}
	if err != nil || !confirmed.MatchesAfterWithDevice(plan, expectedDev) {
		return confirmed, errors.Join(ErrConflict, err)
	}
	return confirmed, nil
}

func (r *Root) CleanupMutationStage(ctx context.Context, plan FileMutationPlan, quarantineRoot string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !validFileMutationPlan(plan) || plan.Stage == nil {
		return ErrPath
	}
	if err := r.checkRoot(); err != nil {
		return err
	}
	expectedDev, err := r.verifyMutationRoot(plan.Root, false)
	if err != nil {
		return err
	}
	nsRoot, nsID, err := openQuarantineRoot(r.path, quarantineRoot, false)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrStage) {
		return nil
	}
	if err != nil {
		return err
	}
	defer nsRoot.Close()
	if !sameMutationDir(plan.Stage.Namespace, nsID, expectedDev) {
		return ErrStage
	}
	containerRoot, err := openDirAt(nsRoot, plan.Stage.Container.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.Join(ErrStage, err)
	}
	defer containerRoot.Close()
	d := mutationDirs{namespace: nsRoot, target: containerRoot}
	if err := d.verifyStage(plan.Stage, expectedDev); err != nil {
		return err
	}
	err = cleanupStageDirs(nsRoot, containerRoot, plan.Stage, r.io.sync)
	if errors.Is(err, syscall.EROFS) {
		return nil
	}
	return err
}

func cleanupStageDirs(namespace, container *os.Root, stage *FileMutationStage, sync func(*os.File) error) error {
	containerInfo, err := container.Stat(".")
	if err != nil {
		return err
	}
	slotInfo, err := container.Lstat(stage.Slot)
	if err == nil {
		if !slotInfo.Mode().IsRegular() {
			return ErrStage
		}
		if err := container.Remove(stage.Slot); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := syncTreeDir(container, sync); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := (mutationDirs{namespace: namespace, target: container}).checkStageEntries(stage, false); err != nil {
		return err
	}
	return errors.Join(removeStage(namespace, stage.Container.Path, containerInfo), syncTreeDir(namespace, sync))
}
