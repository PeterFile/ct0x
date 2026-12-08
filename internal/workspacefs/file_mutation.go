//go:build unix

package workspacefs

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path"
	"path/filepath"
	"syscall"
)

type FileMutationKind string

const (
	FileMutationDelete FileMutationKind = "delete"
	FileMutationRename FileMutationKind = "rename"
	fileMutationSlot                    = "source"
)

type FileMutationRequest struct {
	Kind                                                  FileMutationKind
	Source, Destination, QuarantineRoot, ExpectedRevision string
}

type FileMutationDirectory struct {
	Path     string
	Dev, Ino uint64
}

type FileMutationStage struct {
	Namespace, Container FileMutationDirectory
	Slot                 string
}

type FileMutationPlan struct {
	Kind                                  FileMutationKind
	Root, SourceParent, DestinationParent FileMutationDirectory
	SourceBefore                          CreateTreeEffect
	Destination                           string
	Stage                                 *FileMutationStage
}

type FileMutationObservation struct {
	Source             CreateTreeEffect
	Destination, Stage *CreateTreeEffect
}

type FileMutationObserveOptions struct {
	QuarantineRoot       string
	AllowRemountedVolume bool
	ReadOnlyMount        bool
}

func (o FileMutationObservation) MatchesBefore(plan FileMutationPlan) bool {
	return o.MatchesBeforeWithDevice(plan, plan.SourceBefore.Dev)
}

func (o FileMutationObservation) MatchesAfter(plan FileMutationPlan) bool {
	return o.MatchesAfterWithDevice(plan, plan.SourceBefore.Dev)
}

func (o FileMutationObservation) MatchesBeforeWithDevice(plan FileMutationPlan, expectedDev uint64) bool {
	wantSource := plan.SourceBefore
	wantSource.Dev = expectedDev
	wantTarget := missingMutationEntry(plan.targetPath())
	target := o.target(plan.Kind)
	return sameTreeEffect(o.Source, wantSource) && target != nil && sameTreeEffect(*target, wantTarget)
}

func (o FileMutationObservation) MatchesAfterWithDevice(plan FileMutationPlan, expectedDev uint64) bool {
	want := plan.SourceBefore
	want.Path = plan.targetPath()
	want.Dev = expectedDev
	target := o.target(plan.Kind)
	return sameTreeEffect(o.Source, missingMutationEntry(plan.SourceBefore.Path)) &&
		target != nil && sameTreeEffect(*target, want)
}

func (o FileMutationObservation) target(kind FileMutationKind) *CreateTreeEffect {
	if kind == FileMutationDelete {
		return o.Stage
	}
	return o.Destination
}

func (p FileMutationPlan) targetPath() string {
	if p.Stage != nil {
		return path.Join(p.Stage.Container.Path, p.Stage.Slot)
	}
	return p.Destination
}

func missingMutationEntry(name string) CreateTreeEffect {
	return CreateTreeEffect{Path: name, Kind: "absent"}
}

type PreparedFileMutation struct {
	root       *Root
	maxBytes   int64
	plan       FileMutationPlan
	revision   string
	dirs       mutationDirs
	source     *os.File
	rename     func(int, string, int, string) error
	attempted  bool
	closed     bool
	cleaned    bool
	receipt    WriteReceipt
	publishErr error
}

func (r *Root) PrepareFileMutation(ctx context.Context, req FileMutationRequest, maxBytes int64) (_ *PreparedFileMutation, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !validByteLimit(maxBytes) {
		return nil, ErrRange
	}
	if !validMutationRequest(req) {
		return nil, ErrPath
	}
	if err := r.checkRoot(); err != nil {
		return nil, err
	}
	p := &PreparedFileMutation{
		root: r, maxBytes: maxBytes, rename: renameTreeNoReplace,
		plan: FileMutationPlan{Kind: req.Kind, Destination: req.Destination},
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, p.closeLocked(true))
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
	sourceDir, err := p.dirs.source.Open(".")
	if err != nil {
		return nil, err
	}
	defer sourceDir.Close()
	p.source, _, err = openByteFile(ctx, p.dirs.source, sourceDir, path.Base(req.Source))
	if err != nil {
		return nil, err
	}
	var current string
	p.plan.SourceBefore, current, err = inspectHeldMutationEntry(ctx, p.source, sourceDir, req.Source, maxBytes)
	if err != nil {
		return nil, err
	}
	if current != req.ExpectedRevision {
		return nil, ErrConflict
	}
	p.revision = current
	if p.plan.SourceBefore.Dev != p.plan.SourceParent.Dev {
		return nil, syscall.EXDEV
	}

	if req.Kind == FileMutationDelete {
		if err := p.prepareQuarantine(req.QuarantineRoot); err != nil {
			return nil, err
		}
	} else {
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
	}
	if err := p.dirs.verify(ctx, r, p.plan, p.plan.Root.Dev, false); err != nil {
		return nil, err
	}
	if err := p.verifyBefore(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func validMutationRequest(req FileMutationRequest) bool {
	if !validPath(req.Source, false) || !validHash(req.ExpectedRevision) {
		return false
	}
	switch req.Kind {
	case FileMutationDelete:
		return req.Destination == "" && validQuarantinePath(req.QuarantineRoot)
	case FileMutationRename:
		return req.QuarantineRoot == "" && validPath(req.Destination, false)
	}
	return false
}

func validQuarantinePath(q string) bool {
	if q == "" || !filepath.IsAbs(q) || filepath.Clean(q) != q {
		return false
	}
	base := filepath.Base(q)
	return base != "" && base != "." && base != ".." && base != "/"
}

func (p *PreparedFileMutation) prepareQuarantine(quarantineRoot string) error {
	namespace, namespaceID, err := openQuarantineRoot(p.root.path, quarantineRoot, true)
	if err != nil {
		return err
	}
	p.dirs.namespace = namespace
	if namespaceID.Dev != p.plan.SourceBefore.Dev {
		return syscall.EXDEV
	}
	token := rand.Text()
	if err := namespace.Mkdir(token, 0700); err != nil {
		return err
	}
	target, err := openDirAt(namespace, token)
	if err != nil {
		return err
	}
	p.dirs.target = target
	containerID, containerErr := readMutationDirID(target, token, true)
	if containerErr != nil {
		return containerErr
	}
	p.plan.Stage = &FileMutationStage{Namespace: namespaceID, Container: containerID, Slot: fileMutationSlot}
	if containerID.Dev != p.plan.SourceBefore.Dev {
		return syscall.EXDEV
	}
	return errors.Join(syncTreeDir(target, p.root.io.sync), syncTreeDir(namespace, p.root.io.sync))
}

func (p *PreparedFileMutation) Plan() FileMutationPlan {
	plan := p.plan
	if plan.Stage != nil {
		stage := *plan.Stage
		plan.Stage = &stage
	}
	return plan
}

func (p *PreparedFileMutation) verifyBefore(ctx context.Context) error {
	if err := p.dirs.requireEmptyTarget(p.plan); err != nil {
		return err
	}
	parent, err := p.dirs.source.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	targetRevision, err := mutationNamedRevision(parent, p.source, path.Base(p.plan.SourceBefore.Path))
	if err != nil || targetRevision != p.revision {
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
	receipt = WriteReceipt{Stage: StageValidate, Effect: EffectUnchanged, BeforeSHA256: p.plan.SourceBefore.SHA256}
	if p.plan.Stage == nil {
		receipt.AfterSHA256 = receipt.BeforeSHA256
	} else {
		receipt.RecoveryPath = p.plan.Stage.Container.Path
	}
	if p.closed {
		return receipt, ErrClosed
	}
	if err := p.dirs.verify(ctx, p.root, p.plan, p.plan.Root.Dev, false); err != nil {
		return receipt, err
	}
	if err := p.verifyBefore(ctx); err != nil {
		return receipt, err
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

	p.attempted = true
	defer func() { p.receipt, p.publishErr = receipt, err }()
	receipt.Stage, receipt.Effect = StagePublish, EffectUnknown
	source, target := path.Base(p.plan.SourceBefore.Path), path.Base(p.plan.targetPath())
	if err := p.rename(int(from.Fd()), source, int(to.Fd()), target); err != nil {
		return receipt, err
	}
	finishing := context.WithoutCancel(ctx)
	syncErr := errors.Join(p.root.io.sync(from), p.root.io.sync(to))
	if p.plan.Stage != nil {
		syncErr = errors.Join(syncErr, syncTreeDir(p.dirs.namespace, p.root.io.sync))
	}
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
	if err := p.dirs.verify(ctx, p.root, p.plan, p.plan.Root.Dev, false); err != nil {
		return err
	}
	actual, _, err := inspectHeldMutationEntry(ctx, p.source, to, p.plan.targetPath(), p.maxBytes)
	want := p.plan.SourceBefore
	want.Path = p.plan.targetPath()
	if err != nil || !sameTreeEffect(want, actual) {
		return errors.Join(ErrDisplacedPreimage, err)
	}
	if p.plan.Stage != nil {
		if err := p.dirs.checkStageEntries(p.plan.Stage, true); err != nil {
			return err
		}
	}
	return mutationAbsentAt(from, source)
}

func (p *PreparedFileMutation) CleanupPublishedStage() error {
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	if p.cleaned || p.closed || !p.attempted || p.plan.Stage == nil {
		return nil
	}
	if p.publishErr != nil || p.receipt.Stage != StageDone || p.receipt.Effect != EffectApplied {
		return nil
	}
	if err := p.dirs.verifyStage(p.plan.Stage, p.plan.Root.Dev); err != nil {
		return err
	}
	err := cleanupStageDirs(p.dirs.namespace, p.dirs.target, p.plan.Stage, p.root.io.sync)
	if err == nil {
		p.cleaned = true
	}
	return err
}

func (p *PreparedFileMutation) Close() error {
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	return p.closeLocked(true)
}

func (p *PreparedFileMutation) CloseRetainingStage() error {
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	return p.closeLocked(false)
}

func (p *PreparedFileMutation) closeLocked(cleanUnpublished bool) error {
	if p.closed {
		return nil
	}
	p.closed = true
	var err error
	if cleanUnpublished && p.plan.Stage != nil && !p.attempted {
		err = p.removeUnpublishedStage()
	}
	if p.source != nil {
		err = errors.Join(err, p.source.Close())
	}
	return errors.Join(err, p.dirs.close())
}

func (p *PreparedFileMutation) removeUnpublishedStage() error {
	if err := p.root.verifyDir(p.plan.SourceParent.Path, p.dirs.source); err != nil {
		return err
	}
	if err := p.dirs.verifyStage(p.plan.Stage, p.plan.Root.Dev); err != nil {
		return err
	}
	if err := p.dirs.requireEmptyTarget(p.plan); err != nil {
		return err
	}
	held, err := p.dirs.target.Stat(".")
	if err != nil {
		return err
	}
	return errors.Join(removeStage(p.dirs.namespace, p.plan.Stage.Container.Path, held),
		syncTreeDir(p.dirs.namespace, p.root.io.sync))
}
