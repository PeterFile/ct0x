package platform

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
	"agentworkspace/internal/workspacefs"
)

type run struct {
	turn             domain.Turn
	wakeup           domain.Wakeup
	member           domain.Member
	attempt          domain.Attempt
	session          domain.Session
	project          domain.Project
	node             *executionNode
	grants           []domain.WorkspaceGrant
	worktreeEligible bool
	preexisting      map[string]bool
	nativeBefore     *workspacefs.NativeSamples
}

func (s *Service) Start(ctx context.Context) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed || s.cancel != nil {
		return domain.Conflict
	}
	if _, err := s.ReprobeProviders(ctx); err != nil {
		return err
	}
	if err := s.initializeExecutionNodes(ctx); err != nil {
		return err
	}
	var recovery []domain.Turn
	var unlaunchedDarwin []domain.DarwinVerificationRecord
	if err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := tx.WithdrawNativeQuestions(now()); err != nil {
			return err
		}
		active, err := tx.ActiveTurns()
		if err != nil {
			return err
		}
		for _, t := range active {
			if t.State == domain.RunUnknown {
				recovery = append(recovery, t)
				continue
			}
			_, nativeErr := tx.NativeWorkerRecord(t.Scope, t.ID)
			if nativeErr != nil && !errors.Is(nativeErr, domain.NotFound) {
				return nativeErr
			}
			attempt, attemptErr := tx.TurnAttempt(t.ID)
			if attemptErr != nil && !errors.Is(attemptErr, domain.NotFound) {
				return attemptErr
			}
			volume, volumeErr := readWorktreeVolume(tx, t, attempt.ID)
			if volumeErr != nil {
				return volumeErr
			}
			darwin, darwinErr := tx.DarwinVerificationRecord(t.Scope, t.ID)
			if darwinErr != nil && !errors.Is(darwinErr, domain.NotFound) {
				return darwinErr
			}
			_, nodeErr := s.projectExecutionNode(tx, t.ProjectID)
			if nodeErr == nil && stoppedBeforeLaunch(t) && errors.Is(nativeErr, domain.NotFound) && volume == nil && (darwinErr != nil || darwin.Lease == nil) {
				if darwinErr == nil {
					unlaunchedDarwin = append(unlaunchedDarwin, darwin)
				}
				if err := requeueUnstartedTurn(tx, events, t); err != nil {
					return err
				}
				continue
			}
			t.State, t.Reason, t.UpdatedAt = domain.RunUnknown, "服务重启，等待执行对账", now()
			if err := tx.UpdateTurn(t, t.ClaimToken); err != nil {
				return err
			}
			if err := updateAttempt(tx, t); err != nil {
				return err
			}
			emit(events, domain.EventTurn, t.Scope, t.ID)
			recovery = append(recovery, t)
		}
		if err := recoverMessageSteers(tx, events); err != nil {
			return err
		}
		if err := recoverTerminals(tx, events); err != nil {
			return err
		}
		return tx.MarkInterruptedCompactions(now(), "服务重启时未收到压缩终态，可建立替代会话")
	}); err != nil {
		return err
	}
	for _, record := range unlaunchedDarwin {
		s.cleanupDarwinVerification(ctx, record)
	}
	for _, t := range recovery {
		s.events.PublishLiveActivity(t.Scope, t.ID, t.MemberID, domain.ProviderActivity{State: domain.RunStarting})
		s.events.FinishLiveActivity(t.ID, t.State, t.Reason)
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.runtime = ctx
	s.wg.Go(func() {
		if err := s.recoverMessageRoutes(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("普通消息路由恢复失败", "error", err)
		}
	})
	s.wg.Go(func() { s.scheduleSteers(ctx) })
	s.wg.Go(func() { s.reconcileInterruptedChats(ctx) })
	skillState := make(skillScanState)
	if err := s.scanSkillCatalog(ctx, skillState); err != nil {
		slog.Warn("技能目录读取失败", "error", err)
	}
	s.wg.Go(func() { s.refreshSkills(ctx, skillState) })
	s.wg.Go(func() { s.schedule(ctx) })
	return nil
}

func (s *Service) schedule(ctx context.Context) {
	const batch = 100
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var routeAfter, routeThrough int64
	nativePreparations := make(map[string]nativeCapabilityPreparation)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
		s.scheduleNativeCapabilityPreparations(ctx, nativePreparations)
		intents, err := view(ctx, s, func(tx domain.Reader) ([]domain.DispatchIntent, error) {
			if routeAfter == 0 {
				tail, err := tx.DispatchQueueTail()
				if err != nil {
					return nil, err
				}
				routeThrough = tail
			}
			return tx.DispatchQueue(batch, routeAfter)
		})
		if err == nil {
			for _, intent := range intents {
				routeAfter = intent.Sequence
				if routeAfter > routeThrough {
					break
				}
				if intent.Investigation != nil && intent.Investigation.Condition == domain.InvestigationUnclassified {
					s.scheduleInvestigationEvaluation(ctx, intent)
					continue
				}
				if err := s.dispatch(ctx, intent); err != nil && !errors.Is(err, domain.Unavailable) && !errors.Is(err, domain.Conflict) && ctx.Err() == nil {
					slog.Warn("频道路由失败", "message_id", intent.MessageID, "error", err)
				}
			}
			if len(intents) < batch || routeAfter >= routeThrough {
				routeAfter = 0
			}
		}
		s.scheduleWakeups(ctx, batch)
	}
}

func (s *Service) scheduleWakeups(ctx context.Context, batch int) {
	s.probeMu.Lock()
	ready := make(map[string]bool)
	for _, node := range s.nodes {
		statuses := node.statuses
		if node.ID == s.defaultNode {
			statuses = s.providers
		}
		for _, status := range statuses {
			if readyProvider(status) {
				ready[status.ID] = false
			} else if _, seen := ready[status.ID]; !seen && alternateModelCandidateFor(node.Transport, status) != nil {
				ready[status.ID] = true
			}
		}
	}
	s.probeMu.Unlock()
	providers := make([]domain.WakeupProvider, 0, len(ready))
	for id, requiresModel := range ready {
		providers = append(providers, domain.WakeupProvider{ID: id, RequiresModel: requiresModel})
	}
	if len(providers) == 0 {
		return
	}

	type sessionKey struct {
		scope        domain.Scope
		member, task domain.ID
	}
	started := make(map[sessionKey]struct{})
	var after domain.Wakeup
	for ctx.Err() == nil {
		queue, err := view(ctx, s, func(tx domain.Reader) ([]domain.Wakeup, error) {
			return tx.WakeupQueue(batch, after, providers...)
		})
		if err != nil {
			return
		}
		for _, w := range queue {
			after = w
			key := sessionKey{scope: w.Scope, member: w.MemberID, task: w.TaskID}
			if _, ok := started[key]; ok {
				continue
			}
			job, err := s.claim(ctx, w.ID)
			if errors.Is(err, domain.Unavailable) {
				return
			}
			if err != nil {
				if !errors.Is(err, domain.Conflict) && ctx.Err() == nil {
					slog.Warn("执行认领失败", "wakeup_id", w.ID, "error", err)
				}
				continue
			}
			if job.turn.ID != "" {
				started[key] = struct{}{}
				s.wg.Go(func() { s.execute(ctx, job) })
			}
		}
		if len(queue) < batch {
			return
		}
	}
}

func taskGrants(tx domain.Reader, scope domain.Scope, t domain.TaskDetails, member domain.ID) ([]domain.WorkspaceGrant, error) {
	var grants []domain.WorkspaceGrant
	if t.Mandate == nil || t.Mandate.AssigneeMemberID != member {
		return grants, nil
	}
	for _, id := range t.Mandate.GrantIDs {
		grant, err := tx.Grant(scope, id)
		if err != nil {
			return nil, err
		}
		if !usableGrant(grant, member, false) {
			return nil, domain.Forbidden
		}
		if !t.WorkspaceWrite {
			grant.GrantInput.Scope = domain.ReadOnly
		}
		grants = append(grants, grant)
	}
	return grants, nil
}

func (s *Service) claim(ctx context.Context, id domain.ID) (job run, err error) {
	s.workspaceAdmission.Lock()
	defer s.workspaceAdmission.Unlock()
	s.executionAdmission.Lock()
	defer s.executionAdmission.Unlock()
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		active, err := tx.ActiveTurns()
		if err != nil {
			return err
		}
		if err := s.checkRunCapacity(tx, len(active)); err != nil {
			return err
		}
		w, err := tx.Wakeup(id)
		if err != nil {
			return err
		}
		if w.State != domain.WakeupPending || w.NotBefore != nil && w.NotBefore.After(now()) {
			return domain.Conflict
		}
		if err := requireActiveScope(tx, w.Scope); err != nil {
			return err
		}
		project, err := tx.Project(w.ProjectID)
		if err != nil {
			return err
		}
		node, err := s.executionNode(project.NodeID)
		if err != nil {
			return domain.Conflict
		}
		for _, turn := range active {
			if turn.Scope == w.Scope && turn.MemberID == w.MemberID && turn.TaskID == w.TaskID {
				return domain.Conflict
			}
		}
		if isDiscussionWake(w.Reason) {
			allowed, err := discussionWakeAllowed(tx, w)
			if err != nil {
				return err
			}
			if !allowed {
				return suppressWake(tx, w)
			}
		}
		member, err := tx.Member(w.Scope, w.MemberID)
		if err != nil {
			return err
		}
		verifying := strings.HasPrefix(w.Reason, verifierPrefix)
		suppress := func() error {
			if verifying {
				emit(events, domain.EventTask, w.Scope, w.TaskID)
			}
			if err := suppressWake(tx, w); err != nil {
				return err
			}
			return settleSuppressedDelegation(tx, events, w)
		}
		if !verifying && (member.Status != domain.MemberActive || (member.TaskID != "" && member.TaskID != w.TaskID)) {
			return suppress()
		}
		var (
			task           domain.TaskDetails
			attempt        domain.Attempt
			pinnedVerifier bool
			delegated      *domain.WorkDelegation
			delegatedNode  domain.ExecutionNodeID
			delegatedDir   NodeRoot
		)
		if w.TaskID != "" {
			task, err = tx.Task(w.Scope, w.TaskID)
			if err != nil {
				return err
			}
			if (!verifying && task.Status != domain.TaskOpen) || task.Assignment == nil || task.Mandate == nil ||
				task.Assignment.ID != w.AssignmentID || task.Assignment.MandateID != task.Mandate.ID {
				return suppress()
			}
			p, err := taskAuthority(tx, w.Scope, task)
			if errors.Is(err, domain.PreconditionFailed) {
				return suppress()
			} else if err != nil {
				return err
			}
			switch {
			case verifying:
				work, err := verificationForWake(tx, w, task, p, member)
				if err != nil {
					if errors.Is(err, domain.NotFound) || errors.Is(err, domain.Forbidden) || errors.Is(err, domain.PreconditionFailed) {
						return suppress()
					}
					return err
				}
				pinnedVerifier = work.tree != nil
			case task.Assignment.MemberID != member.ID:
				d, err := s.delegationForLaunch(tx, w, task, p, member)
				if errors.Is(err, domain.Conflict) {
					return domain.Conflict
				} else if err != nil {
					return suppress()
				}
				if d.DirectoryWrite != nil {
					delegatedNode, delegatedDir, err = activeDelegationDirectory(tx, task, d)
					if errors.Is(err, domain.Conflict) {
						return domain.Conflict
					} else if err != nil {
						return suppress()
					}
				}
				delegated = &d
			default:
				if w.Reason == "authorized_work" && w.AttemptID == "" {
					canceled, err := tx.HasCanceledUnclaimedAttempt(w)
					if err != nil {
						return err
					}
					if canceled {
						return suppress()
					}
				}
				for _, t := range active {
					if t.TaskID != w.TaskID {
						continue
					}
					existing, err := tx.Wakeup(t.WakeupID)
					if err != nil {
						return err
					}
					if existing.TaskID == w.TaskID && !usesTaskLocalContext(existing.Reason) {
						return domain.Conflict
					}
				}
			}
			if w.AttemptID != "" {
				attempt, err = tx.Attempt(w.ProjectID, w.AttemptID)
				if err != nil {
					return err
				}
				if attempt.State != domain.RunStarting || attempt.TaskRevision != task.Revision || attempt.AssignmentID != task.Assignment.ID {
					return suppress()
				}
			}
			if !verifying {
				if err := readyDependencies(tx, events, w.Scope, task, task.Assignment.MemberID); err != nil {
					if errors.Is(err, domain.Forbidden) {
						return domain.Conflict
					}
					return err
				}
			}
			if !verifying && task.ActiveAttemptID != "" && task.ActiveAttemptID != w.AttemptID && task.Assignment.MemberID == member.ID {
				attempt, err := tx.Attempt(w.ProjectID, task.ActiveAttemptID)
				if err != nil {
					return err
				}
				if scheduler.Active(attempt.State) {
					if w.Reason == "authorized_work" && attempt.TurnID == "" {
						return suppress()
					}
					return domain.Conflict
				}
			}
		}
		status := s.nodeProviderStatus(node, member.ProviderID)
		if verifying {
			if pinnedVerifier && !supportsPinnedVerifier(node.Transport, status) {
				return suppress()
			}
			if _, err := s.verifierProviderAccount(node, status, member.Model); err != nil {
				if !readyProvider(status) {
					return domain.Conflict
				}
				return suppress()
			}
		} else if !canScheduleMemberOn(node.Transport, status, member.Model) {
			return domain.Conflict
		}
		del, err := tx.Delivery(w.Scope, w.DeliveryID)
		if err != nil {
			return err
		}
		if w.Reason == "task_input" {
			pending := false
			for q := (domain.PageQuery{Limit: 100}); ; {
				page, err := tx.WorkInputs(w.Scope, w.TaskID, q)
				if err != nil {
					return err
				}
				for _, input := range page.Items {
					if input.SourceMessageID == del.MessageID && input.Status == "pending" && input.TaskRevision == task.Revision {
						pending = true
						break
					}
				}
				if pending || page.NextCursor == "" {
					break
				}
				q.Before = page.NextCursor
			}
			if !pending {
				return suppress()
			}
		}
		trigger, err := tx.Message(w.Scope, del.MessageID)
		if errors.Is(err, domain.NotFound) {
			return suppress()
		}
		if err != nil {
			return err
		}
		batch, through, err := pendingRunBatch(tx, w, trigger)
		if err != nil {
			return err
		}
		candidates := len(batch)
		batch, err = prepareRootBudgetBatch(tx, events, batch)
		if err != nil || len(batch) == 0 {
			return err
		}
		w = batch[0]
		if w.TaskID == "" && len(batch) < candidates {
			last, err := tx.Delivery(w.Scope, batch[len(batch)-1].DeliveryID)
			if err != nil {
				return err
			}
			message, err := tx.Message(w.Scope, last.MessageID)
			if err != nil {
				return err
			}
			through = message.Sequence
		}
		var grants []domain.WorkspaceGrant
		if w.TaskID == "" || task.Assignment == nil || task.Assignment.MemberID == member.ID {
			grants, err = taskGrants(tx, w.Scope, task, member.ID)
			if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
				return suppress()
			}
			if err != nil {
				return err
			}
			if task.WorkspaceWrite && task.Assignment != nil && task.Assignment.MemberID == member.ID && len(grants) == 0 {
				return suppress()
			}
		}
		at := now()
		session, err := tx.MemberSession(w.Scope, w.MemberID, w.TaskID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if session.CompactionState == domain.CompactionRequested {
			return domain.Conflict
		}
		if session.ID == "" || (session.ProviderID != member.ProviderID && !usesTaskLocalContext(w.Reason)) {
			session = domain.Session{ID: newID(), Scope: w.Scope, MemberID: w.MemberID, TaskID: w.TaskID, ProviderID: member.ProviderID,
				Generation: session.Generation + 1, CompactionState: domain.CompactionIdle, ResumedFromID: session.ID, CreatedAt: at, UpdatedAt: at}
			if err := tx.SaveSession(session); err != nil {
				return err
			}
		}
		var process domain.ProcessIdentity
		if p, ok := node.Transport.(domain.GatedLaunchProvider); ok && p.GatesLaunch(member.ProviderID) {
			if bootID := s.nodeLaunchBootID(node); bootID != "" {
				process.BootID = gatedLaunchBootPrefix + bootID
			}
		}
		turn := domain.Turn{ID: newID(), Scope: w.Scope, SessionID: session.ID, MemberID: w.MemberID, DeliveryID: w.DeliveryID,
			TaskID: w.TaskID, ContextThrough: through, WakeupID: w.ID, ClaimToken: string(newID()) + string(newID()), State: domain.RunStarting,
			Process: process, CreatedAt: at, UpdatedAt: at}
		if err := tx.InsertTurn(turn); err != nil {
			return err
		}
		delegatedWrite := delegated != nil && delegated.DirectoryWrite != nil
		if w.TaskID != "" && (verifying || task.Assignment.MemberID == member.ID || delegatedWrite) {
			if attempt.ID == "" {
				attempt = domain.Attempt{ID: newID(), ProjectID: w.ProjectID, ChannelID: w.ChannelID, TaskID: w.TaskID,
					TaskRevision: task.Revision, AssignmentID: w.AssignmentID, ActorID: w.MemberID, State: domain.RunStarting, CreatedAt: at, UpdatedAt: at}
			}
			attempt.TurnID, w.AttemptID = turn.ID, attempt.ID
			if err := tx.SaveAttempt(attempt); err != nil {
				return err
			}
			if !verifying && !delegatedWrite {
				task.ActiveAttemptID = attempt.ID
				if err := tx.SaveTask(task.Task); err != nil {
					return err
				}
			}
		}
		var pendingWrites []domain.TurnExecutionRoot
		if delegatedWrite {
			pendingWrites = append(pendingWrites, domain.TurnExecutionRoot{
				TurnID:        turn.ID,
				NodeID:        delegatedNode,
				ResourceKey:   delegatedDir.ResourceKey,
				Scope:         w.Scope,
				AttemptID:     attempt.ID,
				MemberID:      w.MemberID,
				SourceGrantID: delegated.DirectoryWrite.GrantID,
				DelegationID:  delegated.ID,
				ResolvedRoot:  delegatedDir.Path,
				CreatedAt:     at,
			})
		} else if len(grants) > 0 && task.WorkspaceWrite {
			for _, g := range grants {
				if g.GrantInput.Scope == domain.ReadWrite {
					pendingWrites = append(pendingWrites, domain.TurnExecutionRoot{
						TurnID:        turn.ID,
						NodeID:        g.NodeID,
						ResourceKey:   g.ResourceKey,
						Scope:         w.Scope,
						AttemptID:     attempt.ID,
						MemberID:      w.MemberID,
						SourceGrantID: g.ID,
						ResolvedRoot:  g.ResolvedRoot,
						CreatedAt:     at,
					})
				}
			}
		}
		if len(pendingWrites) > 0 {
			if err := rejectOverlappingExecutionRoots(tx, pendingWrites); err != nil {
				return err
			}
			for _, root := range pendingWrites {
				if err := tx.InsertClaim(domain.ResourceClaim{Key: root.ResourceKey, Scope: w.Scope, TurnID: turn.ID, AttemptID: attempt.ID, MemberID: w.MemberID, CreatedAt: at}); err != nil {
					return err
				}
				if err := tx.InsertTurnExecutionRoot(root); err != nil {
					return err
				}
			}
		}
		batch[0] = w
		if err := claimRunBatch(tx, turn, batch); err != nil {
			return err
		}
		emit(events, domain.EventTurn, w.Scope, turn.ID)
		job = run{turn: turn, wakeup: w, member: member, attempt: attempt, session: session, project: project, grants: grants,
			node:             node,
			worktreeEligible: !verifying && !delegatedWrite && task.Kind == domain.CodingTask && task.WorkspaceWrite && task.Assignment != nil && task.Assignment.MemberID == member.ID}
		return nil
	})
	return job, err
}

func rejectOverlappingClaims(tx domain.Reader, _ []domain.Turn, writes []domain.WorkspaceGrant) error {
	if len(writes) == 0 {
		return nil
	}
	pending := make([]domain.TurnExecutionRoot, 0, len(writes))
	for _, g := range writes {
		pending = append(pending, domain.TurnExecutionRoot{
			NodeID:        g.NodeID,
			ResourceKey:   g.ResourceKey,
			SourceGrantID: g.ID,
			ResolvedRoot:  g.ResolvedRoot,
		})
	}
	return rejectOverlappingExecutionRoots(tx, pending)
}

func rejectOverlappingExecutionRoots(tx domain.Reader, pending []domain.TurnExecutionRoot) error {
	if len(pending) == 0 {
		return nil
	}
	heldRoots, err := tx.AllClaimedExecutionRoots()
	if err != nil {
		return err
	}
	for _, held := range heldRoots {
		for _, want := range pending {
			if want.NodeID == held.NodeID {
				if want.ResourceKey != "" && held.ResourceKey != "" && want.ResourceKey == held.ResourceKey {
					return domain.Conflict
				}
				if want.ResolvedRoot != "" && held.ResolvedRoot != "" &&
					(containsPath(want.ResolvedRoot, held.ResolvedRoot) || containsPath(held.ResolvedRoot, want.ResolvedRoot)) {
					return domain.Conflict
				}
				continue
			}
			if want.ResolvedRoot == "" || held.ResolvedRoot == "" {
				continue
			}
			left, err := resolveExecutionRoot(tx, want.NodeID, want.ResolvedRoot)
			if err != nil || (want.ResourceKey != "" && left.ResourceKey != want.ResourceKey) {
				return domain.PreconditionFailed
			}
			right, err := resolveExecutionRoot(tx, held.NodeID, held.ResolvedRoot)
			if err != nil || (held.ResourceKey != "" && right.ResourceKey != held.ResourceKey) {
				return domain.PreconditionFailed
			}
			if os.SameFile(left.Identity, right.Identity) ||
				containsPath(left.LocalPath, right.LocalPath) || containsPath(right.LocalPath, left.LocalPath) {
				return domain.Conflict
			}
		}
	}
	return nil
}

func suppressWake(tx domain.Transaction, w domain.Wakeup) error {
	w.State, w.UpdatedAt = domain.WakeupSuppressed, now()
	if w.AttemptID != "" {
		a, err := tx.Attempt(w.ProjectID, w.AttemptID)
		if err != nil {
			return err
		}
		if a.TurnID == "" && (a.State == domain.RunStarting || a.State == domain.RunCancelRequested) {
			target := domain.RunNotStarted
			if a.State == domain.RunCancelRequested {
				target = domain.RunAborted
			}
			a.State, a.UpdatedAt = target, w.UpdatedAt
			if err := tx.SaveAttempt(a); err != nil {
				return err
			}
		}
	}
	return tx.SaveWakeup(w)
}

func updateAttempt(tx domain.Transaction, t domain.Turn) error {
	a, err := tx.TurnAttempt(t.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	a.State, a.UpdatedAt, a.CancelRequestedAt = t.State, t.UpdatedAt, t.CancelRequestedAt
	return tx.SaveAttempt(a)
}

func (s *Service) execute(ctx context.Context, job run) {
	defer s.providerRuns.Delete(job.turn.ClaimToken)
	s.events.PublishLiveActivity(job.turn.Scope, job.turn.ID, job.member.ID, domain.ProviderActivity{AttemptID: job.attempt.ID, State: domain.RunStarting})
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	var plan preparedRun
	var err error
	var useVolume bool
	if job.wakeup.UseWorktree || job.worktreeEligible {
		useVolume = supportsWorktreeVolume(job.node.Transport, job.member.ProviderID)
		job.attempt.Worktree, err = s.prepareWorktree(ctx, job, useVolume)
		if err == nil && job.attempt.Worktree != nil {
			job.preexisting = job.sourceChanges(ctx)
		}
	}
	if err == nil {
		plan, err = s.prepareRun(ctx, job)
		if err == nil && plan.session.ID != "" {
			job.session, job.turn.SessionID = plan.session, plan.session.ID
		}
		var budget *contextpack.BudgetError
		if errors.As(err, &budget) {
			receipt.Reason = budget.Error()
		}
	}
	var privateRoot string
	if job.attempt.Worktree != nil {
		privateRoot = job.attempt.Worktree.Path
	}
	if err == nil {
		if strings.HasPrefix(job.wakeup.Reason, verifierPrefix) {
			plan.pinnedVerifier, plan.request.NativeScope, err = s.preparePinnedVerifier(ctx, job)
			if plan.pinnedVerifier != nil {
				plan.pinnedVerifier.darwin = supportsDarwinVerification(job.node.Transport, job.member.ProviderID)
				privateRoot = plan.pinnedVerifier.tree.Path
				defer func() {
					cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
					defer cancel()
					s.releasePinnedVerifier(cleanup, job.turn.ID, plan.pinnedVerifier)
				}()
			}
		} else if job.attempt.Worktree != nil && useVolume {
			err = s.prepareWorktreeVolumeLaunch(ctx, job, &plan.request)
		} else if native, ok := job.node.Transport.(domain.NativeExecutionProvider); ok && native.SupportsNativeExecution(job.member.ProviderID) {
			plan.request.NativeScope, err = s.nativeExecutionScope(ctx, job)
		}
	}
	if err == nil && plan.request.NativeScope != nil && plan.request.WorktreeVolume == nil {
		scope := *plan.request.NativeScope
		plan.request.CWD = scope.WorkingDir
		err = s.validateNativeScopeRoots(scope, privateRoot)
		if err == nil {
			if job.attempt.Worktree == nil && len(nativeInventoryRoots(scope)) > 0 {
				job.nativeBefore = &workspacefs.NativeSamples{}
			}
			plan.nativeBaseline, err = s.captureNativeBaseline(ctx, job.turn, scope, job.nativeBefore)
		}
	}
	if err == nil && plan.pinnedVerifier != nil && plan.pinnedVerifier.darwin {
		err = s.prepareDarwinVerification(ctx, job, *plan.pinnedVerifier)
		if err == nil {
			plan.request.DarwinVerification = &plan.pinnedVerifier.target
		}
	}
	if err == nil && plan.request.CWD == "" {
		plan.request.CWD = filepath.Join(s.cfg.DataDir, "execution", string(plan.request.SessionID))
		err = os.MkdirAll(plan.request.CWD, 0700)
	}
	if err == nil && plan.request.NativeScope == nil {
		if kernel, ok := job.node.Transport.(domain.OrdinaryKernelProvider); ok {
			plan.request.OrdinaryKernel = kernel.OrdinaryKernelRun(plan.request.ProviderID)
		}
	}
	if err == nil {
		if !usesTaskLocalContext(job.wakeup.Reason) && memberAllowsTool(job.member, domain.ToolProposeTaskDecision) {
			plan.request.OpenQuestion = func(ctx context.Context, question domain.NativeQuestion) (domain.NativePrompt, error) {
				return s.openNativeQuestion(ctx, job, question)
			}
		}
		receipt, err = job.node.Transport.Run(ctx, plan.request, func(e domain.ProviderEvent) error {
			if e.Activity != nil && e.Process == nil && e.AcceptedAt == nil && e.NativeWorker == nil &&
				e.WorktreeVolumeLease == nil && e.VerificationCommand == nil && e.DarwinVerification == nil {
				s.publishProviderActivity(job, e)
				return nil
			}
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := s.acceptProviderEvent(saveCtx, job, e, plan); err != nil {
				return err
			}
			s.bindProviderRun(job, e, plan.request.OrdinaryKernel)
			s.publishProviderActivity(job, e)
			if e.Process != nil {
				t, err := view(saveCtx, s, func(r domain.Reader) (domain.Turn, error) { return r.Turn(job.turn.ID) })
				if err != nil {
					return err
				}
				if t.State == domain.RunCancelRequested {
					_ = job.node.Transport.Cancel(saveCtx, t.Process, t.ClaimToken)
				}
			}
			return nil
		})
	}
	if err != nil && receipt.Reason == "" {
		var problem domain.Problem
		if errors.As(err, &problem) && problem.Message != "" {
			receipt.Reason = problem.Message
		} else {
			receipt.Reason = "执行未完成，查看运行状态或对账"
		}
	}
	finalizeTimeout := 10 * time.Second
	if useVolume {
		finalizeTimeout = 2*time.Minute + 90*time.Second
	} else if (plan.request.NativeScope != nil && job.attempt.Worktree != nil || job.attempt.Worktree == nil && len(job.grants) > 0) && receipt.State == domain.RunSucceeded {
		finalizeTimeout += 90 * time.Second
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
	defer cancel()
	if err := s.finishRun(saveCtx, job, receipt, plan); err != nil {
		slog.Error("执行回执落盘失败", "turn_id", job.turn.ID, "error", err)
		frozen := domain.ExecutionReceipt{State: domain.RunUnknown, Process: receipt.Process, Reason: "执行回执落盘失败，等待对账"}
		if freezeErr := s.finishRun(saveCtx, job, frozen, plan); freezeErr != nil {
			slog.Error("执行冻结落盘失败", "turn_id", job.turn.ID, "error", freezeErr)
			s.events.FinishLiveActivity(job.turn.ID, "", "")
		}
	}
}

func (s *Service) publishProviderActivity(job run, event domain.ProviderEvent) {
	if event.Activity == nil && event.AcceptedAt == nil {
		return
	}
	var update domain.ProviderActivity
	if event.Activity != nil {
		update = *event.Activity
	}
	if usesTaskLocalContext(job.wakeup.Reason) {
		update.Text = ""
		update.ReplaceText = false
		if update.Tool != nil {
			tool := *update.Tool
			tool.LiveToolDetails = domain.LiveToolDetails{}
			update.Tool = &tool
		}
	}
	update.AttemptID, update.State = job.attempt.ID, ""
	if event.AcceptedAt != nil {
		update.State = domain.RunRunning
	}
	update.Steerable = s.runCanSteer(job)
	s.events.PublishLiveActivity(job.turn.Scope, job.turn.ID, job.member.ID, update)
}

func liveRunReason(turn domain.Turn, wakeupReason, token string) string {
	var fallback string
	switch turn.State {
	case domain.RunUnknown:
		fallback = "执行结果待核对，请查看运行日志。"
	case domain.RunNotStarted:
		fallback = "提供方未能启动，请查看运行日志。"
	case domain.RunFailed:
		fallback = "提供方报告执行失败，请查看运行日志。"
	case domain.RunTruncated:
		fallback = "提供方未完成本轮回复，请查看运行日志。"
	default:
		return ""
	}
	reason := turn.Reason
	if usesTaskLocalContext(wakeupReason) || reason == "" || strings.ContainsAny(reason, "/\\\r\n\x00") ||
		(token != "" && strings.Contains(reason, token)) {
		return fallback
	}
	return reason
}

func (s *Service) prepareWorktree(ctx context.Context, job run, useVolume bool) (*domain.Worktree, error) {
	if job.attempt.ID == "" {
		return nil, domain.Forbidden
	}
	source := job.worktreeSourceGrant()
	if source.ID == "" {
		if !job.wakeup.UseWorktree {
			return nil, nil
		}
		return nil, domain.Forbidden
	}
	resolved, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		return nil, err
	}
	base := job.wakeup.BaseCommit
	if base == "" {
		var err error
		base, err = workspacefs.ResolveWorktreeBase(ctx, resolved.LocalPath)
		if errors.Is(err, workspacefs.ErrWorktreeUnavailable) && !job.wakeup.UseWorktree {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	if useVolume {
		if !stoppedBeforeLaunch(job.turn) {
			return nil, domain.PreconditionFailed
		}
		return s.prepareVolumeWorktree(ctx, job, source, base)
	}
	dir := filepath.Join(s.cfg.DataDir, "worktrees")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := s.pinWorktreeBase(ctx, job, source, base, filepath.Join(dir, string(job.attempt.ID))); err != nil {
		return nil, err
	}
	tree, err := s.createAuthorizedWorktree(ctx, job, source, dir, base)
	if err != nil {
		return nil, worktreeReviewError(err)
	}
	if _, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey); err != nil {
		return nil, err
	}
	path, key, _, err := workspacefs.ResolveRoot(tree.Path)
	if err != nil {
		return nil, err
	}
	tree.Path = path
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		a, err := tx.Attempt(job.turn.ProjectID, job.attempt.ID)
		if err != nil {
			return err
		}
		a.Worktree, a.UpdatedAt = &tree, now()
		if err := tx.SaveAttempt(a); err != nil {
			return err
		}
		if err := tx.MoveStartingClaim(domain.ResourceClaim{Key: key, Scope: job.turn.Scope, TurnID: job.turn.ID,
			AttemptID: a.ID, MemberID: job.member.ID}, source.ResourceKey); err != nil {
			return err
		}
		if key == source.ResourceKey {
			return nil
		}
		return tx.InsertTurnExecutionRoot(domain.TurnExecutionRoot{
			TurnID:        job.turn.ID,
			NodeID:        job.project.NodeID,
			ResourceKey:   key,
			Scope:         job.turn.Scope,
			AttemptID:     a.ID,
			MemberID:      job.member.ID,
			SourceGrantID: source.ID,
			ResolvedRoot:  path,
			CreatedAt:     now(),
		})
	})
	if err != nil {
		return nil, err
	}
	return &tree, nil
}

func (s *Service) pinWorktreeBase(ctx context.Context, job run, source domain.WorkspaceGrant, base, path string) error {
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if err := verifyWorktreeLaunch(tx, job, source); err != nil {
			return err
		}
		w, err := tx.Wakeup(job.wakeup.ID)
		if err != nil {
			return err
		}
		w.UseWorktree, w.BaseCommit, w.UpdatedAt = true, base, now()
		if err := tx.SaveWakeup(w); err != nil {
			return err
		}
		a, err := tx.Attempt(job.turn.ProjectID, job.attempt.ID)
		if err != nil {
			return err
		}
		a.Worktree = &domain.Worktree{Path: path, BaseCommit: base, State: domain.WorktreeActive}
		a.UpdatedAt = w.UpdatedAt
		return tx.SaveAttempt(a)
	})
}

func verifyWorktreeLaunch(r domain.Reader, job run, source domain.WorkspaceGrant) error {
	turn, err := r.Turn(job.turn.ID)
	if err != nil {
		return err
	}
	if turn.State != domain.RunStarting || turn.ClaimToken != job.turn.ClaimToken {
		return domain.PreconditionFailed
	}
	task, err := r.Task(turn.Scope, job.attempt.TaskID)
	if err != nil {
		return err
	}
	if task.Mandate == nil || task.Revision != job.attempt.TaskRevision || task.Mandate.AssigneeMemberID != job.member.ID {
		return domain.Forbidden
	}
	if _, err := taskAuthority(r, turn.Scope, task); err != nil {
		return err
	}
	grant, err := r.Grant(turn.Scope, source.ID)
	if err != nil {
		return err
	}
	if grant.ResourceKey != source.ResourceKey || !usableGrant(grant, job.member.ID, true) {
		return domain.Forbidden
	}
	return nil
}

func (s *Service) createAuthorizedWorktree(ctx context.Context, job run, source domain.WorkspaceGrant, dir, base string) (domain.Worktree, error) {
	s.commit.Lock()
	defer s.commit.Unlock()
	if err := s.read(ctx, func(r domain.Reader) error { return verifyWorktreeLaunch(r, job, source) }); err != nil {
		return domain.Worktree{}, err
	}
	resolved, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		return domain.Worktree{}, err
	}
	return workspacefs.CreateWorktree(ctx, resolved.LocalPath, dir, job.attempt.ID, base)
}

func (s *Service) acceptProviderEvent(ctx context.Context, job run, e domain.ProviderEvent, plan preparedRun) error {
	if plan.request.OrdinaryKernel && e.Process != nil {
		if err := s.checkOrdinaryProcess(ctx, job, e); err != nil {
			return err
		}
	}
	if e.WorktreeVolumeLease != nil {
		if plan.request.WorktreeVolume == nil {
			return domain.PreconditionFailed
		}
		boot, gated := strings.CutPrefix(job.turn.Process.BootID, gatedLaunchBootPrefix)
		lease := *e.WorktreeVolumeLease
		if !gated || !validVolumeLease(lease, boot) || lease.Generation != plan.request.WorktreeVolume.Generation ||
			plan.request.NativeScope == nil || lease.ScopeHash != plan.request.NativeScope.Fingerprint() {
			return domain.PreconditionFailed
		}
		if err := checkVolumeProcesses(ctx, job.node.Transport, lease, domain.ProcessMatching); err != nil {
			return err
		}
		if err := s.observeWorktreeVolumeLease(ctx, job, e, lease); err != nil {
			return err
		}
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		t, err := tx.Turn(job.turn.ID)
		if err != nil {
			return err
		}
		if t.ClaimToken != job.turn.ClaimToken || t.SessionID != job.session.ID || (t.State != domain.RunStarting && t.State != domain.RunRunning && t.State != domain.RunCancelRequested) {
			return domain.PreconditionFailed
		}
		if e.Process != nil && t.Process != *e.Process && t.AcceptedAt == nil {
			if err := checkRunAuthorization(tx, job); err != nil {
				return err
			}
		}
		if err := acceptVolumeProviderEvent(tx, job, t, plan.request, e); err != nil {
			return err
		}
		if e.DarwinVerification != nil {
			if plan.request.DarwinVerification == nil || plan.pinnedVerifier == nil {
				return domain.PreconditionFailed
			}
			if err := armDarwinVerification(tx, job, t, *plan.pinnedVerifier, *e.DarwinVerification); err != nil {
				return err
			}
		}
		if e.NativeWorker != nil {
			if plan.request.WorktreeVolume != nil || plan.request.DarwinVerification != nil {
				return domain.PreconditionFailed
			}
			if err := armNativeWorker(tx, job, plan.request.NativeScope, *e.NativeWorker, plan.nativeBaseline, plan.pinnedVerifier); err != nil {
				return err
			}
		}
		if e.VerificationCommand != nil {
			return recordNativeVerificationCommand(tx, job, plan.pinnedVerifier, *e.VerificationCommand)
		}
		if e.Process != nil {
			if plan.request.OrdinaryKernel && t.Process != *e.Process && !stoppedBeforeLaunch(t) {
				return domain.PreconditionFailed
			}
			t.Process = *e.Process
		}
		if e.AcceptedAt != nil {
			if plan.request.DarwinVerification != nil {
				record, err := tx.DarwinVerificationRecord(t.Scope, t.ID)
				if err != nil {
					return err
				}
				if record.Lease == nil || record.Lease.Control != t.Process {
					return domain.PreconditionFailed
				}
			}
			if t.State != domain.RunCancelRequested {
				t.State = domain.RunRunning
			}
			if err := recordAcceptedInput(tx, events, &t, job, plan, e.NativeSessionID, *e.AcceptedAt); err != nil {
				return err
			}
		}
		t.UpdatedAt = now()
		if err := tx.UpdateTurn(t, job.turn.ClaimToken); err != nil {
			return err
		}
		if err := updateAttempt(tx, t); err != nil {
			return err
		}
		emit(events, domain.EventTurn, t.Scope, t.ID)
		return nil
	})
}

func checkRunAuthorization(r domain.Reader, job run) error {
	if !usesTaskLocalContext(job.wakeup.Reason) {
		if err := runtimeMemberCurrent(r, job); err != nil {
			return err
		}
		if job.attempt.ID != "" {
			task, err := r.Task(job.turn.Scope, job.attempt.TaskID)
			if err != nil {
				return err
			}
			if task.Assignment == nil || task.Assignment.ID != job.attempt.AssignmentID || task.Revision != job.attempt.TaskRevision {
				return domain.PreconditionFailed
			}
			if _, err := taskAuthority(r, job.turn.Scope, task); err != nil {
				return err
			}
		}
	}
	if isDiscussionWake(job.wakeup.Reason) {
		return checkDiscussionWake(r, job.wakeup)
	}
	return nil
}

func recordAcceptedInput(tx domain.Transaction, events *[]domain.Event, turn *domain.Turn, job run, plan preparedRun, native string, at time.Time) error {
	if turn.AcceptedAt != nil {
		return nil
	}
	turn.AcceptedAt = &at
	if err := acceptRunBatch(tx, events, *turn, at); err != nil {
		return err
	}
	if err := recordDeliveredContext(tx, *turn, native, plan.delivered); err != nil {
		return err
	}
	if plan.revision == "" || turn.CancelRequestedAt != nil {
		return nil
	}
	if err := checkRunAuthorization(tx, job); err != nil {
		if errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
			return nil
		}
		return err
	}
	grants, err := artifactGrantRevisionPrefix(tx, turn.Scope, turn.MemberID)
	if err != nil || !strings.HasPrefix(plan.revision, grants) {
		return err
	}
	return saveContextProgress(tx, *turn, native, plan.sequence, plan.revision, job.session)
}

func saveContextProgress(tx domain.Transaction, t domain.Turn, native string, sequence int64, revision string, expected domain.Session) error {
	if revision == "" {
		return nil
	}
	session, err := tx.Session(t.Scope, t.SessionID)
	if err != nil {
		return err
	}
	if session.ArchivedAt != nil || session.Generation != expected.Generation || session.ContextRevision != expected.ContextRevision {
		return nil
	}
	session.NativeSessionID, session.ContextRevision = native, revision
	session.DeliveredThroughSequence = max(session.DeliveredThroughSequence, sequence)
	session.UpdatedAt = now()
	return tx.SaveSession(session)
}

func (s *Service) finishRun(ctx context.Context, job run, receipt domain.ExecutionReceipt, plan preparedRun) error {
	release := s.guardFiles("turn:" + string(job.turn.ID))
	defer release()
	var seal domain.WorktreeSeal
	var changes domain.RunChanges
	var authorTree domain.NativeVerificationTree
	volume, err := s.completeVolumeWorktree(ctx, job, receipt)
	if err != nil {
		return err
	}
	if plan.request.WorktreeVolume != nil && volume.before == nil {
		return domain.PreconditionFailed
	}
	workerDrained := volume.before == nil && (plan.request.NativeScope == nil || receipt.NativeWorker != nil && receipt.NativeWorker.Drained)
	if receipt.State == domain.RunSucceeded && job.attempt.Worktree != nil {
		switch {
		case volume.sealed:
			seal = volume.seal
			authorTree, err = s.captureDarwinAuthorVerificationTree(ctx, job, receipt, volume)
			if err != nil {
				slog.Error("macOS 固定代码快照保存失败", "attempt_id", job.attempt.ID, "error", err)
			}
		case workerDrained:
			if plan.request.NativeScope != nil {
				authorTree, err = s.captureAuthorVerificationTree(ctx, job, receipt, plan.request.NativeScope)
				if err != nil {
					slog.Error("固定代码快照保存失败", "attempt_id", job.attempt.ID, "error", err)
				}
			}
			seal = authorTree.Seal
		}
		if volume.sealed && seal.Revision != "" || workerDrained {
			seal, changes = s.captureWorktreeChanges(ctx, job, seal, volume)
		}
	} else if receipt.State == domain.RunSucceeded && job.attempt.Worktree == nil && workerDrained {
		authorTree, err = s.captureNonWorktreeVerificationTree(ctx, job, receipt, plan.request.NativeScope)
		if err != nil {
			slog.Error("非工作树固定代码快照保存失败", "attempt_id", job.attempt.ID, "error", err)
		}
	}
	var nativeGrants []domain.ID
	if job.nativeBefore != nil && workerDrained && receipt.NativeWorker != nil && receipt.State != domain.RunNotStarted && scheduler.ProvenTerminal(receipt.State) {
		changes, nativeGrants = s.captureNativeChanges(ctx, job, receipt, plan)
	}
	var ordinary ordinaryKernelExit
	if plan.request.OrdinaryKernel {
		ordinary, err = s.observeOrdinaryExit(ctx, job)
		if err != nil {
			return err
		}
	}
	var end *time.Time
	if scheduler.ProvenTerminal(receipt.State) {
		end = receipt.FinishedAt
	}
	activity := s.events.ActivityReceipt(job.turn.Scope, job.turn.ID, job.member.ID, job.attempt.ID, end)
	receipt.Tools, receipt.ToolsCropped = activity.Tools, activity.ToolsCropped
	receipt.Phases, receipt.PhasesCropped = activity.Phases, activity.PhasesCropped
	var finalState domain.RunState
	var finalReason string
	var compact *sessionCompaction
	s.executionAdmission.Lock()
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		t, err := tx.Turn(job.turn.ID)
		if err != nil {
			return err
		}
		if t.ClaimToken != job.turn.ClaimToken || t.SessionID != job.session.ID || t.State == domain.RunUnknown || !scheduler.Active(t.State) {
			return domain.PreconditionFailed
		}
		if !plan.request.OrdinaryKernel && volume.before == nil && plan.request.DarwinVerification == nil && receipt.Process != (domain.ProcessIdentity{}) {
			if t.Process.PID != 0 && t.Process != receipt.Process {
				receipt.State, receipt.Reason = domain.RunUnknown, "进程回执与原执行不符，等待核对"
			} else {
				t.Process = receipt.Process
			}
		}
		t.UpdatedAt, t.Reason = now(), receipt.Reason
		ops, err := tx.Operations(t.ID)
		if err != nil {
			return err
		}
		if receipt.Provider != nil && receipt.Provider.Trust == domain.OSKernelSandbox {
			evidence := *receipt.Provider
			evidence.Trust = domain.TrustedLocal
			receipt.Provider = &evidence
		}
		var workerTerminal bool
		if plan.request.OrdinaryKernel {
			workerTerminal = s.settleOrdinaryExit(job, t, ordinary, &receipt)
		} else if volume.before != nil {
			if err := saveVolumeCompletion(tx, t, job.attempt.ID, volume); err != nil {
				return err
			}
			workerTerminal = volume.sealed
			if !workerTerminal {
				receipt.Reason = volume.reason
			}
			if workerTerminal && volume.after.Lease != nil && receipt.Provider != nil {
				receipt.Provider.Trust = domain.OSKernelSandbox
			}
		} else if plan.request.DarwinVerification != nil {
			record, err := tx.DarwinVerificationRecord(t.Scope, t.ID)
			if err != nil {
				return err
			}
			workerTerminal = record.Target == *plan.request.DarwinVerification && darwinVerificationTerminal(record, t, &receipt)
			if !workerTerminal {
				receipt.Reason = "macOS 独立验证未确认全部进程退出，保留运行目录等待对账"
			} else if record.Lease != nil && receipt.Provider != nil {
				receipt.Provider.Trust = domain.OSKernelSandbox
			}
		} else {
			workerTerminal, err = nativeTerminal(tx, t, plan.request.NativeScope, &receipt)
			if err != nil {
				return err
			}
		}
		t.Reason = receipt.Reason
		terminal := workerTerminal && scheduler.ProvenTerminal(receipt.State)
		for _, op := range ops {
			if scheduler.PendingWrite(op.Outcome) {
				terminal = false
				break
			}
		}
		if !terminal {
			t.State = domain.RunUnknown
			if scheduler.ProvenTerminal(receipt.State) || receipt.AcceptedAt != nil || receipt.Usage != nil || receipt.FirstCallUsage != nil || len(receipt.Tools) > 0 || len(receipt.Phases) > 0 {
				t.Receipt = &receipt
			}
			if t.Reason == "" {
				t.Reason = "执行或文件写入终态未确认，等待对账"
			}
		} else {
			t.State, t.Receipt = receipt.State, &receipt
			if receipt.AcceptedAt != nil {
				if err := recordAcceptedInput(tx, events, &t, job, plan, receipt.NativeSessionID, *receipt.AcceptedAt); err != nil {
					return err
				}
			}
			if receipt.Text != "" && receipt.State == domain.RunSucceeded && !usesTaskLocalContext(job.wakeup.Reason) {
				current := true
				if job.attempt.ID != "" {
					task, err := tx.Task(t.Scope, job.attempt.TaskID)
					if err != nil {
						return err
					}
					current = task.Revision == job.attempt.TaskRevision && task.Assignment != nil &&
						task.Assignment.ID == job.attempt.AssignmentID && task.Status != domain.TaskCancelled &&
						task.Status != domain.TaskHandoverPending
				}
				var replyTo domain.ID
				discussing := isDiscussionWake(job.wakeup.Reason)
				if current && discussing {
					member, err := tx.Member(t.Scope, t.MemberID)
					if err != nil && !errors.Is(err, domain.NotFound) {
						return err
					}
					current = member.Status == domain.MemberActive && member.TaskID == ""
					if current {
						branch, err := tx.DiscussionBranch(t.Scope, t.DeliveryID, t.MemberID)
						if err != nil && !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.PreconditionFailed) {
							return err
						}
						current = err == nil
						if current {
							current, err = discussionTaskCurrent(tx, branch.Discussion)
							if branch.TaskTurnID == "" {
								replyTo = branch.TriggerMessageID
							}
							if err != nil {
								return err
							}
						}
					}
				}
				if current {
					message, err := recordReply(tx, events, t.Scope, t.MemberID, receipt.Text, replyTo)
					if err != nil {
						return err
					}
					t.ReplyMessageID = message.ID
					if discussing {
						sent := domain.MessageResult{Message: message}
						err := s.routeDiscussionTurn(tx, events, t, &sent, nil)
						if err != nil && !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Invalid) &&
							!errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.Forbidden) {
							return err
						}
					}
				}
			}
		}
		if terminal && receipt.State == domain.RunSucceeded && volume.sealed && seal.Revision != "" {
			if err := finishWorktreeVolumeSubmission(tx, events, job, t, volume.after, seal); err != nil {
				return err
			}
		}
		if err := tx.UpdateTurn(t, job.turn.ClaimToken); err != nil {
			return err
		}
		retry := terminal && receipt.State == domain.RunNotStarted && t.AcceptedAt == nil && t.CancelRequestedAt == nil &&
			len(ops) == 0 && job.attempt.Worktree == nil && plan.request.NativeScope == nil && job.wakeup.RetryCount < 3 &&
			receipt.Provider != nil && (receipt.Provider.Outcome == domain.ModelNetworkFailure || receipt.Provider.Outcome == domain.ModelRateLimited)
		if retry {
			delay := time.Second * (1 << job.wakeup.RetryCount)
			jitter := rand.N(delay / 4)
			next := t.UpdatedAt.Add(delay + jitter)
			if err := requeueRunBatch(tx, t, domain.WakeupPending, &next); err != nil {
				return err
			}
		} else if err := updateAttempt(tx, t); err != nil {
			return err
		}
		if terminal {
			if len(nativeGrants) > 0 && len(changes.Files) > 0 && nativeChangesAuthorized(tx, job, *plan.request.NativeScope) {
				changes.ReplyMessageID, changes.CreatedAt = t.ReplyMessageID, t.UpdatedAt
				if err := tx.InsertRunChanges(changes, nativeGrants[0], nativeGrants[1:]...); err != nil {
					return err
				}
			}
			if receipt.State == domain.RunSucceeded {
				if job.attempt.Worktree != nil && seal.Revision != "" {
					if err := insertWorktreeSeal(tx, t, job.attempt.ID, seal); err != nil {
						return err
					}
					if len(changes.Files) > 0 {
						changes.ReplyMessageID, changes.CreatedAt = t.ReplyMessageID, t.UpdatedAt
						if err := tx.InsertRunChanges(changes, job.worktreeSourceGrant().ID); err != nil {
							return err
						}
					}
				}
				if authorTree.Pack.SHA256 != "" {
					if err := writeTerminalNativeVerificationTree(tx, t.Scope, authorTree); err != nil {
						return err
					}
				}
			}
			if !retry {
				if err := settleRunBatch(tx, t, domain.WakeupSettled); err != nil {
					return err
				}
				if err := settleDelegationBatches(tx, events, t, job.wakeup, t.State); err != nil {
					return err
				}
			}
			if err := tx.ReleaseClaims(t.ID); err != nil {
				return err
			}
			compact, err = s.automaticCompaction(tx, events, job, t, receipt, plan)
			if err != nil {
				return err
			}
		}
		emit(events, domain.EventTurn, t.Scope, t.ID)
		finalState = t.State
		finalReason = liveRunReason(t, job.wakeup.Reason, plan.request.MCPToken)
		return s.observeProviderRun(tx, events, job, t.State, receipt, plan.request.NativeSessionID)
	})
	if err == nil && compact != nil {
		s.activeCompactions++
	}
	s.executionAdmission.Unlock()
	if err == nil {
		s.events.FinishLiveActivity(job.turn.ID, finalState, finalReason)
		if compact != nil {
			s.startCompaction(*compact)
		}
	}
	return err
}
