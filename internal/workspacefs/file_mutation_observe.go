//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"path"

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

func readMutationDirID(held *os.Root, name string) (FileMutationDirectory, error) {
	info, err := held.Stat(".")
	if err != nil {
		return FileMutationDirectory{}, err
	}
	if !info.IsDir() {
		return FileMutationDirectory{}, ErrNotDirectory
	}
	return mutationDirIdentity(name, info)
}

func (r *Root) openMutationParent(ctx context.Context, name string) (*os.Root, FileMutationDirectory, error) {
	target, err := r.locateTreeAnchor(ctx, name)
	if err != nil {
		return nil, FileMutationDirectory{}, err
	}
	if len(target.suffix) != 1 {
		return nil, FileMutationDirectory{}, errors.Join(os.ErrNotExist, target.parent.Close())
	}
	identity, err := readMutationDirID(target.parent, target.ancestor)
	if err != nil {
		return nil, FileMutationDirectory{}, errors.Join(err, target.parent.Close())
	}
	return target.parent, identity, nil
}

func verifyMutationParent(r *Root, held *os.Root, want FileMutationDirectory, leaf string) error {
	actual, err := readMutationDirID(held, want.Path)
	if err != nil || actual != want {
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

func (r *Root) verifyMutationRoot(want FileMutationDirectory) error {
	if err := r.checkRoot(); err != nil {
		return err
	}
	identity, err := mutationDirIdentity(".", r.identity)
	if err != nil || identity != want {
		return errors.Join(ErrRootChanged, err)
	}
	return nil
}

func (d mutationDirs) verify(ctx context.Context, r *Root, plan FileMutationPlan) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.verifyMutationRoot(plan.Root); err != nil {
		return err
	}
	if err := verifyMutationParent(r, d.source, plan.SourceParent, path.Base(plan.SourceBefore.Path)); err != nil {
		return err
	}
	if d.namespace != nil {
		if err := verifyStaging(d.target, d.namespace); err != nil {
			return err
		}
	}
	return verifyMutationParent(r, d.target, plan.DestinationParent, path.Base(plan.Destination))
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
	return validPath(before.Path, false) && before.Kind == "file" && before.Size >= 0 && validHash(before.SHA256) &&
		len(before.Entries) == 0 && before.Ino != 0 && before.Dev == plan.SourceParent.Dev &&
		plan.Root.Path == "." && plan.Root.Ino != 0 && plan.SourceParent.Path == path.Dir(before.Path) && plan.SourceParent.Ino != 0 &&
		validPath(plan.Destination, false) && plan.Destination != before.Path && plan.DestinationParent.Path == path.Dir(plan.Destination) &&
		plan.DestinationParent.Ino != 0 && plan.DestinationParent.Dev == before.Dev
}

func (r *Root) openMutationPlan(ctx context.Context, plan FileMutationPlan) (mutationDirs, error) {
	var out mutationDirs
	if err := r.verifyMutationRoot(plan.Root); err != nil {
		return out, err
	}
	source, sourceID, err := r.openMutationParent(ctx, plan.SourceBefore.Path)
	if err != nil {
		return out, err
	}
	out.source = source
	if sourceID != plan.SourceParent {
		return mutationDirs{}, errors.Join(ErrConflict, out.close())
	}
	out.target, _, err = r.openMutationParent(ctx, plan.Destination)
	if err != nil {
		return mutationDirs{}, errors.Join(err, out.close())
	}
	if err := out.verify(ctx, r, plan); err != nil {
		return mutationDirs{}, errors.Join(err, out.close())
	}
	return out, nil
}

func (d mutationDirs) observe(ctx context.Context, r *Root, plan FileMutationPlan, maxBytes int64) (FileMutationObservation, *os.File, error) {
	source, err := inspectMutationEntry(ctx, d.source, plan.SourceBefore.Path, maxBytes)
	if err != nil {
		return FileMutationObservation{}, nil, err
	}
	if source.file != nil {
		defer source.file.Close()
	}
	target, err := inspectMutationEntry(ctx, d.target, plan.Destination, maxBytes)
	if err != nil {
		return FileMutationObservation{}, nil, err
	}
	result := FileMutationObservation{Source: source.effect, Destination: target.effect}
	err = errors.Join(d.verify(ctx, r, plan), target.recheck(d.target), source.recheck(d.source))
	if err != nil {
		if target.file != nil {
			err = errors.Join(err, target.file.Close())
		}
		return FileMutationObservation{}, nil, err
	}
	return result, target.file, nil
}

func (r *Root) ObserveFileMutation(ctx context.Context, plan FileMutationPlan, maxBytes int64) (FileMutationObservation, error) {
	return r.observeFileMutation(ctx, plan, maxBytes, false)
}

func (r *Root) VerifyFileMutation(ctx context.Context, plan FileMutationPlan, maxBytes int64) (FileMutationObservation, error) {
	return r.observeFileMutation(ctx, plan, maxBytes, true)
}

func (r *Root) observeFileMutation(ctx context.Context, plan FileMutationPlan, maxBytes int64, sync bool) (_ FileMutationObservation, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !validByteLimit(maxBytes) {
		return FileMutationObservation{}, ErrRange
	}
	if !validFileMutationPlan(plan) {
		return FileMutationObservation{}, ErrPath
	}
	if plan.SourceBefore.Size > maxBytes {
		return FileMutationObservation{}, ErrTooLarge
	}
	dirs, err := r.openMutationPlan(ctx, plan)
	if err != nil {
		return FileMutationObservation{}, err
	}
	defer func() { err = errors.Join(err, dirs.close()) }()
	observed, target, err := dirs.observe(ctx, r, plan, maxBytes)
	if err != nil {
		return FileMutationObservation{}, err
	}
	if target != nil {
		defer target.Close()
	}
	if !sync {
		return observed, nil
	}
	if !observed.MatchesAfter(plan) {
		return observed, ErrConflict
	}
	if err := errors.Join(r.io.sync(target), syncTreeDir(dirs.source, r.io.sync), syncTreeDir(dirs.target, r.io.sync)); err != nil {
		return observed, err
	}
	confirmed, checked, err := dirs.observe(ctx, r, plan, maxBytes)
	if checked != nil {
		defer checked.Close()
	}
	if err != nil || !confirmed.MatchesAfter(plan) {
		return confirmed, errors.Join(ErrConflict, err)
	}
	return confirmed, nil
}
