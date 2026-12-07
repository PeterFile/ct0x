//go:build unix

package workspacefs

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"syscall"
)

type PreparedCreateTree struct {
	root          *Root
	target        treeAnchor
	private       *os.Root
	container     *os.Root
	containerInfo os.FileInfo
	token         string
	sha           string
	maxBytes      int64
	effects       []CreateTreeEffect
	rename        func(int, string, int, string) error
	attempted     bool
	closed        bool
	receipt       WriteReceipt
	publishErr    error
}

func (r *Root) PrepareCreateTree(ctx context.Context, name string, data []byte, maxBytes int64) (_ *PreparedCreateTree, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !validByteLimit(maxBytes) {
		return nil, ErrRange
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	target, err := r.locateTreeAnchor(ctx, name)
	if err != nil {
		return nil, err
	}
	plan := &PreparedCreateTree{root: r, target: target, token: rand.Text(), sha: byteHash(data), maxBytes: maxBytes, rename: renameTreeNoReplace}
	defer func() {
		if err != nil {
			err = errors.Join(err, plan.closeLocked())
		}
	}()
	if target.present {
		return nil, os.ErrExist
	}
	plan.private, err = openStaging(target.parent)
	if err != nil {
		return nil, err
	}
	if err := checkTreeStageVolume(target.parent, plan.private); err != nil {
		return nil, err
	}
	if err := checkReservedTarget(target.parent, target.suffix[0]); err != nil {
		return nil, err
	}
	if err := plan.private.Mkdir(plan.token, 0700); err != nil {
		return nil, err
	}
	plan.containerInfo, err = plan.private.Lstat(plan.token)
	if err != nil || !privateStageDir(plan.containerInfo) {
		return nil, errors.Join(ErrStage, err)
	}
	plan.container, err = openDirAt(plan.private, plan.token)
	if err != nil {
		return nil, err
	}
	if err := plan.build(ctx, data); err != nil {
		return nil, err
	}
	if err := plan.verifyStaged(ctx); err != nil {
		return nil, err
	}
	return plan, nil
}

func (p *PreparedCreateTree) Effects() []CreateTreeEffect {
	effects := slices.Clone(p.effects)
	for i := range effects {
		effects[i].Entries = slices.Clone(effects[i].Entries)
	}
	return effects
}

func (p *PreparedCreateTree) StagePath() string {
	return path.Join(p.target.ancestor, stagingDirName, p.token)
}

func checkTreeStageVolume(parent, staging *os.Root) error {
	a, aErr := parent.Stat(".")
	b, bErr := staging.Stat(".")
	if err := errors.Join(aErr, bErr); err != nil {
		return err
	}
	source, sourceErr := treeIdentity(".", "directory", a)
	target, targetErr := treeIdentity(".", "directory", b)
	if err := errors.Join(sourceErr, targetErr); err != nil {
		return err
	}
	if source.Dev != target.Dev {
		return errors.Join(ErrStage, syscall.EXDEV)
	}
	return nil
}

func (p *PreparedCreateTree) build(ctx context.Context, data []byte) error {
	parent := p.container
	defer func() {
		if parent != p.container {
			_ = parent.Close()
		}
	}()
	name := p.target.ancestor
	for i, part := range p.target.suffix {
		if err := ctx.Err(); err != nil {
			return err
		}
		name = path.Join(name, part)
		if i == len(p.target.suffix)-1 {
			effect, err := p.buildFile(parent, part, name, data)
			if err != nil {
				return err
			}
			p.recordEffect(part, effect)
			break
		}
		if err := parent.Mkdir(part, 0700); err != nil {
			return err
		}
		info, err := parent.Lstat(part)
		if err != nil || !privateStageDir(info) {
			return errors.Join(ErrStage, err)
		}
		effect, err := treeIdentity(name, "directory", info)
		if err != nil {
			return err
		}
		p.recordEffect(part, effect)
		child, err := openDirAt(parent, part)
		if err != nil {
			return err
		}
		held, err := child.Stat(".")
		if err != nil || !os.SameFile(info, held) {
			return errors.Join(ErrStage, err, child.Close())
		}
		if parent != p.container {
			if err := parent.Close(); err != nil {
				return errors.Join(err, child.Close())
			}
		}
		parent = child
	}
	for i := len(p.effects) - 2; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir, err := openDirAt(p.container, path.Join(p.target.suffix[:i+1]...))
		if err != nil {
			return err
		}
		if err := errors.Join(syncTreeDir(dir, p.root.io.sync), dir.Close()); err != nil {
			return err
		}
	}
	return errors.Join(syncTreeDir(p.container, p.root.io.sync), syncTreeDir(p.private, p.root.io.sync), syncTreeDir(p.target.parent, p.root.io.sync))
}

func (p *PreparedCreateTree) buildFile(parent *os.Root, leaf, name string, data []byte) (effect CreateTreeEffect, err error) {
	file, err := parent.OpenFile(leaf, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return effect, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	n, err := file.Write(data)
	if err != nil {
		return effect, err
	}
	if n != len(data) {
		return effect, io.ErrShortWrite
	}
	if err := file.Chmod(0600); err != nil {
		return effect, err
	}
	if err := p.root.io.sync(file); err != nil {
		return effect, err
	}
	info, err := file.Stat()
	if err != nil {
		return effect, err
	}
	effect, err = treeIdentity(name, "file", info)
	effect.Size, effect.SHA256 = int64(len(data)), p.sha
	return effect, err
}

func (p *PreparedCreateTree) recordEffect(part string, effect CreateTreeEffect) {
	if len(p.effects) > 0 {
		p.effects[len(p.effects)-1].Entries = []string{part}
	}
	p.effects = append(p.effects, effect)
}

func sameTreeEffect(a, b CreateTreeEffect) bool {
	return a.Path == b.Path && a.Kind == b.Kind && a.Dev == b.Dev && a.Ino == b.Ino &&
		a.Mode == b.Mode && a.Size == b.Size && a.SHA256 == b.SHA256 && slices.Equal(a.Entries, b.Entries)
}

func (p *PreparedCreateTree) verifyEffects(ctx context.Context, base *os.Root) error {
	parent := base
	defer func() {
		if parent != base {
			_ = parent.Close()
		}
	}()
	for i, want := range p.effects {
		part := p.target.suffix[i]
		got, err := observeTreeEntry(ctx, parent, part, want.Path, p.maxBytes)
		if err != nil || !sameTreeEffect(got, want) {
			return errors.Join(ErrConflict, err)
		}
		if i == len(p.effects)-1 {
			break
		}
		child, err := openDirAt(parent, part)
		if err != nil {
			return err
		}
		info, err := child.Stat(".")
		if err != nil {
			return errors.Join(err, child.Close())
		}
		held, err := treeIdentity(want.Path, "directory", info)
		if err != nil || held.Dev != want.Dev || held.Ino != want.Ino {
			return errors.Join(ErrConflict, err, child.Close())
		}
		if parent != base {
			if err := parent.Close(); err != nil {
				return errors.Join(err, child.Close())
			}
		}
		parent = child
	}
	return nil
}

func syncTreeDir(root *os.Root, sync func(*os.File) error) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(sync(dir), dir.Close())
}

func (p *PreparedCreateTree) verifyContainer(ctx context.Context, want []string) error {
	if err := p.root.verifyDir(p.target.ancestor, p.target.parent); err != nil {
		return err
	}
	if err := verifyStaging(p.target.parent, p.private); err != nil {
		return err
	}
	info, err := p.private.Lstat(p.token)
	if err != nil || !privateStageDir(info) || !os.SameFile(p.containerInfo, info) {
		return errors.Join(ErrStage, err)
	}
	fd, err := p.container.Open(".")
	if err != nil {
		return err
	}
	defer fd.Close()
	held, err := fd.Stat()
	if err != nil || !os.SameFile(info, held) {
		return errors.Join(ErrStage, err)
	}
	names, err := treeNames(ctx, fd, p.maxBytes)
	if err != nil || !slices.Equal(names, want) {
		return errors.Join(ErrStage, err)
	}
	return nil
}

func (p *PreparedCreateTree) verifyStaged(ctx context.Context) error {
	var names []string
	if len(p.effects) > 0 {
		names = []string{p.target.suffix[0]}
	}
	if err := p.verifyContainer(ctx, names); err != nil {
		return err
	}
	return p.verifyEffects(ctx, p.container)
}

func (p *PreparedCreateTree) Publish(ctx context.Context) (receipt WriteReceipt, err error) {
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	if p.attempted {
		return p.receipt, p.publishErr
	}
	receipt = WriteReceipt{Stage: StageValidate, Effect: EffectUnchanged, AfterSHA256: p.sha}
	if p.closed {
		return receipt, ErrClosed
	}
	if err := p.verifyStaged(ctx); err != nil {
		return receipt, err
	}
	first := p.target.suffix[0]
	if err := checkReservedTarget(p.target.parent, first); err != nil {
		return receipt, err
	}
	if err := checkHostCredentialTarget(p.target.parent, path.Join(p.target.suffix...), nil); err != nil {
		return receipt, err
	}
	if err := absent(p.target.parent, first); err != nil {
		return receipt, err
	}
	source, err := p.container.Open(".")
	if err != nil {
		return receipt, err
	}
	defer source.Close()
	destination, err := p.target.parent.Open(".")
	if err != nil {
		return receipt, err
	}
	defer destination.Close()
	if err := p.verifyContainer(ctx, []string{first}); err != nil {
		return receipt, err
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	p.attempted = true
	defer func() { p.receipt, p.publishErr = receipt, err }()
	receipt.Stage, receipt.Effect, receipt.RecoveryPath = StagePublish, EffectUnknown, p.StagePath()
	if err := p.rename(int(source.Fd()), first, int(destination.Fd()), first); err != nil {
		return receipt, err
	}
	finishing := context.WithoutCancel(ctx)
	syncErr := errors.Join(p.root.io.sync(source), p.root.io.sync(destination))
	if err := errors.Join(p.verifyContainer(finishing, nil), p.verifyEffects(finishing, p.target.parent), p.root.verifyDir(p.target.ancestor, p.target.parent)); err != nil {
		return receipt, errors.Join(syncErr, err)
	}
	receipt.Stage, receipt.Effect = StageSync, EffectApplied
	if syncErr != nil {
		return receipt, syncErr
	}
	if err := errors.Join(removeStage(p.private, p.token, p.containerInfo), syncTreeDir(p.private, p.root.io.sync)); err != nil {
		return receipt, err
	}
	receipt.Stage, receipt.RecoveryPath = StageDone, ""
	return receipt, nil
}

func (p *PreparedCreateTree) Close() error {
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	return p.closeLocked()
}

func (p *PreparedCreateTree) closeLocked() error {
	if p.closed {
		return nil
	}
	p.closed = true
	var err error
	if p.container != nil {
		if !p.attempted {
			err = p.removeUnpublished()
		}
		err = errors.Join(err, p.container.Close())
	}
	if p.private != nil {
		err = errors.Join(err, p.private.Close())
	}
	return errors.Join(err, p.target.parent.Close())
}

func (p *PreparedCreateTree) removeUnpublished() error {
	ctx := context.Background()
	if err := p.verifyStaged(ctx); err != nil {
		return err
	}
	for i := len(p.effects) - 1; i >= 0; i-- {
		name := path.Join(p.target.suffix[:i+1]...)
		parent, err := openDirAt(p.container, path.Dir(name))
		if err != nil {
			return err
		}
		want := p.effects[i]
		want.Entries = nil
		got, err := observeTreeEntry(ctx, parent, path.Base(name), want.Path, p.maxBytes)
		if err != nil || !sameTreeEffect(want, got) {
			return errors.Join(ErrStage, err, parent.Close())
		}
		if err := errors.Join(parent.Remove(path.Base(name)), parent.Close()); err != nil {
			return err
		}
	}
	if err := p.verifyContainer(ctx, nil); err != nil {
		return err
	}
	return errors.Join(removeStage(p.private, p.token, p.containerInfo), syncTreeDir(p.private, p.root.io.sync))
}
