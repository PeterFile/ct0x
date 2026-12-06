package platform

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func darwinAuthorVolume(record domain.WorktreeVolumeRecord) domain.DarwinVerificationAuthor {
	return domain.DarwinVerificationAuthor{Generation: record.Generation, VolumeUUID: record.VolumeUUID, RootIdentity: record.RootIdentity,
		Fence: record.Fence, Snapshot: record.Snapshot}
}

func matchingDarwinAuthor(turn domain.Turn, attempt domain.Attempt, record domain.WorktreeVolumeRecord, receipt *domain.ExecutionReceipt) bool {
	return attempt.Worktree != nil && receipt != nil && receipt.WorktreeVolumeLease != nil && record.Lease != nil &&
		record.Generation != "" && record.VolumeUUID != "" && record.RootIdentity != "" && record.Fence != "" && record.Snapshot != "" && record.Tree != "" &&
		record.TurnID == turn.ID && turn.Process == record.Lease.Control && *record.Lease == *receipt.WorktreeVolumeLease &&
		record.WritableRoot == attempt.Worktree.Path && record.BaseCommit == attempt.Worktree.BaseCommit
}

func (s *Service) captureDarwinAuthorVerificationTree(ctx context.Context, job run, receipt domain.ExecutionReceipt, volume volumeCompletion) (domain.NativeVerificationTree, error) {
	var empty domain.NativeVerificationTree
	if !volume.sealed || receipt.WorktreeVolumeLease == nil || volume.after.Source != job.project.RootPath {
		return empty, nil
	}
	err := s.read(ctx, func(r domain.Reader) error {
		turn, err := r.Turn(job.turn.ID)
		if err != nil {
			return err
		}
		if turn.ClaimToken != job.turn.ClaimToken || turn.Scope != job.turn.Scope || turn.State != domain.RunRunning ||
			!matchingDarwinAuthor(turn, job.attempt, volume.after, &receipt) {
			return nativeVerificationUnavailable
		}
		return checkVerificationAuthorGrant(r, turn, job.attempt, job.project.RootPath)
	})
	if err != nil {
		return empty, err
	}
	return s.sealDarwinAuthorVerificationTree(ctx, job.turn, job.attempt, volume.after, volume.seal)
}

func (s *Service) sealDarwinAuthorVerificationTree(ctx context.Context, turn domain.Turn, attempt domain.Attempt, volume domain.WorktreeVolumeRecord, seal domain.WorktreeSeal) (domain.NativeVerificationTree, error) {
	var empty domain.NativeVerificationTree
	store := s.verifierPackDir()
	if err := s.prepareVerificationDirectory(store); err != nil {
		return empty, err
	}
	ref, err := workspacefs.SealWorktreeVolumeVerification(ctx, s.worktreeVolumesDir(), store, snapshotBinding(turn.Scope, attempt.TaskID, attempt.ID), volume)
	if err != nil {
		return empty, err
	}
	if ref.Tree != seal.Tree || seal.Revision == "" {
		return empty, nativeVerificationUnavailable
	}
	return domain.NativeVerificationTree{Scope: turn.Scope, TaskID: attempt.TaskID, TaskRevision: attempt.TaskRevision, AttemptID: attempt.ID,
		AuthorTurnID: turn.ID, Seal: seal, Pack: domain.VerificationTreeRef(ref), AuthorVolume: darwinAuthorVolume(volume)}, nil
}

func supportsDarwinVerification(transport domain.Provider, providerID string) bool {
	p, ok := transport.(domain.DarwinVerificationProvider)
	return ok && p.SupportsDarwinVerification(providerID)
}

func darwinVerificationAuthority(turn domain.Turn, work verificationWork) domain.DarwinVerificationAuthority {
	if len(turn.ClaimToken) != 64 || work.task.Mandate == nil {
		return domain.DarwinVerificationAuthority{}
	}
	return domain.DarwinVerificationAuthority{TaskID: work.task.ID, TaskRevision: work.task.Revision, MandateID: work.task.Mandate.ID,
		AuthorityGeneration: work.task.Mandate.AuthorityGeneration, PolicyID: work.policy.ID, PolicyRevision: work.policy.Revision,
		MemberID: turn.MemberID, SessionID: turn.SessionID, Generation: tokenGeneration(turn)}
}

func (s *Service) prepareDarwinVerification(ctx context.Context, job run, plan preparedPinnedVerification) error {
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		scope, authority, err := revalidatePinnedVerifier(tx, job, plan)
		if err != nil {
			return err
		}
		record := domain.DarwinVerificationRecord{Target: plan.target, Scope: *scope, Authority: authority}
		previous, err := tx.DarwinVerificationRecord(job.turn.Scope, job.turn.ID)
		if err == nil {
			if previous.Lease == nil && sameDarwinVerificationRecord(previous, record) {
				return nil
			}
			return domain.Conflict
		}
		if !errors.Is(err, domain.NotFound) {
			return err
		}
		return insertNativeVerificationAudit(tx, job.turn.Scope, "turn", job.turn.ID, domain.DarwinVerificationRecordEvent, record)
	})
}

func armDarwinVerification(tx domain.Transaction, job run, turn domain.Turn, plan preparedPinnedVerification, lease domain.DarwinVerificationLease) error {
	if !plan.darwin || lease.Control != turn.Process || lease.Control.PID <= 1 || lease.Control.PGID != lease.Control.PID ||
		lease.Worker.PID <= 1 || lease.Worker.PGID != lease.Worker.PID || lease.Control.PID == lease.Worker.PID ||
		lease.Control.BootID == "" || lease.Worker.BootID != lease.Control.BootID || lease.Control.StartedAt == "" || lease.Worker.StartedAt == "" ||
		!filepath.IsAbs(lease.ScratchDir) || filepath.Clean(lease.ScratchDir) != lease.ScratchDir || lease.ScratchKey == "" {
		return domain.PreconditionFailed
	}
	scope, authority, err := revalidatePinnedVerifier(tx, job, plan)
	if err != nil {
		return err
	}
	record, err := tx.DarwinVerificationRecord(turn.Scope, turn.ID)
	if err != nil {
		return err
	}
	expected := domain.DarwinVerificationRecord{Target: plan.target, Scope: *scope, Authority: authority, Lease: record.Lease}
	if !sameDarwinVerificationRecord(record, expected) || !darwinVerificationLeaseMatches(record, lease) {
		return nativeVerificationUnavailable
	}
	if record.Lease != nil {
		if *record.Lease == lease {
			return nil
		}
		return domain.Conflict
	}
	record.Lease = &lease
	return insertNativeVerificationAudit(tx, turn.Scope, "turn", turn.ID, domain.DarwinVerificationRecordEvent, record)
}

func darwinVerificationLeaseMatches(record domain.DarwinVerificationRecord, lease domain.DarwinVerificationLease) bool {
	return record.Target == lease.Target && len(record.Scope.Roots) == 1 && !record.Scope.Roots[0].Writable &&
		record.Scope.Roots[0].GrantID == record.Target.RequestID && record.Scope.Roots[0].Path == record.Scope.WorkingDir &&
		record.Scope.Fingerprint() == lease.ScopeHash
}

func sameDarwinVerificationRecord(a, b domain.DarwinVerificationRecord) bool {
	return a.Target == b.Target && a.Authority == b.Authority && a.Scope.Fingerprint() == b.Scope.Fingerprint() &&
		(a.Lease == nil && b.Lease == nil || a.Lease != nil && b.Lease != nil && *a.Lease == *b.Lease)
}

func darwinVerificationTerminal(record domain.DarwinVerificationRecord, turn domain.Turn, receipt *domain.ExecutionReceipt) bool {
	if record.Lease == nil {
		return receipt.State == domain.RunNotStarted && turn.Process.PID == 0 && receipt.Process == (domain.ProcessIdentity{})
	}
	return receipt.DarwinVerification != nil && *record.Lease == receipt.DarwinVerification.Lease &&
		record.Lease.Control == turn.Process && receipt.Process == turn.Process && darwinVerificationLeaseMatches(record, *record.Lease)
}

func darwinUnlaunchedVerification(turn domain.Turn, record *domain.DarwinVerificationRecord) bool {
	boot, gated := strings.CutPrefix(turn.Process.BootID, gatedLaunchBootPrefix)
	return record != nil && record.Lease == nil && gated && boot != "" && turn.Process == (domain.ProcessIdentity{BootID: turn.Process.BootID}) && turn.AcceptedAt == nil && turn.Receipt == nil
}

func (s *Service) inspectDarwinVerificationReconciliation(ctx context.Context, turn domain.Turn, record domain.DarwinVerificationRecord) error {
	node, err := s.scopedExecutionNode(ctx, turn.ProjectID)
	if err != nil || node.ID != record.Scope.NodeID {
		return domain.PreconditionFailed
	}
	if darwinUnlaunchedVerification(turn, &record) {
		return nil
	}
	if record.Lease == nil {
		if turn.Process.PID <= 1 {
			return domain.PreconditionFailed
		}
		state, err := node.Transport.Inspect(ctx, turn.Process)
		if err != nil {
			return err
		}
		if state != domain.ProcessAbsent {
			return domain.PreconditionFailed
		}
		return nil
	}
	if record.Lease.Control != turn.Process || !darwinVerificationLeaseMatches(record, *record.Lease) {
		return domain.PreconditionFailed
	}
	p, ok := node.Transport.(domain.DarwinVerificationProvider)
	if !ok {
		return domain.Unavailable
	}
	state, err := p.InspectDarwinVerification(ctx, *record.Lease)
	if err != nil {
		return err
	}
	if state != domain.ProcessAbsent {
		return domain.PreconditionFailed
	}
	return nil
}

func (s *Service) cleanupDarwinVerification(ctx context.Context, record domain.DarwinVerificationRecord) {
	node, err := s.executionNode(record.Scope.NodeID)
	if err != nil {
		return
	}
	if record.Lease != nil {
		p, ok := node.Transport.(domain.DarwinVerificationProvider)
		if !ok {
			return
		}
		if err := p.CleanupDarwinVerification(ctx, *record.Lease); err != nil {
			slog.Warn("无法回收 macOS 验证运行目录", "error", err)
			return
		}
	}
	if len(record.Scope.Roots) != 1 || record.Scope.Roots[0].Writable || record.Scope.Roots[0].Path != record.Scope.WorkingDir {
		return
	}
	if err := workspacefs.CleanupPinnedVerificationTree(s.verifierMaterializeDir(), record.Scope.WorkingDir, record.Scope.Roots[0].ResourceKey); err != nil {
		slog.Warn("无法回收 macOS 验证固定代码目录", "error", err)
	}
}

type sealedDarwinVerificationSource struct {
	attempt domain.Attempt
	turn    domain.Turn
	volume  domain.WorktreeVolumeRecord
	seal    domain.WorktreeSeal
}

func existingDarwinVerificationSource(r domain.Reader, scope domain.Scope, sub domain.Submission) (*sealedDarwinVerificationSource, error) {
	a, err := r.Attempt(scope.ProjectID, sub.AttemptID)
	if err != nil {
		return nil, err
	}
	if a.Worktree == nil || a.TurnID == "" || a.State != domain.RunSucceeded || a.TaskRevision != sub.TaskRevision || a.TaskID != sub.TaskID {
		return nil, nil
	}
	t, err := r.Turn(a.TurnID)
	if err != nil {
		return nil, err
	}
	if t.State != domain.RunSucceeded || t.Scope != scope || t.Receipt == nil || t.Receipt.WorktreeVolumeLease == nil {
		return nil, nil
	}
	if _, err := r.NativeVerificationTree(scope, a.ID); err == nil {
		return nil, nil
	} else if !errors.Is(err, domain.NotFound) {
		return nil, err
	}
	volume, err := readWorktreeVolume(r, t, a.ID)
	if err != nil {
		return nil, err
	}
	if volume == nil || !matchingDarwinAuthor(t, a, *volume, t.Receipt) {
		return nil, nil
	}
	seal := worktreeSealFromPreview(a.ID, workspacefs.WorktreePreview{Branch: volume.Branch, BaseCommit: volume.BaseCommit, Tree: volume.Tree}, volume)
	executed, err := r.WorktreeRevision(scope.ProjectID, a.ID)
	if err != nil {
		return nil, err
	}
	submitted, err := r.SubmissionWorktreeRevision(scope.ProjectID, sub.ID)
	if err != nil {
		return nil, err
	}
	if seal.Revision != executed || seal.Revision != submitted {
		return nil, nil
	}
	if err := checkVerificationAuthorGrant(r, t, a, volume.Source); err != nil {
		if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.PreconditionFailed) {
			return nil, nil
		}
		return nil, err
	}
	return &sealedDarwinVerificationSource{attempt: a, turn: t, volume: *volume, seal: seal}, nil
}

func (s *Service) saveExistingDarwinVerificationTree(ctx context.Context, scope domain.Scope, taskID domain.ID,
	in domain.VerificationRequestInput, want sealedDarwinVerificationSource, automatic *domain.AutomaticVerification,
) (*domain.NativeVerificationTree, error) {
	release := s.guardFiles("turn:" + string(want.turn.ID))
	defer release()
	load := func(r domain.Reader) (verificationAdmission, error) {
		return loadVerificationRequest(r, scope, taskID, in, automatic)
	}
	current, err := view(ctx, s, load)
	if err != nil {
		return nil, err
	}
	if current.tree != nil {
		if current.tree.AuthorVolume == darwinAuthorVolume(want.volume) && current.tree.Seal == want.seal {
			return current.tree, nil
		}
		return nil, nativeVerificationUnavailable
	}
	matches := func(got *sealedDarwinVerificationSource) bool {
		return got != nil && got.attempt.ID == want.attempt.ID && got.turn.ID == want.turn.ID && got.turn.ClaimToken == want.turn.ClaimToken &&
			got.seal == want.seal && sameWorktreeVolume(got.volume, want.volume)
	}
	if !matches(current.sealedDarwin) {
		return nil, nativeVerificationUnavailable
	}
	tree, err := s.sealDarwinAuthorVerificationTree(ctx, want.turn, want.attempt, want.volume, want.seal)
	if err != nil {
		return nil, worktreeReviewError(err)
	}
	err = s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		latest, err := load(tx)
		if err != nil {
			return err
		}
		if !matches(latest.sealedDarwin) || latest.policy.ID != current.policy.ID || latest.policy.Revision != current.policy.Revision || latest.member.ID != current.member.ID || latest.member.ProviderID != current.member.ProviderID || latest.member.Model != current.member.Model {
			return nativeVerificationUnavailable
		}
		return writeTerminalNativeVerificationTree(tx, latest.scope, tree)
	})
	if err != nil {
		return nil, err
	}
	return &tree, nil
}
