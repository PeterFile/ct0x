package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
	"agentworkspace/internal/workspacefs"
)

const gatedLaunchBootPrefix = "launch-gated:"

func stoppedBeforeLaunch(t domain.Turn) bool {
	bootID, gated := strings.CutPrefix(t.Process.BootID, gatedLaunchBootPrefix)
	return gated && bootID != "" && t.Process == (domain.ProcessIdentity{BootID: t.Process.BootID}) &&
		t.AcceptedAt == nil && t.Receipt == nil && (t.State == domain.RunStarting || t.State == domain.RunCancelRequested)
}

func requeueUnstartedTurn(tx domain.Transaction, events *[]domain.Event, t domain.Turn) error {
	t.UpdatedAt = now()
	state := domain.WakeupPending
	if t.State == domain.RunCancelRequested {
		t.State, t.Reason = domain.RunAbortedAfterCrash, "已取消，提供方未启动"
		state = domain.WakeupSuppressed
	} else {
		t.State, t.Reason = domain.RunNotStarted, "重启前未启动，已重新排队"
	}
	if err := tx.UpdateTurn(t, t.ClaimToken); err != nil {
		return err
	}
	if err := requeueRunBatch(tx, t, state, nil); err != nil {
		return err
	}
	if err := tx.ReleaseClaims(t.ID); err != nil {
		return err
	}
	emit(events, domain.EventTurn, t.Scope, t.ID)
	if t.TaskID != "" {
		return releaseTaskTeam(tx, events, t.Scope, t.TaskID)
	}
	return nil
}

func requeueRunBatch(tx domain.Transaction, t domain.Turn, state domain.WakeupState, retryAt *time.Time) error {
	a, err := tx.TurnAttempt(t.ID)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	preserveAttempt := a.ID != "" && a.ActorID == domain.LocalUser && state == domain.WakeupPending
	if a.ID != "" {
		if preserveAttempt {
			err = tx.RequeueUnstartedAttempt(a, t.UpdatedAt)
		} else {
			a.State, a.UpdatedAt, a.CancelRequestedAt = t.State, t.UpdatedAt, t.CancelRequestedAt
			err = tx.SaveAttempt(a)
		}
		if err != nil {
			return err
		}
	}
	wakeups, err := tx.TurnWakeups(t.ID)
	if err != nil {
		return err
	}
	for _, wake := range wakeups {
		wake.State, wake.UpdatedAt = state, t.UpdatedAt
		if state == domain.WakeupPending {
			wake.RetryOfTurnID = t.ID
			if !preserveAttempt {
				wake.AttemptID = ""
			}
			if retryAt != nil {
				wake.RetryCount++
				wake.NotBefore = retryAt
			}
		}
		if err := tx.SaveWakeup(wake); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) StartAttempt(ctx context.Context, scope domain.Scope, id domain.ID, in domain.AttemptInput, m domain.Mutation) (domain.Attempt, error) {
	return mutateScope(ctx, s, "start_attempt:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Attempt, error) {
		var a domain.Attempt
		t, err := tx.Task(scope, id)
		if err != nil {
			return a, err
		}
		if t.Status != domain.TaskOpen || t.Assignment == nil || t.Mandate == nil || t.Mandate.ID != t.Assignment.MandateID {
			return a, domain.Forbidden
		}
		if t.ActiveAttemptID != "" {
			previous, err := tx.Attempt(scope.ProjectID, t.ActiveAttemptID)
			if err != nil {
				return a, err
			}
			if scheduler.Active(previous.State) {
				return a, domain.Conflict
			}
		}
		if _, err := taskAuthority(tx, scope, t); err != nil {
			return a, err
		}
		if _, err := taskGrants(tx, scope, t, t.Assignment.MemberID); err != nil {
			return a, err
		}
		if err := readyDependencies(tx, events, scope, t, t.Assignment.MemberID); err != nil {
			return a, err
		}
		a = domain.Attempt{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskID: id, TaskRevision: t.Revision,
			AssignmentID: t.Assignment.ID, ActorID: domain.LocalUser, State: domain.RunStarting, CreatedAt: now(), UpdatedAt: now()}
		if err := tx.SaveAttempt(a); err != nil {
			return a, err
		}
		t.ActiveAttemptID = a.ID
		if err := tx.SaveTask(t.Task); err != nil {
			return a, err
		}
		message, err := recordMessage(tx, events, scope, domain.LocalUser, domain.SourcePolicy, "开始执行任务："+t.Title)
		if err != nil {
			return a, err
		}
		if _, err := enqueue(tx, events, message, t.Assignment.MemberID, domain.Wakeup{Reason: "start_attempt", TaskID: id,
			AssignmentID: t.Assignment.ID, AttemptID: a.ID}); err != nil {
			return a, err
		}
		emit(events, domain.EventTask, scope, id)
		return a, nil
	})
}

func execution(r domain.Reader, project, id domain.ID) (domain.Attempt, domain.Turn, error) {
	a, err := r.Attempt(project, id)
	if err == nil {
		if a.TurnID == "" {
			return a, domain.Turn{}, nil
		}
		t, err := r.Turn(a.TurnID)
		return a, t, err
	}
	if !errors.Is(err, domain.NotFound) {
		return a, domain.Turn{}, err
	}
	t, err := r.Turn(id)
	if err != nil {
		return a, t, err
	}
	if t.ProjectID != project {
		return a, t, domain.NotFound
	}
	if _, err := r.TurnAttempt(t.ID); err == nil {
		return a, t, domain.NotFound
	} else if !errors.Is(err, domain.NotFound) {
		return a, t, err
	}
	return domain.Attempt{ID: t.ID, ProjectID: t.ProjectID, ChannelID: t.ChannelID, ActorID: t.MemberID, TurnID: t.ID, State: t.State,
		CancelRequestedAt: t.CancelRequestedAt, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}, t, nil
}

func unclaimedAttempt(a domain.Attempt) bool {
	return a.TurnID == "" && (a.State == domain.RunStarting || a.State == domain.RunCancelRequested)
}

func cancelUnclaimedAttempt(tx domain.Transaction, a *domain.Attempt, at time.Time) (domain.Scope, error) {
	w, err := tx.PendingAttemptWakeup(*a)
	if err != nil {
		return w.Scope, err
	}
	duplicates, err := tx.PendingAuthorizedWorkWakeups(*a, w.MemberID)
	if err != nil {
		return w.Scope, err
	}
	if a.CancelRequestedAt == nil {
		a.CancelRequestedAt = &at
	}
	a.State, a.UpdatedAt = domain.RunAborted, at
	if err := tx.SaveAttempt(*a); err != nil {
		return w.Scope, err
	}
	for _, pending := range append(duplicates, w) {
		if err := suppressWake(tx, pending); err != nil {
			return w.Scope, err
		}
	}
	return w.Scope, nil
}

func (s *Service) CancelAttempt(ctx context.Context, project, id domain.ID, m domain.Mutation) (domain.Attempt, error) {
	var signal domain.Turn
	a, err := mutate(ctx, s, "cancel_attempt:"+string(id), domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Attempt, error) {
		a, t, err := execution(tx, project, id)
		if err != nil {
			return a, err
		}
		if a.State == domain.RunCancelRequested && t.ID != "" {
			return a, nil
		}
		if !scheduler.Active(a.State) || a.State == domain.RunUnknown {
			return a, domain.PreconditionFailed
		}
		at := now()
		if t.ID == "" {
			if err := requireActiveScope(tx, domain.Scope{ProjectID: project, ChannelID: a.ChannelID}); err != nil {
				return a, err
			}
			if !unclaimedAttempt(a) {
				return a, domain.PreconditionFailed
			}
			scope, err := cancelUnclaimedAttempt(tx, &a, at)
			if err != nil {
				return a, err
			}
			emit(events, domain.EventTask, scope, a.TaskID)
			return a, nil
		}
		a.State, a.CancelRequestedAt, a.UpdatedAt = domain.RunCancelRequested, &at, at
		t.State, t.CancelRequestedAt, t.UpdatedAt = a.State, &at, at
		if err := tx.UpdateTurn(t, t.ClaimToken); err != nil {
			return a, err
		}
		if err := updateAttempt(tx, t); err != nil {
			return a, err
		}
		signal = t
		emit(events, domain.EventTurn, t.Scope, t.ID)
		return a, nil
	})
	if err == nil && signal.ID != "" {
		s.signalCancellation(ctx, []domain.Turn{signal})
	}
	return a, err
}

func (s *Service) signalCancellation(ctx context.Context, turns []domain.Turn) {
	if len(turns) == 0 {
		return
	}
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	for _, turn := range turns {
		s.events.PublishLiveActivity(turn.Scope, turn.ID, turn.MemberID, domain.ProviderActivity{State: domain.RunCancelRequested})
		if turn.Process.PID > 1 {
			if node, err := s.scopedExecutionNode(signalCtx, turn.ProjectID); err == nil {
				_ = node.Transport.Cancel(signalCtx, turn.Process, turn.ClaimToken)
			}
		}
	}
}

type observation struct {
	detail     domain.ReconcileDetail
	size       int64
	effects    []domain.WorkspaceOperationEffect
	sameBefore bool
	sameAfter  bool
}

type reconciliation struct {
	turn       domain.Turn
	node       *executionNode
	operations []domain.WorkspaceOperation
	grants     []domain.WorkspaceGrant
	native     *domain.NativeWorkerRecord
	darwin     *domain.DarwinVerificationRecord
	volume     *domain.WorktreeVolumeRecord
}

func (s *Service) ReconcileAttempt(ctx context.Context, project, id domain.ID, in domain.ReconcileInput, m domain.Mutation) (domain.ReconcileResult, error) {
	var out domain.ReconcileResult
	first, err := view(ctx, s, func(r domain.Reader) (domain.Turn, error) {
		_, t, err := execution(r, project, id)
		return t, err
	})
	if err != nil {
		return out, err
	}
	release := s.guardFiles("turn:" + string(first.ID))
	defer release()
	snapshot, err := view(ctx, s, func(r domain.Reader) (reconciliation, error) {
		var snapshot reconciliation
		a, t, err := execution(r, project, id)
		if err != nil {
			return snapshot, err
		}
		snapshot.turn = t
		snapshot.volume, err = readWorktreeVolume(r, t, a.ID)
		if err != nil {
			return snapshot, err
		}
		darwin, err := r.DarwinVerificationRecord(t.Scope, t.ID)
		if err == nil {
			snapshot.darwin = &darwin
		} else if !errors.Is(err, domain.NotFound) {
			return snapshot, err
		}
		if !reconcilableVerificationAttempt(t, in.Process, snapshot.volume, snapshot.darwin) {
			return snapshot, nil
		}
		snapshot.node, err = s.projectExecutionNode(r, t.ProjectID)
		if err != nil {
			return snapshot, domain.Problem{Code: domain.PreconditionFailed, Message: "原执行节点不可用，无法核验进程和写入证据"}
		}
		worker, err := r.NativeWorkerRecord(t.Scope, t.ID)
		if err == nil {
			snapshot.native = &worker
		} else if !errors.Is(err, domain.NotFound) {
			return snapshot, err
		}
		if snapshot.native != nil && snapshot.volume != nil || snapshot.darwin != nil && (snapshot.native != nil || snapshot.volume != nil) {
			return snapshot, domain.PreconditionFailed
		}
		ops, err := r.Operations(t.ID)
		if err != nil {
			return snapshot, err
		}
		keys := make(map[string]domain.ID)
		for _, op := range ops {
			if scheduler.PendingWrite(op.Outcome) {
				snapshot.operations = append(snapshot.operations, op)
				keys[op.ResourceKey] = op.MemberID
			}
		}
		if len(keys) > 0 {
			roots, err := r.TurnExecutionRoots(t.ID)
			if err != nil {
				return snapshot, err
			}
			for _, er := range roots {
				if er.NodeID != snapshot.node.ID || keys[er.ResourceKey] != er.MemberID {
					continue
				}
				delete(keys, er.ResourceKey)
				snapshot.grants = append(snapshot.grants, domain.WorkspaceGrant{GrantInput: domain.GrantInput{MemberID: er.MemberID}, ResourceKey: er.ResourceKey, ResolvedRoot: er.ResolvedRoot, NodeID: er.NodeID})
			}
		}
		for q := (domain.PageQuery{Limit: 100}); len(keys) > 0; {
			page, err := r.Grants(t.Scope, q)
			if err != nil {
				return snapshot, err
			}
			for _, grant := range page.Items {
				if grant.NodeID != snapshot.node.ID || keys[grant.ResourceKey] != grant.MemberID {
					continue
				}
				delete(keys, grant.ResourceKey)
				snapshot.grants = append(snapshot.grants, grant)
			}
			if page.NextCursor == "" {
				break
			}
			q.Before = page.NextCursor
		}
		if a.Worktree != nil && len(keys) > 0 {
			claims, err := r.Claims(t.ID)
			if err != nil {
				return snapshot, err
			}
			for _, claim := range claims {
				if claim.NodeID != snapshot.node.ID || keys[claim.Key] != claim.MemberID || claim.AttemptID != a.ID {
					continue
				}
				delete(keys, claim.Key)
				snapshot.grants = append(snapshot.grants, domain.WorkspaceGrant{GrantInput: domain.GrantInput{MemberID: claim.MemberID}, ResourceKey: claim.Key, ResolvedRoot: a.Worktree.Path, NodeID: claim.NodeID})
			}
		}
		if len(keys) > 0 {
			return snapshot, domain.PreconditionFailed
		}
		return snapshot, nil
	})
	if err != nil {
		return out, err
	}
	var observed []observation
	var details []domain.ReconcileDetail
	var probeErr error
	var nativeReview *domain.NativeReconcileReview
	var fencedVolume domain.WorktreeVolumeRecord
	if reconcilableVerificationAttempt(snapshot.turn, in.Process, snapshot.volume, snapshot.darwin) {
		if snapshot.volume != nil {
			fencedVolume, nativeReview, probeErr = s.inspectVolumeReconciliation(ctx, id, snapshot.turn, *snapshot.volume)
		} else if snapshot.native != nil {
			nativeReview, probeErr = s.inspectNativeReconciliation(ctx, snapshot.turn, *snapshot.native)
		} else if snapshot.darwin != nil {
			probeErr = s.inspectDarwinVerificationReconciliation(ctx, snapshot.turn, *snapshot.darwin)
		} else {
			state, err := snapshot.node.Transport.Inspect(ctx, in.Process)
			if err != nil {
				probeErr = err
			} else if state != domain.ProcessAbsent {
				probeErr = domain.PreconditionFailed
			}
		}
		if probeErr == nil {
			for _, op := range snapshot.operations {
				var o observation
				var err error
				confirmed := in.Mode == domain.ReconcileConfirmedWrite
				if snapshot.volume != nil {
					o, err = s.observeVolumeOperation(ctx, snapshot.turn, fencedVolume, op, confirmed)
				} else {
					o, err = s.observeOperation(ctx, snapshot.grants, op, confirmed)
				}
				if err != nil {
					probeErr = err
					break
				}
				observed, details = append(observed, o), append(details, o.detail)
			}
		}
	}
	const reason = "已核对进程与文件证据"
	result, err := mutate(ctx, s, "reconcile_attempt:"+string(id), domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ReconcileResult, error) {
		a, t, err := execution(tx, project, id)
		if err != nil {
			return out, err
		}
		if !reconcilableVerificationAttempt(t, in.Process, snapshot.volume, snapshot.darwin) || snapshot.turn.State != t.State || snapshot.turn.ClaimToken != t.ClaimToken ||
			!snapshot.turn.UpdatedAt.Equal(t.UpdatedAt) {
			return out, domain.PreconditionFailed
		}
		if probeErr != nil {
			return out, probeErr
		}
		if snapshot.native != nil {
			current, err := tx.NativeWorkerRecord(t.Scope, t.ID)
			if err != nil {
				return out, err
			}
			if current.Lease != snapshot.native.Lease || current.Baseline != snapshot.native.Baseline ||
				current.Scope.Fingerprint() != snapshot.native.Scope.Fingerprint() {
				return out, domain.PreconditionFailed
			}
		}
		if snapshot.darwin != nil {
			current, err := tx.DarwinVerificationRecord(t.Scope, t.ID)
			if err != nil {
				return out, err
			}
			if !sameDarwinVerificationRecord(current, *snapshot.darwin) {
				return out, domain.PreconditionFailed
			}
		}
		if snapshot.volume != nil {
			completion := volumeCompletion{before: snapshot.volume, after: fencedVolume, sealed: true}
			if err := saveVolumeCompletion(tx, t, id, completion); err != nil {
				return out, err
			}
		}
		ops, err := tx.Operations(t.ID)
		if err != nil {
			return out, err
		}
		pending := make([]domain.WorkspaceOperation, 0, len(snapshot.operations))
		for _, op := range ops {
			if scheduler.PendingWrite(op.Outcome) {
				pending = append(pending, op)
			}
		}
		if len(pending) != len(snapshot.operations) {
			return out, domain.PreconditionFailed
		}
		for i, op := range pending {
			if string(auditPayload(op)) != string(auditPayload(snapshot.operations[i])) ||
				!bytes.Equal(op.FileMovePlan, snapshot.operations[i].FileMovePlan) {
				return out, domain.PreconditionFailed
			}
		}

		if len(pending) > 0 || nativeReview != nil {
			confirm := make(map[domain.ID]domain.ReconcileHash, len(in.Confirmations))
			for _, c := range in.Confirmations {
				confirm[c.OperationID] = c
			}
			valid := in.Mode == domain.ReconcileConfirmedWrite && len(confirm) == len(pending) && len(confirm) == len(in.Confirmations)
			for _, d := range details {
				e, ok := confirm[d.OperationID]
				if !ok || d.EffectsIncomplete || e.PreimageHash != d.PreimageHash || e.PreimageExists != d.PreimageExists ||
					e.ObservedHash != d.ObservedHash || e.ObservedExists != d.ObservedExists ||
					e.EffectsRevision != d.EffectsRevision {
					valid = false
				}
			}
			if nativeReview == nil {
				valid = valid && in.NativeRevision == ""
			} else {
				valid = valid && in.NativeRevision == nativeReview.Revision
			}
			if !valid {
				problem := domain.Problem{Code: domain.PreconditionRequired, Writes: details, NativeReview: nativeReview}
				if nativeReview != nil {
					problem.Message = "请核对原生执行造成的目录变更并再次确认"
				}
				for _, detail := range details {
					if detail.EffectsIncomplete {
						problem.Message = "路径操作的预像或目标未得到完整核验，执行锁仍保留"
						break
					}
					if detail.PreimageUnverified {
						problem.Message = "换出的文件预像尚未核实，请核对磁盘和暂存证据后再次确认"
						break
					}
				}
				return out, problem
			}
		} else if in.Mode != domain.ReconcileNoWriteOps || len(in.Confirmations) != 0 || in.NativeRevision != "" {
			return out, domain.Invalid
		}
		at := now()
		for i, op := range pending {
			o := observed[i]
			op.ObservedHash, op.ObservedSize, op.FinishedAt = o.detail.ObservedHash, o.size, &at
			op.Effects = o.effects
			switch {
			case op.ErrorCode == workspaceExchangedWrongPreimage:
				op.Outcome = domain.OperationUnknown
			case o.sameAfter && !exchangePreimageUnverified(op.ErrorCode):
				op.Outcome = domain.OperationDone
			case o.sameBefore:
				op.Outcome = domain.OperationUnchanged
			default:
				op.Outcome = domain.OperationUnknown
				op.ErrorCode = "changed_confirmed"
			}
			if _, err := tx.SaveOperation(op); err != nil {
				return out, err
			}
			emit(events, domain.EventOperation, t.Scope, op.ID)
		}
		var darwinLease *domain.DarwinVerificationLease
		if snapshot.darwin != nil {
			darwinLease = snapshot.darwin.Lease
		}
		payload, err := json.Marshal(struct {
			Process domain.ProcessIdentity          `json:"process"`
			Mode    domain.ReconcileMode            `json:"mode"`
			Writes  []domain.ReconcileDetail        `json:"writes"`
			Native  *domain.NativeReconcileReview   `json:"native_review,omitempty"`
			Darwin  *domain.DarwinVerificationLease `json:"darwin_verification,omitempty"`
		}{in.Process, in.Mode, details, nativeReview, darwinLease})
		if err != nil {
			return out, err
		}
		audit := domain.AuditEvent{ID: newID(), Scope: t.Scope, ActorID: domain.LocalUser, Type: "execution_reconciled", EntityType: "turn", EntityID: t.ID, Payload: payload, CreatedAt: at}
		if err := tx.InsertAudit(audit); err != nil {
			return out, err
		}
		t.State, t.UpdatedAt, t.Reason = domain.RunFailedReconciled, at, reason
		if a.CancelRequestedAt != nil {
			t.State = domain.RunAbortedAfterCrash
		}
		if err := tx.UpdateTurn(t, t.ClaimToken); err != nil {
			return out, err
		}
		if err := updateAttempt(tx, t); err != nil {
			return out, err
		}
		if err := settleRunBatch(tx, t, domain.WakeupSettled); err != nil {
			return out, err
		}
		wake, err := tx.Wakeup(t.WakeupID)
		if err != nil {
			return out, err
		}
		if err := settleDelegationBatches(tx, events, t, wake, t.State); err != nil {
			return out, err
		}
		if err := tx.ReleaseClaims(t.ID); err != nil {
			return out, err
		}
		a.State, a.UpdatedAt = t.State, at
		emit(events, domain.EventTurn, t.Scope, t.ID)
		return domain.ReconcileResult{Attempt: a, Mode: in.Mode, AuditID: audit.ID}, nil
	})
	if err == nil {
		s.events.FinishLiveActivity(first.ID, result.Attempt.State, reason)
		if snapshot.volume == nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			s.cleanupReconciledDeletes(cleanup, snapshot.grants, snapshot.operations)
			cancel()
		}
		if snapshot.darwin != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			s.cleanupDarwinVerification(cleanup, *snapshot.darwin)
		}
	}
	return result, err
}

func (s *Service) cleanupReconciledDeletes(ctx context.Context, grants []domain.WorkspaceGrant, ops []domain.WorkspaceOperation) {
	quarantine := s.deleteQuarantineDir()
	for _, op := range ops {
		if op.Kind != "delete" || len(op.FileMovePlan) == 0 {
			continue
		}
		var plan workspacefs.FileMutationPlan
		if json.Unmarshal(op.FileMovePlan, &plan) != nil {
			continue
		}
		for _, grant := range grants {
			if grant.ResourceKey != op.ResourceKey || grant.MemberID != op.MemberID {
				continue
			}
			root, err := s.openGrant(grant)
			if err == nil {
				_ = root.CleanupMutationStage(ctx, plan, quarantine)
				_ = root.Close()
			}
			break
		}
	}
}

func reconcilable(t domain.Turn, process domain.ProcessIdentity) bool {
	return t.ID != "" && (t.State == domain.RunUnknown || t.State == domain.RunCancelRequested) && t.Process == process &&
		process.PID > 1 && process.PGID > 1 && process.StartedAt != "" && process.BootID != ""
}

func reconcilableVerificationAttempt(t domain.Turn, process domain.ProcessIdentity, volume *domain.WorktreeVolumeRecord, darwin *domain.DarwinVerificationRecord) bool {
	return reconcilableAttempt(t, process, volume) || t.ID != "" && (t.State == domain.RunUnknown || t.State == domain.RunCancelRequested) && t.Process == process && darwinUnlaunchedVerification(t, darwin)
}

func reconcilableAttempt(t domain.Turn, process domain.ProcessIdentity, volume *domain.WorktreeVolumeRecord) bool {
	return reconcilable(t, process) || volume != nil && t.Process == process && unlaunchedVolumeAttempt(t, *volume)
}

func (s *Service) observeOperation(ctx context.Context, grants []domain.WorkspaceGrant, op domain.WorkspaceOperation, confirmed bool) (observation, error) {
	out := observation{detail: domain.ReconcileDetail{OperationID: op.ID, Path: op.Path, PreimageHash: op.PreimageHash, PreimageExists: op.PreimageExists, PreimageUnverified: exchangePreimageUnverified(op.ErrorCode)}}
	for _, grant := range grants {
		if grant.ResourceKey != op.ResourceKey || grant.MemberID != op.MemberID {
			continue
		}
		root, err := s.openGrant(grant)
		if err != nil {
			return out, err
		}
		defer root.Close()
		return observeWorkspaceOperationWithOptions(ctx, root, op, s.blobs.MaxBytes(), confirmed, workspacefs.FileMutationObserveOptions{QuarantineRoot: s.deleteQuarantineDir()})
	}
	return out, domain.PreconditionFailed
}

func (s *Service) openGrant(g domain.WorkspaceGrant) (*workspacefs.Root, error) {
	node, err := s.executionNode(g.NodeID)
	if err != nil {
		return nil, err
	}
	directory, err := node.ResolveRoot(g.ResolvedRoot)
	if err != nil || directory.ResourceKey != g.ResourceKey || directory.Path != g.ResolvedRoot {
		return nil, domain.PreconditionFailed
	}
	return workspacefs.Open(directory.LocalPath, directory.Identity)
}
