package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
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
		if t.TaskID != "" {
			a, err := tx.TurnAttempt(t.ID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return err
			}
			if len(a.RepositoryWorktrees) > 0 {
				t.Reason = "重启前已登记仓库工作树，请核对后手动重试"
				state = domain.WakeupSuppressed
				x, err := tx.CurrentExecutorSwitch(a.AssignmentID)
				if err != nil {
					return err
				}
				if x.Status == domain.SwitchReady && x.WakeupID == t.WakeupID && x.DeliveryID == t.DeliveryID &&
					x.TaskID == a.TaskID && x.TaskRevision == a.TaskRevision && x.Scope == t.Scope && x.MemberID == t.MemberID {
					t.Receipt = &domain.ExecutionReceipt{State: domain.RunNotStarted, WriteEvidence: domain.WriteInputNotSent, FinishedAt: &t.UpdatedAt}
					state = domain.WakeupSettled
				}
			}
		}
	}
	if err := tx.UpdateTurn(t, t.ClaimToken); err != nil {
		return err
	}
	if err := requeueRunBatch(tx, events, t, state, nil); err != nil {
		return err
	}
	if state == domain.WakeupSuppressed && t.TaskID != "" {
		wake, err := tx.Wakeup(t.WakeupID)
		if err != nil {
			return err
		}
		if err := settleDelegationBatches(tx, events, t, wake, t.State); err != nil {
			return err
		}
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

func requeueRunBatch(tx domain.Transaction, events *[]domain.Event, t domain.Turn, state domain.WakeupState, retryAt *time.Time) error {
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
	if state == domain.WakeupSuppressed {
		return settleRunBatch(tx, events, t, state)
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
		return startAttempt(tx, events, scope, id, in)
	})
}

func startAttempt(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.AttemptInput) (domain.Attempt, error) {
	var a domain.Attempt
	t, err := tx.Task(scope, id)
	if err != nil {
		return a, err
	}
	if t.PauseState != "" || t.Status != domain.TaskOpen || t.Assignment == nil || t.Mandate == nil || t.Mandate.ID != t.Assignment.MandateID {
		return a, domain.Forbidden
	}
	if pending, _, err := tx.TaskDependencyState(scope, id); err != nil {
		return a, err
	} else if pending {
		return a, domain.Problem{Code: domain.Conflict, Message: "前置任务全部完成后将自动启动，请勿重复开始"}
	}
	if (in.SwitchID == "") != (in.ActiveAttemptID == "") {
		return a, domain.Invalid
	}
	if in.ActiveAttemptID != "" && in.ActiveAttemptID != t.ActiveAttemptID {
		return a, staleExecutorSwitch
	}
	var retry domain.TaskExecutorSwitch
	if t.ActiveAttemptID != "" {
		previous, err := tx.Attempt(scope.ProjectID, t.ActiveAttemptID)
		if err != nil {
			return a, err
		}
		if scheduler.Active(previous.State) {
			return a, domain.Conflict
		}
		x, err := tx.CurrentExecutorSwitch(t.Assignment.ID)
		if err != nil {
			return a, err
		}
		if x.Status == domain.SwitchReady {
			failed, err := tx.ExecutorRetrySource(t, x)
			if err != nil {
				return a, err
			}
			if failed.ID == "" {
				return a, domain.Problem{Code: domain.Conflict, Message: "切换已排队，请先处理本任务的待答问题或等待执行。"}
			}
			retry = x
		}
	}
	if in.SwitchID != "" && in.SwitchID != retry.ID {
		return a, staleExecutorSwitch
	}
	return startTaskAttempt(tx, events, scope, t, retry)
}

func startTaskAttempt(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, t domain.TaskDetails, retry domain.TaskExecutorSwitch) (domain.Attempt, error) {
	var a domain.Attempt
	id := t.ID
	if _, err := taskAuthority(tx, scope, t); err != nil {
		return a, err
	}
	if err := checkAttemptRoot(tx, scope, t); err != nil {
		return a, err
	}
	if t.ActiveAttemptID != "" {
		if err := revokePublication(tx, events, scope, id); err != nil {
			return a, err
		}
	}
	a = domain.Attempt{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskID: id, TaskRevision: t.Revision,
		AssignmentID: t.Assignment.ID, ActorID: domain.LocalUser, State: domain.RunStarting, CreatedAt: now(), UpdatedAt: now()}
	if err := tx.SaveAttempt(a); err != nil {
		return a, err
	}
	if retry.ID != "" {
		if err := tx.RetryExecutorSwitch(retry, t.ActiveAttemptID, a); err != nil {
			return a, err
		}
	}
	prior := t.ActiveAttemptID
	t.ActiveAttemptID = a.ID
	if err := tx.SaveTask(t.Task); err != nil {
		return a, err
	}
	if retry.ID != "" {
		emit(events, domain.EventTask, scope, id)
		return a, nil
	}
	message, err := recordTaskMessage(tx, events, scope, t.ID, domain.LocalUser, domain.SourcePolicy, "开始执行任务："+t.Title)
	if err != nil {
		return a, err
	}
	if prior != "" {
		if err := recordWorktreeSyncRetry(tx, t, prior, a, message.ID); err != nil {
			return a, err
		}
	}
	if _, err := enqueue(tx, events, message, t.Assignment.MemberID, domain.Wakeup{Reason: "start_attempt", TaskID: id,
		AssignmentID: t.Assignment.ID, AttemptID: a.ID}); err != nil {
		return a, err
	}
	emit(events, domain.EventTask, scope, id)
	return a, nil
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

func cancelUnclaimedAttempt(tx domain.Transaction, events *[]domain.Event, a *domain.Attempt, at time.Time) (domain.Scope, error) {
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
		if err := suppressWake(tx, events, pending); err != nil {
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
		if a.TaskID != "" {
			if err := revokePublication(tx, events, domain.Scope{ProjectID: a.ProjectID, ChannelID: a.ChannelID}, a.TaskID); err != nil {
				return a, err
			}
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
			scope, err := cancelUnclaimedAttempt(tx, events, &a, at)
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

type processDriver struct {
	node       *executionNode
	providerID string
}

func (d processDriver) inspect(ctx context.Context, process domain.ProcessIdentity) (domain.ProcessState, error) {
	return d.node.Transport.Inspect(ctx, d.providerID, process)
}

func (s *Service) resolveTurnDriver(r domain.Reader, turn domain.Turn) (processDriver, error) {
	node, err := s.projectExecutionNode(r, turn.ProjectID)
	if err != nil {
		return processDriver{}, domain.Problem{Code: domain.PreconditionFailed, Message: "原执行节点不可用，无法核验进程和写入证据"}
	}
	route, err := r.TurnRoute(turn.ID)
	if errors.Is(err, domain.NotFound) || err == nil && route.ProviderID == "" {
		return processDriver{}, domain.Problem{Code: domain.PreconditionFailed, Message: "缺少原执行路由，无法核验服务商进程"}
	}
	if err != nil {
		return processDriver{}, err
	}
	return processDriver{node: node, providerID: route.ProviderID}, nil
}

func (s *Service) signalCancellation(ctx context.Context, turns []domain.Turn) error {
	if len(turns) == 0 {
		return nil
	}
	var signalErr error
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	for _, turn := range turns {
		s.publishTurnState(signalCtx, turn, domain.RunCancelRequested)
		if stop, ok := s.setupCancels.Load(turn.ClaimToken); ok {
			stop.(context.CancelFunc)()
		}
		if turn.Process.PID > 1 {
			driver, err := view(signalCtx, s, func(r domain.Reader) (processDriver, error) {
				return s.resolveTurnDriver(r, turn)
			})
			if err == nil {
				err = driver.node.Transport.Cancel(signalCtx, driver.providerID, turn.Process, turn.ClaimToken)
			}
			signalErr = errors.Join(signalErr, err)
		}
	}
	return signalErr
}

type reconciliation struct {
	turn   domain.Turn
	driver processDriver
	native *domain.NativeWorkerRecord
	volume *domain.WorktreeVolumeRecord
	view   *projectViewRecovery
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
		if !reconcilableAttempt(t, in.Process, snapshot.volume) {
			return snapshot, nil
		}
		if err := requireRecoverableExecution(r, t.Scope, t.ID); err != nil {
			return snapshot, err
		}
		snapshot.driver, err = s.resolveTurnDriver(r, t)
		if err != nil {
			return snapshot, err
		}
		worker, err := r.NativeWorkerRecord(t.Scope, t.ID)
		if err == nil {
			snapshot.native = &worker
		} else if !errors.Is(err, domain.NotFound) {
			return snapshot, err
		}
		snapshot.view, err = readProjectViewRecovery(r, t)
		if err != nil {
			return snapshot, err
		}
		if snapshot.native != nil && snapshot.volume != nil || snapshot.view != nil && (snapshot.native != nil || snapshot.volume != nil) {
			return snapshot, domain.PreconditionFailed
		}
		return snapshot, nil
	})
	if err != nil {
		return out, err
	}
	var probeErr error
	var nativeReview *domain.NativeReconcileReview
	var fencedVolume domain.WorktreeVolumeRecord
	if reconcilableAttempt(snapshot.turn, in.Process, snapshot.volume) {
		if snapshot.volume != nil {
			fencedVolume, nativeReview, probeErr = s.inspectVolumeReconciliation(ctx, id, snapshot.turn, *snapshot.volume)
		} else if snapshot.native != nil {
			nativeReview, probeErr = s.inspectNativeReconciliation(ctx, snapshot.driver, snapshot.turn, *snapshot.native)
		} else {
			state, err := snapshot.driver.inspect(ctx, in.Process)
			if err != nil {
				probeErr = err
			} else if state != domain.ProcessAbsent {
				probeErr = domain.PreconditionFailed
			} else if snapshot.view != nil {
				nativeReview, probeErr = s.inspectProjectReconciliation(ctx, *snapshot.view)
			}
		}
	}
	const reason = "已核对执行记录"
	result, err := mutate(ctx, s, "reconcile_attempt:"+string(id), domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ReconcileResult, error) {
		a, t, err := execution(tx, project, id)
		if err != nil {
			return out, err
		}
		if !reconcilableAttempt(t, in.Process, snapshot.volume) || snapshot.turn.State != t.State || snapshot.turn.ClaimToken != t.ClaimToken ||
			!snapshot.turn.UpdatedAt.Equal(t.UpdatedAt) {
			return out, domain.PreconditionFailed
		}
		if probeErr != nil {
			return out, probeErr
		}
		if snapshot.view != nil {
			current, err := readProjectViewRecovery(tx, t)
			if err != nil {
				return out, err
			}
			if current == nil || *current != *snapshot.view {
				return out, domain.PreconditionFailed
			}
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
		if err := requireRecoverableExecution(tx, t.Scope, t.ID); err != nil {
			return out, err
		}
		if snapshot.volume != nil {
			completion := volumeCompletion{before: snapshot.volume, after: fencedVolume, sealed: true}
			if err := saveVolumeCompletion(tx, t, id, completion); err != nil {
				return out, err
			}
		}
		if nativeReview != nil {
			if in.Mode != domain.ReconcileConfirmedWrite || in.NativeRevision != nativeReview.Revision {
				return out, domain.Problem{Code: domain.PreconditionRequired, NativeReview: nativeReview, Message: "请核对原生执行期间的目录变更并再次确认"}
			}
		} else if in.Mode != domain.ReconcileNoWriteOps || in.NativeRevision != "" {
			return out, domain.Invalid
		}
		at := now()
		payload, err := json.Marshal(struct {
			Process domain.ProcessIdentity        `json:"process"`
			Mode    domain.ReconcileMode          `json:"mode"`
			Native  *domain.NativeReconcileReview `json:"native_review,omitempty"`
		}{in.Process, in.Mode, nativeReview})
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
		if err := settleReconciledRun(tx, events, t); err != nil {
			return out, err
		}
		a.State, a.UpdatedAt = t.State, at
		return domain.ReconcileResult{Attempt: a, Mode: in.Mode, AuditID: audit.ID}, nil
	})
	if err == nil {
		s.events.FinishLiveActivity(first.ID, result.Attempt.State, reason)
	}
	return result, err
}

func settleReconciledRun(tx domain.Transaction, events *[]domain.Event, t domain.Turn) error {
	if err := tx.UpdateTurn(t, t.ClaimToken); err != nil {
		return err
	}
	if err := updateAttempt(tx, t); err != nil {
		return err
	}
	if err := settleRunBatch(tx, events, t, domain.WakeupSettled); err != nil {
		return err
	}
	wake, err := tx.Wakeup(t.WakeupID)
	if err != nil {
		return err
	}
	if err := settleDelegationBatches(tx, events, t, wake, t.State); err != nil {
		return err
	}
	if err := tx.ReleaseClaims(t.ID); err != nil {
		return err
	}
	if err := settleExecutorSwitch(tx, events, t, wake); err != nil {
		return err
	}
	if err := completeTaskIfReady(tx, events, t.Scope, t.TaskID); err != nil {
		return err
	}
	emit(events, domain.EventTurn, t.Scope, t.ID)
	return nil
}

func reconcilable(t domain.Turn, process domain.ProcessIdentity) bool {
	return t.ID != "" && (t.State == domain.RunUnknown || t.State == domain.RunCancelRequested) && t.Process == process &&
		process.PID > 1 && process.PGID > 1 && process.StartedAt != "" && process.BootID != ""
}

const retiredExecutionReason = "原执行方式已停用，无法确认进程退出"

func requireRecoverableExecution(r domain.Reader, scope domain.Scope, id domain.ID) error {
	retired, err := r.HasRetiredExecution(scope, id)
	if err != nil {
		return err
	}
	if retired {
		return domain.Problem{Code: domain.PreconditionFailed, Message: retiredExecutionReason}
	}
	return nil
}

func reconcilableAttempt(t domain.Turn, process domain.ProcessIdentity, volume *domain.WorktreeVolumeRecord) bool {
	return reconcilable(t, process) || volume != nil && t.Process == process && unlaunchedVolumeAttempt(t, *volume)
}
