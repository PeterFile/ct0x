//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"path"
	"syscall"
)

type FileMutationRequest struct {
	Source, Destination, ExpectedRevision string
}

type FileMutationDirectory struct {
	Path     string
	Dev, Ino uint64
}

type FileMutationPlan struct {
	Root, SourceParent, DestinationParent FileMutationDirectory
	SourceBefore                          CreateTreeEffect
	Destination                           string
}

type FileMutationObservation struct {
	Source, Destination CreateTreeEffect
}

func (o FileMutationObservation) MatchesBefore(plan FileMutationPlan) bool {
	return sameTreeEffect(o.Source, plan.SourceBefore) &&
		sameTreeEffect(o.Destination, missingMutationEntry(plan.Destination))
}

func (o FileMutationObservation) MatchesAfter(plan FileMutationPlan) bool {
	return sameTreeEffect(o.Source, missingMutationEntry(plan.SourceBefore.Path)) &&
		sameTreeEffect(o.Destination, plan.destinationEffect())
}

func (p FileMutationPlan) destinationEffect() CreateTreeEffect {
	effect := p.SourceBefore
	effect.Path = p.Destination
	return effect
}

func missingMutationEntry(name string) CreateTreeEffect {
	return CreateTreeEffect{Path: name, Kind: "absent"}
}

type PreparedFileMutation struct {
	root       *Root
	plan       FileMutationPlan
	dirs       mutationDirs
	source     *os.File
	revision   string
	maxBytes   int64
	rename     func(int, string, int, string) error
	attempted  bool
	closed     bool
	receipt    WriteReceipt
	publishErr error
}

func (r *Root) PrepareFileMutation(ctx context.Context, req FileMutationRequest, maxBytes int64) (_ *PreparedFileMutation, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !validByteLimit(maxBytes) {
		return nil, ErrRange
	}
	if !validPath(req.Source, false) || !validPath(req.Destination, false) || !validHash(req.ExpectedRevision) {
		return nil, ErrPath
	}
	if err := r.checkRoot(); err != nil {
		return nil, err
	}
	p := &PreparedFileMutation{
		root: r, maxBytes: maxBytes, rename: renameTreeNoReplace,
		plan: FileMutationPlan{Destination: req.Destination},
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, p.closeLocked())
		}
	}()

	p.plan.Root, err = mutationDirIdentity(".", r.identity)
	if err != nil {
		return nil, err
	}
	p.dirs.source, p.plan.SourceParent, err = r.openMutationParent(ctx, req.Source)
	if err != nil {
		return nil, err
	}
	source, err := inspectMutationEntry(ctx, p.dirs.source, req.Source, maxBytes)
	if err != nil {
		return nil, err
	}
	p.source, p.revision, p.plan.SourceBefore = source.file, source.revision, source.effect
	if p.source == nil {
		return nil, os.ErrNotExist
	}
	if p.revision != req.ExpectedRevision {
		return nil, ErrConflict
	}
	if p.plan.SourceBefore.Dev != p.plan.SourceParent.Dev {
		return nil, syscall.EXDEV
	}
	p.dirs.target, p.plan.DestinationParent, err = r.openMutationParent(ctx, req.Destination)
	if err != nil {
		return nil, err
	}
	if p.plan.SourceBefore.Dev != p.plan.DestinationParent.Dev {
		return nil, syscall.EXDEV
	}
	if err := absent(p.dirs.target, path.Base(req.Destination)); err != nil {
		return nil, err
	}
	p.dirs.namespace, err = openStaging(p.dirs.target)
	if err != nil {
		return nil, err
	}
	if err := p.dirs.verify(ctx, r, p.plan); err != nil {
		return nil, err
	}
	if err := p.verifyBefore(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *PreparedFileMutation) Plan() FileMutationPlan {
	return p.plan
}

func (p *PreparedFileMutation) verifyBefore(ctx context.Context) error {
	if err := absent(p.dirs.target, path.Base(p.plan.Destination)); err != nil {
		return err
	}
	parent, err := p.dirs.source.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	revision, err := mutationNamedRevision(parent, p.source, path.Base(p.plan.SourceBefore.Path))
	if err != nil || revision != p.revision {
		return errors.Join(ErrConflict, err)
	}
	return ctx.Err()
}

func (p *PreparedFileMutation) Publish(ctx context.Context) (receipt WriteReceipt, err error) {
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	if p.attempted {
		return p.receipt, p.publishErr
	}
	sha := p.plan.SourceBefore.SHA256
	receipt = WriteReceipt{Stage: StageValidate, Effect: EffectUnchanged, BeforeSHA256: sha, AfterSHA256: sha}
	if p.closed {
		return receipt, ErrClosed
	}
	from, err := p.dirs.source.Open(".")
	if err != nil {
		return receipt, err
	}
	defer from.Close()
	to, err := p.dirs.target.Open(".")
	if err != nil {
		return receipt, err
	}
	defer to.Close()
	if err := p.dirs.verify(ctx, p.root, p.plan); err != nil {
		return receipt, err
	}
	if err := p.verifyBefore(ctx); err != nil {
		return receipt, err
	}
	p.attempted = true
	defer func() { p.receipt, p.publishErr = receipt, err }()
	receipt.Stage, receipt.Effect = StagePublish, EffectUnknown
	source, target := path.Base(p.plan.SourceBefore.Path), path.Base(p.plan.Destination)
	if err := p.rename(int(from.Fd()), source, int(to.Fd()), target); err != nil {
		return receipt, err
	}
	finishing := context.WithoutCancel(ctx)
	if err := p.verifyAfter(finishing, from, to, source, target); err != nil {
		return receipt, err
	}
	syncErr := errors.Join(p.root.io.sync(p.source), p.root.io.sync(from), p.root.io.sync(to))
	if err := p.verifyAfter(finishing, from, to, source, target); err != nil {
		return receipt, errors.Join(syncErr, err)
	}
	receipt.Stage, receipt.Effect = StageSync, EffectApplied
	if syncErr != nil {
		return receipt, syncErr
	}
	receipt.Stage = StageDone
	return receipt, nil
}

func (p *PreparedFileMutation) verifyAfter(ctx context.Context, from, to *os.File, source, target string) error {
	if _, err := mutationNamedRevision(to, p.source, target); err != nil {
		return errors.Join(ErrDisplacedPreimage, err)
	}
	if err := p.dirs.verify(ctx, p.root, p.plan); err != nil {
		return err
	}
	actual, _, err := inspectHeldMutationEntry(ctx, p.source, to, p.plan.Destination, p.maxBytes)
	if err != nil || !sameTreeEffect(p.plan.destinationEffect(), actual) {
		return errors.Join(ErrDisplacedPreimage, err)
	}
	return mutationAbsentAt(from, source)
}

func (p *PreparedFileMutation) Close() error {
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	return p.closeLocked()
}

func (p *PreparedFileMutation) closeLocked() error {
	if p.closed {
		return nil
	}
	p.closed = true
	var err error
	if p.source != nil {
		err = p.source.Close()
	}
	return errors.Join(err, p.dirs.close())
}
