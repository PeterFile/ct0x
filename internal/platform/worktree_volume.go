package platform

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
	"agentworkspace/internal/workspacefs"
)

const worktreeVolumeCapacity = 32 << 30

func (s *Service) worktreeVolumesDir() string {
	return filepath.Join(s.cfg.DataDir, "worktree-volumes")
}

func supportsWorktreeVolume(transport domain.Provider, providerID string) bool {
	provider, ok := transport.(domain.WorktreeVolumeExecutionProvider)
	return runtime.GOOS == "darwin" && ok && provider.SupportsWorktreeVolumeExecution(providerID) && provider.GatesLaunch(providerID)
}

func insertWorktreeVolume(tx domain.Transaction, turn domain.Turn, attemptID domain.ID, record domain.WorktreeVolumeRecord) error {
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: turn.Scope, ActorID: domain.Platform, Type: "worktree_volume",
		EntityType: "worktree", EntityID: attemptID, Payload: payload, CreatedAt: now()})
}

func readWorktreeVolume(r domain.Reader, t domain.Turn, attemptID domain.ID) (*domain.WorktreeVolumeRecord, error) {
	if attemptID == "" {
		return nil, nil
	}
	record, err := r.WorktreeVolumeRecord(t.ProjectID, attemptID)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if record.TurnID != t.ID {
		return nil, domain.PreconditionFailed
	}
	return &record, nil
}

func (s *Service) prepareVolumeWorktree(ctx context.Context, job run, source domain.WorkspaceGrant, base string) (*domain.Worktree, error) {
	directory, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		return nil, err
	}
	branch, err := workspacefs.WorktreeVolumeSourceBranch(ctx, directory.LocalPath)
	if err != nil {
		return nil, worktreeReviewError(err)
	}
	record := domain.WorktreeVolumeRecord{TurnID: job.turn.ID, Branch: branch, Source: directory.LocalPath, BaseCommit: base}
	if err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if err := verifyWorktreeLaunch(tx, job, source); err != nil {
			return err
		}
		if previous, err := readWorktreeVolume(tx, job.turn, job.attempt.ID); err != nil || previous != nil {
			return errors.Join(domain.PreconditionFailed, err)
		}
		w, err := tx.Wakeup(job.wakeup.ID)
		if err != nil {
			return err
		}
		w.UseWorktree, w.BaseCommit, w.UpdatedAt = true, base, now()
		if err := tx.SaveWakeup(w); err != nil {
			return err
		}
		return insertWorktreeVolume(tx, job.turn, job.attempt.ID, record)
	}); err != nil {
		return nil, err
	}
	checkout, err := s.createVolumeCheckout(ctx, job, source, base)
	if err != nil {
		return nil, worktreeReviewError(err)
	}
	path, key, _, err := workspacefs.ResolveRoot(checkout.WorktreePath)
	if err != nil || path != checkout.WorktreePath {
		return nil, errors.Join(workspacefs.ErrWorktreeVolumeChanged, err)
	}
	record.WorktreeVolumeExecution = domain.WorktreeVolumeExecution{
		Generation: checkout.Volume.Generation, VolumeUUID: checkout.Volume.VolumeUUID,
		RootIdentity: checkout.RootIdentity, WritableRoot: path, ReviewRoot: filepath.Join(checkout.Volume.ReviewPath, "checkout", "worktree"),
	}
	record.ResourceKey = key
	tree := domain.Worktree{Path: path, BaseCommit: base, State: domain.WorktreeActive}
	err = s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if err := verifyWorktreeLaunch(tx, job, source); err != nil {
			return err
		}
		a, err := tx.Attempt(job.turn.ProjectID, job.attempt.ID)
		if err != nil {
			return err
		}
		a.Worktree, a.UpdatedAt = &tree, now()
		if err := tx.SaveAttempt(a); err != nil {
			return err
		}
		claim := domain.ResourceClaim{Key: key, Scope: job.turn.Scope, TurnID: job.turn.ID, AttemptID: a.ID, MemberID: job.member.ID}
		if err := tx.MoveStartingClaim(claim, source.ResourceKey); err != nil {
			return err
		}
		if key != source.ResourceKey {
			if err := tx.InsertTurnExecutionRoot(domain.TurnExecutionRoot{
				TurnID:        job.turn.ID,
				NodeID:        job.project.NodeID,
				ResourceKey:   key,
				Scope:         job.turn.Scope,
				AttemptID:     a.ID,
				MemberID:      job.member.ID,
				SourceGrantID: source.ID,
				ResolvedRoot:  path,
				CreatedAt:     now(),
			}); err != nil {
				return err
			}
		}
		return insertWorktreeVolume(tx, job.turn, job.attempt.ID, record)
	})
	if err != nil {
		return nil, err
	}
	return &tree, nil
}

func (s *Service) createVolumeCheckout(ctx context.Context, job run, source domain.WorkspaceGrant, base string) (workspacefs.WorktreeVolumeCheckout, error) {
	s.commit.Lock()
	defer s.commit.Unlock()
	if err := s.read(ctx, func(r domain.Reader) error { return verifyWorktreeLaunch(r, job, source) }); err != nil {
		return workspacefs.WorktreeVolumeCheckout{}, err
	}
	root, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		return workspacefs.WorktreeVolumeCheckout{}, err
	}
	dir := s.worktreeVolumesDir()
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return workspacefs.WorktreeVolumeCheckout{}, err
	}
	volume, err := workspacefs.CreateWorktreeVolume(ctx, dir, job.attempt.ID, worktreeVolumeCapacity)
	if err != nil {
		return workspacefs.WorktreeVolumeCheckout{}, err
	}
	return workspacefs.MaterializeWorktreeVolumeFrom(ctx, dir, job.attempt.ID, volume.Generation, root.LocalPath, base, job.continuation)
}

func (s *Service) prepareWorktreeVolumeLaunch(ctx context.Context, job run, request *domain.RunRequest) error {
	planned, err := view(ctx, s, func(r domain.Reader) (*domain.WorktreeVolumeRecord, error) {
		return readWorktreeVolume(r, job.turn, job.attempt.ID)
	})
	if err != nil {
		return err
	}
	if planned == nil || planned.Generation == "" || planned.LaunchInvoked || planned.Fence != "" || !stoppedBeforeLaunch(job.turn) {
		return domain.PreconditionFailed
	}
	checkout, err := workspacefs.InspectWritableWorktreeVolumeCheckout(ctx, s.worktreeVolumesDir(), job.attempt.ID, planned.Generation)
	if err != nil || checkout.Volume.VolumeUUID != planned.VolumeUUID || checkout.RootIdentity != planned.RootIdentity ||
		checkout.WorktreePath != planned.WritableRoot || checkout.BaseCommit != planned.BaseCommit {
		return worktreeReviewError(errors.Join(workspacefs.ErrWorktreeVolumeChanged, err))
	}
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		record, err := readWorktreeVolume(tx, job.turn, job.attempt.ID)
		if err != nil {
			return err
		}
		if record == nil || !sameWorktreeVolume(*record, *planned) {
			return domain.PreconditionFailed
		}
		scope, err := currentNativeExecutionScope(tx, job)
		if err != nil {
			return err
		}
		if !validVolumeScope(scope, *record) {
			return domain.Problem{Code: domain.Forbidden, Message: "macOS 工作树执行只允许写入本次独立授权卷"}
		}
		if err := s.validateNativeScopeRoots(*scope, job.attempt.Worktree.Path); err != nil {
			return err
		}
		record.LaunchInvoked = true
		record.LaunchScopeHash = scope.Fingerprint()
		if err := insertWorktreeVolume(tx, job.turn, job.attempt.ID, *record); err != nil {
			return err
		}
		request.WorktreeVolume, request.NativeScope, request.CWD = &record.WorktreeVolumeExecution, scope, scope.WorkingDir
		return nil
	})
}

func validVolumeScope(scope *domain.NativeExecutionScope, record domain.WorktreeVolumeRecord) bool {
	if scope == nil || scope.WorkingDir != record.WritableRoot || record.ResourceKey == "" {
		return false
	}
	writable := 0
	for _, root := range scope.Roots {
		if root.Writable {
			if root.Path != record.WritableRoot || root.ResourceKey != record.ResourceKey {
				return false
			}
			writable++
		}
	}
	return writable == 1
}

func validVolumeProcess(p domain.ProcessIdentity, boot string) bool {
	return p.PID > 1 && p.PID == p.PGID && p.StartedAt != "" && boot != "" && p.BootID == boot
}

func validVolumeLease(lease domain.WorktreeVolumeLease, boot string) bool {
	return lease.Generation != "" && len(lease.ScopeHash) == 64 && lease.Control.PID != lease.Worker.PID &&
		validVolumeProcess(lease.Control, boot) && validVolumeProcess(lease.Worker, boot)
}

func (s *Service) observeWorktreeVolumeLease(ctx context.Context, job run, event domain.ProviderEvent, lease domain.WorktreeVolumeLease) error {
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		turn, err := tx.Turn(job.turn.ID)
		if err != nil {
			return err
		}
		if turn.ClaimToken != job.turn.ClaimToken || !scheduler.Active(turn.State) || turn.State == domain.RunUnknown {
			return domain.PreconditionFailed
		}
		if turn.Process != lease.Control {
			if !stoppedBeforeLaunch(turn) || event.Process == nil || *event.Process != lease.Control {
				return domain.PreconditionFailed
			}
			turn.Process, turn.UpdatedAt = lease.Control, now()
			if err := tx.UpdateTurn(turn, job.turn.ClaimToken); err != nil {
				return err
			}
		}
		record, err := readWorktreeVolume(tx, turn, job.attempt.ID)
		if err != nil {
			return err
		}
		if record == nil || !record.LaunchInvoked || record.Fence != "" ||
			record.Generation != lease.Generation || record.LaunchScopeHash != lease.ScopeHash {
			return domain.PreconditionFailed
		}
		if record.ObservedLease != nil {
			if *record.ObservedLease != lease {
				return domain.Conflict
			}
			return nil
		}
		record.ObservedLease = &lease
		return insertWorktreeVolume(tx, turn, job.attempt.ID, *record)
	})
}

func acceptVolumeProviderEvent(tx domain.Transaction, job run, turn domain.Turn, request domain.RunRequest, event domain.ProviderEvent) error {
	if request.WorktreeVolume == nil {
		if event.WorktreeVolumeLease != nil {
			return domain.PreconditionFailed
		}
		return nil
	}
	record, err := readWorktreeVolume(tx, turn, job.attempt.ID)
	if err != nil {
		return err
	}
	if record == nil || !record.LaunchInvoked || record.Fence != "" || record.WorktreeVolumeExecution != *request.WorktreeVolume {
		return domain.PreconditionFailed
	}
	boot, gated := strings.CutPrefix(job.turn.Process.BootID, gatedLaunchBootPrefix)
	if !gated {
		return domain.PreconditionFailed
	}
	control := turn.Process
	if event.Process != nil {
		if !validVolumeProcess(*event.Process, boot) || (control.PID != 0 && control != *event.Process) {
			return domain.PreconditionFailed
		}
		control = *event.Process
	}
	if event.WorktreeVolumeLease == nil {
		if event.AcceptedAt != nil && record.Lease == nil {
			return domain.PreconditionFailed
		}
		return nil
	}
	lease := *event.WorktreeVolumeLease
	if !validVolumeLease(lease, boot) || lease.Control != control || lease.Generation != record.Generation ||
		record.ObservedLease == nil || *record.ObservedLease != lease {
		return domain.PreconditionFailed
	}
	if record.Lease != nil {
		if *record.Lease != lease {
			return domain.Conflict
		}
		return nil
	}
	scope, err := currentNativeExecutionScope(tx, job)
	if err != nil {
		return err
	}
	if !validVolumeScope(scope, *record) || request.NativeScope == nil ||
		lease.ScopeHash != scope.Fingerprint() || lease.ScopeHash != request.NativeScope.Fingerprint() {
		return domain.Forbidden
	}
	record.Lease = &lease
	return insertWorktreeVolume(tx, turn, job.attempt.ID, *record)
}

func (s *Service) inspectVolumeProcesses(ctx context.Context, turn domain.Turn, record domain.WorktreeVolumeRecord) error {
	node, err := s.scopedExecutionNode(ctx, turn.ProjectID)
	if err != nil {
		return domain.PreconditionFailed
	}
	lease := record.Lease
	if lease == nil {
		lease = record.ObservedLease
	}
	if lease == nil || lease.Generation != record.Generation || lease.ScopeHash != record.LaunchScopeHash ||
		!validVolumeLease(*lease, turn.Process.BootID) || lease.Control != turn.Process {
		return domain.PreconditionFailed
	}
	return checkVolumeProcesses(ctx, node.Transport, *lease, domain.ProcessAbsent)
}

func (s *Service) inspectStoppedVolumeLaunch(ctx context.Context, turn domain.Turn, record domain.WorktreeVolumeRecord, receipt domain.ExecutionReceipt) error {
	node, err := s.scopedExecutionNode(ctx, turn.ProjectID)
	if err != nil {
		return domain.PreconditionFailed
	}
	proof := receipt.WorktreeVolumeLaunchStopped
	if proof == nil || receipt.State != domain.RunNotStarted || !record.LaunchInvoked || record.Lease != nil ||
		proof.Generation != record.Generation || proof.ScopeHash != record.LaunchScopeHash || len(proof.ScopeHash) != 64 ||
		proof.Control != turn.Process || !validVolumeProcess(proof.Control, turn.Process.BootID) ||
		(receipt.Process != (domain.ProcessIdentity{}) && receipt.Process != proof.Control) {
		return domain.PreconditionFailed
	}
	if proof.Worker == nil {
		if record.ObservedLease != nil || receipt.WorktreeVolumeLease != nil {
			return domain.PreconditionFailed
		}
		state, err := node.Transport.Inspect(ctx, proof.Control)
		if err != nil || state != domain.ProcessAbsent {
			return errors.Join(domain.PreconditionFailed, err)
		}
		return nil
	}
	lease := domain.WorktreeVolumeLease{Generation: proof.Generation, ScopeHash: proof.ScopeHash, Control: proof.Control, Worker: *proof.Worker}
	if !validVolumeLease(lease, turn.Process.BootID) ||
		(record.ObservedLease != nil && *record.ObservedLease != lease) ||
		(receipt.WorktreeVolumeLease != nil && *receipt.WorktreeVolumeLease != lease) {
		return domain.PreconditionFailed
	}
	return checkVolumeProcesses(ctx, node.Transport, lease, domain.ProcessAbsent)
}

func checkVolumeProcesses(ctx context.Context, transport domain.ExecutionTransport, lease domain.WorktreeVolumeLease, want domain.ProcessState) error {
	for _, identity := range []domain.ProcessIdentity{lease.Control, lease.Worker} {
		state, err := transport.Inspect(ctx, identity)
		if err != nil || state != want {
			return errors.Join(domain.PreconditionFailed, err)
		}
	}
	return nil
}

func (s *Service) inspectVolumeReconciliation(ctx context.Context, attemptID domain.ID, turn domain.Turn, record domain.WorktreeVolumeRecord) (domain.WorktreeVolumeRecord, *domain.NativeReconcileReview, error) {
	unlaunched := unlaunchedVolumeAttempt(turn, record)
	if unlaunched && record.WritableRoot == "" {
		sealed, err := s.fenceUnallocatedWorktreeVolume(ctx, attemptID, record)
		return sealed, nil, worktreeReviewError(err)
	}
	if !unlaunched && s.inspectVolumeProcesses(ctx, turn, record) != nil {
		if turn.Receipt == nil || s.inspectStoppedVolumeLaunch(ctx, turn, record, *turn.Receipt) != nil {
			return record, nil, domain.Problem{Code: domain.PreconditionFailed, Message: "尚未核验本次工作树卷的控制和执行进程均已停止"}
		}
	}
	record, snapshot, err := s.sealVolumeWorktree(ctx, attemptID, record, true)
	if err != nil {
		return record, nil, worktreeReviewError(err)
	}
	if !record.HasChanges {
		return record, nil, nil
	}
	return record, &domain.NativeReconcileReview{
		Revision: record.Snapshot, Count: len(snapshot.Paths), Paths: snapshot.Paths[:min(100, len(snapshot.Paths))],
	}, nil
}

func unlaunchedVolumeAttempt(turn domain.Turn, record domain.WorktreeVolumeRecord) bool {
	boot, gated := strings.CutPrefix(turn.Process.BootID, gatedLaunchBootPrefix)
	return (turn.State == domain.RunUnknown || turn.State == domain.RunCancelRequested) && gated && boot != "" &&
		turn.Process == (domain.ProcessIdentity{BootID: turn.Process.BootID}) && turn.AcceptedAt == nil &&
		record.TurnID == turn.ID && !record.LaunchInvoked && record.Lease == nil && record.ObservedLease == nil
}

func (s *Service) fenceUnallocatedWorktreeVolume(ctx context.Context, id domain.ID, record domain.WorktreeVolumeRecord) (domain.WorktreeVolumeRecord, error) {
	if record.LaunchInvoked || record.Lease != nil || record.ObservedLease != nil || record.WritableRoot != "" || record.ResourceKey != "" {
		return record, domain.PreconditionFailed
	}
	volume, err := workspacefs.FenceUnlaunchedWorktreeVolume(ctx, s.worktreeVolumesDir(), id)
	if err != nil || volume.Mount != workspacefs.WorktreeVolumeNotMounted ||
		(volume.Fence != workspacefs.WorktreeVolumeUnexposedUnmounted && volume.Fence != workspacefs.WorktreeVolumeOrdinaryDetach &&
			volume.Fence != workspacefs.WorktreeVolumeObservedDetached) {
		return record, errors.Join(workspacefs.ErrWorktreeVolumeUnknown, err)
	}
	record.Generation, record.VolumeUUID, record.Fence = volume.Generation, volume.VolumeUUID, string(volume.Fence)
	return record, nil
}

func (s *Service) observeVolumeOperation(ctx context.Context, turn domain.Turn, record domain.WorktreeVolumeRecord, op domain.WorkspaceOperation, confirmed bool) (observation, error) {
	var out observation
	if op.ResourceKey != record.ResourceKey || op.MemberID != turn.MemberID {
		return out, domain.PreconditionFailed
	}
	path, _, identity, err := workspacefs.ResolveRoot(record.ReviewRoot)
	if err != nil || path != record.ReviewRoot {
		return out, errors.Join(workspacefs.ErrWorktreeVolumeChanged, err)
	}
	root, err := workspacefs.Open(path, identity)
	if err != nil {
		return out, err
	}
	defer root.Close()
	opts := workspacefs.FileMutationObserveOptions{
		QuarantineRoot:       filepath.Join(filepath.Dir(filepath.Dir(record.ReviewRoot)), ".aw-delete-quarantine"),
		AllowRemountedVolume: true,
		ReadOnlyMount:        true,
	}
	return observeWorkspaceOperationWithOptions(ctx, root, op, s.blobs.MaxBytes(), confirmed, opts)
}

func (s *Service) sealVolumeWorktree(ctx context.Context, attemptID domain.ID, record domain.WorktreeVolumeRecord, recovery bool) (domain.WorktreeVolumeRecord, workspacefs.WorktreeVolumeSnapshot, error) {
	var empty workspacefs.WorktreeVolumeSnapshot
	if record.Generation == "" || record.VolumeUUID == "" || record.RootIdentity == "" {
		return record, empty, workspacefs.ErrWorktreeVolumeUnknown
	}
	dir := s.worktreeVolumesDir()
	volume, err := workspacefs.SealWorktreeVolume(ctx, dir, attemptID, record.Generation)
	if recovery && errors.Is(err, workspacefs.ErrWorktreeVolumeUnknown) && volume.Phase == workspacefs.WorktreeVolumeSealing &&
		volume.Mount == workspacefs.WorktreeVolumeNotMounted {
		if _, err = workspacefs.RecoverWorktreeVolume(ctx, dir, attemptID, record.Generation); err == nil {
			volume, err = workspacefs.SealWorktreeVolume(ctx, dir, attemptID, record.Generation)
		}
	}
	if err != nil {
		return record, empty, err
	}
	if volume.Generation != record.Generation || volume.VolumeUUID != record.VolumeUUID ||
		volume.Mount != workspacefs.WorktreeVolumeReadMount ||
		(volume.Fence != workspacefs.WorktreeVolumeOrdinaryDetach && (!recovery || volume.Fence != workspacefs.WorktreeVolumeObservedDetached)) {
		return record, empty, workspacefs.ErrWorktreeVolumeUnknown
	}
	snapshot, err := workspacefs.InspectWorktreeVolumeSnapshot(ctx, dir, attemptID, record.Generation)
	if err != nil || !exactVolumeSnapshot(snapshot, record) {
		return record, empty, errors.Join(workspacefs.ErrWorktreeVolumeChanged, err)
	}
	record.Fence, record.Snapshot, record.Tree, record.HasChanges = string(volume.Fence), snapshot.SnapshotIdentity, snapshot.Tree, len(snapshot.Paths) != 0
	return record, snapshot, nil
}

func exactVolumeSnapshot(snapshot workspacefs.WorktreeVolumeSnapshot, record domain.WorktreeVolumeRecord) bool {
	return snapshot.Volume.Generation == record.Generation && snapshot.Volume.VolumeUUID == record.VolumeUUID &&
		snapshot.RootIdentity == record.RootIdentity && snapshot.WorktreePath == record.ReviewRoot &&
		snapshot.BaseCommit == record.BaseCommit && snapshot.Head == record.BaseCommit &&
		(record.Fence == "" || string(snapshot.Volume.Fence) == record.Fence) &&
		(record.Snapshot == "" || snapshot.SnapshotIdentity == record.Snapshot && snapshot.Tree == record.Tree &&
			(len(snapshot.Paths) != 0) == record.HasChanges)
}

type volumeCompletion struct {
	before *domain.WorktreeVolumeRecord
	after  domain.WorktreeVolumeRecord
	sealed bool
	seal   domain.WorktreeSeal
	reason string
}

func (s *Service) completeVolumeWorktree(ctx context.Context, job run, receipt domain.ExecutionReceipt) (volumeCompletion, error) {
	var out volumeCompletion
	if job.attempt.ID == "" {
		return out, nil
	}
	turn, err := view(ctx, s, func(r domain.Reader) (domain.Turn, error) {
		t, err := r.Turn(job.turn.ID)
		if err == nil {
			out.before, err = readWorktreeVolume(r, t, job.attempt.ID)
		}
		return t, err
	})
	if err != nil || out.before == nil {
		return out, err
	}
	record := *out.before
	out.reason = "工作树卷写入能力或执行端终态未确认，保留写入锁等待对账"
	if !scheduler.ProvenTerminal(receipt.State) {
		return out, nil
	}
	if record.Lease == nil {
		unstarted := receipt.State == domain.RunNotStarted && stoppedBeforeLaunch(turn) && record.ObservedLease == nil &&
			receipt.Process == (domain.ProcessIdentity{}) && receipt.WorktreeVolumeLease == nil && receipt.WorktreeVolumeLaunchStopped == nil
		if !unstarted && s.inspectStoppedVolumeLaunch(ctx, turn, record, receipt) != nil {
			return out, nil
		}
		if record.WritableRoot == "" && !record.LaunchInvoked {
			sealed, err := s.fenceUnallocatedWorktreeVolume(ctx, job.attempt.ID, record)
			if err == nil {
				out.after, out.sealed = sealed, true
			}
			return out, nil
		}
	} else if receipt.WorktreeVolumeLease == nil || *receipt.WorktreeVolumeLease != *record.Lease ||
		(receipt.Process != (domain.ProcessIdentity{}) && receipt.Process != record.Lease.Control) ||
		s.inspectVolumeProcesses(ctx, turn, record) != nil {
		return out, nil
	}
	sealed, snapshot, err := s.sealVolumeWorktree(ctx, job.attempt.ID, record, false)
	if err != nil {
		return out, nil
	}
	out.after, out.sealed = sealed, true
	preview := workspacefs.WorktreePreview{Branch: sealed.Branch, BaseCommit: sealed.BaseCommit, Tree: snapshot.Tree}
	out.seal = worktreeSealFromPreview(job.attempt.ID, preview, &sealed)
	return out, nil
}

func sameWorktreeVolume(a, b domain.WorktreeVolumeRecord) bool {
	if !sameVolumeLease(a.Lease, b.Lease) || !sameVolumeLease(a.ObservedLease, b.ObservedLease) {
		return false
	}
	a.Lease, b.Lease = nil, nil
	a.ObservedLease, b.ObservedLease = nil, nil
	return a == b
}

func sameVolumeLease(a, b *domain.WorktreeVolumeLease) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func saveVolumeCompletion(tx domain.Transaction, turn domain.Turn, attemptID domain.ID, completion volumeCompletion) error {
	current, err := readWorktreeVolume(tx, turn, attemptID)
	if err != nil {
		return err
	}
	if current == nil || !sameWorktreeVolume(*current, *completion.before) {
		return domain.PreconditionFailed
	}
	if !completion.sealed {
		return nil
	}
	return insertWorktreeVolume(tx, turn, attemptID, completion.after)
}

func (s *Service) visitVolumeWorktree(ctx context.Context, attempt domain.Attempt, source string, record domain.WorktreeVolumeRecord, live bool,
	visit func(workspacefs.WorktreePreview, workspacefs.WorktreeDiff) error,
) (workspacefs.WorktreePreview, error) {
	var preview workspacefs.WorktreePreview
	if attempt.Worktree.Path != record.WritableRoot || attempt.Worktree.BaseCommit != record.BaseCommit || source != record.Source {
		return preview, workspacefs.ErrWorktreeVolumeChanged
	}
	if !live && (record.Fence == "" || record.Snapshot == "") {
		return preview, workspacefs.ErrWorktreeVolumeUnknown
	}
	if live {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
	}
	_, err := workspacefs.VisitWorktreeVolumeDiff(ctx, s.worktreeVolumesDir(), attempt.ID, record.Generation, live,
		func(snapshot workspacefs.WorktreeVolumeSnapshot, diff workspacefs.WorktreeDiff) error {
			if live {
				if snapshot.Volume.VolumeUUID != record.VolumeUUID || snapshot.RootIdentity != record.RootIdentity ||
					snapshot.WorktreePath != record.WritableRoot || snapshot.BaseCommit != record.BaseCommit || snapshot.Head != record.BaseCommit {
					return workspacefs.ErrWorktreeVolumeChanged
				}
			} else if !exactVolumeSnapshot(snapshot, record) {
				return workspacefs.ErrWorktreeVolumeChanged
			}
			preview = workspacefs.WorktreePreview{Branch: record.Branch, BaseCommit: record.BaseCommit, Tree: snapshot.Tree, Changed: len(snapshot.Paths) != 0}
			if visit != nil {
				return visit(preview, diff)
			}
			return nil
		})
	return preview, err
}

func (s *Service) releaseVolumeWorktree(ctx context.Context, attempt domain.Attempt, source string, record domain.WorktreeVolumeRecord, application domain.WorktreeApplication) error {
	if record.Fence == "" || record.Snapshot == "" || attempt.Worktree.Path != record.WritableRoot || attempt.Worktree.BaseCommit != record.BaseCommit {
		return workspacefs.ErrWorktreeVolumeChanged
	}
	if application.State != domain.WorktreeApplicationApplied && record.HasChanges {
		return workspacefs.ErrWorktreeDirty
	}
	if application.State == domain.WorktreeApplicationApplied && (record.Tree != application.Tree || record.Source != source) {
		return workspacefs.ErrWorktreeVolumeChanged
	}
	volume, err := workspacefs.InspectWorktreeVolume(ctx, s.worktreeVolumesDir(), attempt.ID)
	if err != nil || volume.VolumeUUID != record.VolumeUUID || volume.Generation != record.Generation || string(volume.Fence) != record.Fence {
		return errors.Join(workspacefs.ErrWorktreeVolumeChanged, err)
	}
	if _, err := workspacefs.UnmountWorktreeVolumeReview(ctx, s.worktreeVolumesDir(), attempt.ID, record.Generation); err != nil {
		return err
	}
	return dropWorktreeApplication(ctx, worktreeReviewState{attempt: attempt, root: source}, application)
}
