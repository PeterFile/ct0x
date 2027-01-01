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
	executor         *domain.TaskExecutorSwitch
	configured       *domain.Member
	subareaID        domain.ID
	turn             domain.Turn
	wakeup           domain.Wakeup
	member           domain.Member
	route            domain.ExecutionRoute
	attempt          domain.Attempt
	session          domain.Session
	project          domain.Project
	node             *executionNode
	sources          []domain.ProjectRoot
	worktreeEligible bool
	useVolume        bool
	worktreeRun
	repositories   []worktreeRun
	pausedWorktree domain.ID
	nativeBefore   *workspacefs.NativeSamples
	projectBefore  *workspacefs.ProjectSnapshot
	taskBefore     *workspacefs.ProjectSnapshot
	artifacts      *artifactCapture
	gitCommon      *gitDirectory
	view           projectRunView
	liveChanges    *liveWorkspaceChanges
	budgetError    error
	nativeConflict bool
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
	if err := s.registerBundledSkills(ctx); err != nil {
		slog.Warn("加载内置技能失败", "error", err)
	}
	if err := s.recoverDirect(ctx); err != nil {
		return err
	}
	var recovery []domain.Turn
	if err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := recoverInspections(tx); err != nil {
			return err
		}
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
			retired, err := tx.HasRetiredExecution(t.Scope, t.ID)
			if err != nil {
				return err
			}
			_, nodeErr := s.projectExecutionNode(tx, t.ProjectID)
			if !retired && nodeErr == nil && stoppedBeforeLaunch(t) && errors.Is(nativeErr, domain.NotFound) && volume == nil {
				setup, err := interruptedSetup(tx, &t, attempt)
				if err != nil {
					return err
				}
				if !setup {
					if err := requeueUnstartedTurn(tx, events, t); err != nil {
						return err
					}
					continue
				}
			}
			t.State, t.Reason, t.UpdatedAt = domain.RunUnknown, "服务重启，等待执行对账", now()
			if retired {
				t.Receipt = nil
				t.Reason = retiredExecutionReason
			}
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
		summaries, err := tx.UnfinishedDelegationSummaries()
		if err != nil {
			return err
		}
		for _, a := range summaries {
			scope := domain.Scope{ProjectID: a.ProjectID, ChannelID: a.ChannelID}
			if err := completeTaskIfReady(tx, events, scope, a.TaskID); err != nil {
				return err
			}
		}
		return tx.MarkInterruptedCompactions(now(), "服务重启时未收到压缩终态，可建立替代会话")
	}); err != nil {
		return err
	}
	for _, t := range recovery {
		s.publishTurnState(ctx, t, domain.RunStarting)
		s.events.FinishLiveActivity(t.ID, t.State, liveRunReason(t, "", ""))
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.runtime = ctx
	if s.cfg.ChannelNamer != nil {
		s.wg.Go(func() { s.nameChannels(ctx) })
	}
	s.wg.Go(func() {
		if err := s.recoverMessageRoutes(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("普通消息路由恢复失败", "error", err)
		}
	})
	s.wg.Go(func() { s.scheduleSteers(ctx) })
	s.wg.Go(func() { s.schedulePublications(ctx) })
	s.wg.Go(func() { s.scheduleWork(ctx) })
	s.wg.Go(func() { s.initializeBotDocuments(ctx) })
	s.wg.Go(func() { s.reconcileInterruptedRuns(ctx) })
	skillState := make(skillScanState)
	if err := s.scanSkillCatalog(ctx, skillState); err != nil {
		slog.Warn("技能目录读取失败", "error", err)
	}
	s.wg.Go(func() { s.refreshSkills(ctx, skillState) })
	s.wg.Go(func() { s.refreshLocalSkillWatches(ctx) })
	s.wg.Go(func() { s.monitorQuotas(ctx) })
	s.wg.Go(func() { s.schedule(ctx) })
	return nil
}

func (s *Service) schedule(ctx context.Context) {
	const batch = 100
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	nativePreparations := make(map[string]nativeCapabilityPreparation)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
		s.scheduleNativeCapabilityPreparations(ctx, nativePreparations)
		s.scheduleWakeups(ctx, batch)
		s.scheduleDirect(ctx)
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
			if node.ID == s.defaultNode {
				if available := s.accountDefaults.Load(); available != nil && available.available[status.ID] {
					status.Account = domain.AccountNotRequired
				}
			}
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

func projectRoots(r domain.Reader, scope domain.Scope, member domain.ID) ([]domain.ProjectRoot, error) {
	project, err := r.Project(scope.ProjectID)
	if err != nil || project.RootPath == "" {
		return nil, err
	}
	if project.RootResourceKey == "" {
		return nil, domain.PreconditionFailed
	}
	return []domain.ProjectRoot{{ID: project.ID, NodeID: project.NodeID, MemberID: member, ResolvedRoot: project.RootPath, ResourceKey: project.RootResourceKey}}, nil
}

func taskProjectRoots(r domain.Reader, scope domain.Scope, t domain.TaskDetails, member domain.ID) ([]domain.ProjectRoot, error) {
	if t.Mandate == nil || t.Mandate.AssigneeMemberID != member {
		return nil, nil
	}
	if len(t.RepositoryIDs) != 0 {
		return selectedTaskSources(r, t.Task, member)
	}
	return projectRoots(r, scope, member)
}

func checkAttemptRoot(r domain.Reader, scope domain.Scope, t domain.TaskDetails) error {
	roots, err := taskProjectRoots(r, scope, t, t.Assignment.MemberID)
	if err != nil {
		return err
	}
	for _, source := range roots {
		if _, err := checkedProjectRoot(r, source); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) claim(ctx context.Context, id domain.ID) (job run, err error) {
	s.executionAdmission.Lock()
	defer s.executionAdmission.Unlock()
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		active, err := tx.ActiveTurns()
		if err != nil {
			return err
		}
		if err := s.checkRunCapacity(tx, occupiedSlots(active)); err != nil {
			return err
		}
		w, err := tx.Wakeup(id)
		if err != nil {
			return err
		}
		if w.State != domain.WakeupPending || w.NotBefore != nil && w.NotBefore.After(now()) {
			return domain.Conflict
		}
		if strings.HasPrefix(w.Reason, "verification:") {
			return suppressWake(tx, events, w)
		}
		if w.RetryOfTurnID != "" {
			retired, err := tx.HasRetiredExecution(w.Scope, w.RetryOfTurnID)
			if err != nil {
				return err
			}
			if retired {
				return suppressWake(tx, events, w)
			}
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
				return suppressWake(tx, events, w)
			}
		}
		member, err := tx.Member(w.Scope, w.MemberID)
		if err != nil {
			return err
		}
		suppress := func() error {
			if err := suppressWake(tx, events, w); err != nil {
				return err
			}
			return settleSuppressedDelegation(tx, events, w)
		}
		if member.Status != domain.MemberActive || (member.TaskID != "" && member.TaskID != w.TaskID) {
			return suppress()
		}
		var (
			task             domain.TaskDetails
			previousWorktree domain.ID
			pausedWorktree   domain.ID
			attempt          domain.Attempt
		)
		if w.TaskID != "" {
			task, err = tx.Task(w.Scope, w.TaskID)
			if err != nil {
				return err
			}
			if task.PauseState != "" {
				return domain.Conflict
			}
			if w.Reason == "delegation_report" {
				held, err := tx.DelegationHandoverPending(w.ID)
				if err != nil {
					return err
				}
				if held {
					return domain.Conflict
				}
			}
			if task.Status != domain.TaskOpen || task.Assignment == nil || task.Mandate == nil ||
				task.Assignment.ID != w.AssignmentID || task.Assignment.MandateID != task.Mandate.ID {
				return suppress()
			}
			if _, waiting, err := tx.TaskDependencyState(w.Scope, w.TaskID); err != nil {
				return err
			} else if waiting {
				return domain.Conflict
			}
			p, err := taskAuthority(tx, w.Scope, task)
			if errors.Is(err, domain.PreconditionFailed) {
				return suppress()
			} else if err != nil {
				return err
			}
			if task.Assignment.MemberID != member.ID {
				d, err := s.delegationForLaunch(tx, w, task, p, member)
				if err == nil && w.Reason == delegationPrefix+string(d.ID) {
					if err := s.verifyPrerequisiteFiles(tx, d); err != nil {
						if !errors.Is(err, invalidPrerequisiteFile) {
							return err
						}
						if err := suppressDependency(tx, &d, invalidPrerequisiteFile.Message); err != nil {
							return err
						}
						emit(events, domain.EventTask, w.Scope, w.TaskID)
						return settleSuppressedDelegation(tx, events, w)
					}
				}
				if errors.Is(err, domain.Conflict) {
					return domain.Conflict
				} else if err != nil {
					return suppress()
				}
			} else {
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
				if err := checkAttemptRoot(tx, w.Scope, task); err != nil {
					if errors.Is(err, domain.PreconditionFailed) {
						return suppress()
					}
					return err
				}
				if w.Reason == "start_attempt" && attempt.ActorID == domain.LocalUser {
					previousWorktree, err = tx.InterruptedWorktreeSource(attempt)
					if err != nil {
						return err
					}
				}
			}
			if task.ActiveAttemptID != "" && task.ActiveAttemptID != w.AttemptID && task.Assignment.MemberID == member.ID {
				attempt, err := tx.Attempt(w.ProjectID, task.ActiveAttemptID)
				if err != nil {
					return err
				}
				switch w.Reason {
				case "decision_answer", "task_input", "delegation_report", "task_resume", "execution_switch":
					if attempt.Worktree != nil {
						previousWorktree = attempt.ID
					}
					if attempt.State == domain.RunNotStarted {
						if attempt.CancelRequestedAt != nil && len(attempt.RepositoryWorktrees) != 0 {
							pausedWorktree = attempt.ID
						}
						prior, err := tx.InterruptedWorktreeSource(attempt)
						if err != nil {
							return err
						}
						if prior != "" {
							previousWorktree = prior
						}
					}
				}
				if scheduler.Active(attempt.State) {
					if w.Reason == "authorized_work" && attempt.TurnID == "" {
						return suppress()
					}
					return domain.Conflict
				}
			}
		}
		at := now()
		decision, executor, err := s.chooseTaskExecutor(tx, node, member, w, task, at)
		route := decision.route
		if err != nil {
			return err
		}
		if executor != nil && executor.Status == domain.SwitchReady && (w.RetryOfTurnID != "" || len(task.RepositoryIDs) > 0) {
			source, err := tx.Attempt(w.ProjectID, executor.AttemptID)
			if err != nil {
				return err
			}
			if len(task.RepositoryIDs) > 0 && (source.Worktree == nil || source.TaskID != task.ID || source.TaskRevision != task.Revision || source.AssignmentID != w.AssignmentID || source.TurnID != executor.TurnID) {
				decision.blocked = staleExecutorSwitch
			}
			if source.Worktree != nil {
				previousWorktree = source.ID
			}
		}
		status := s.nodeProviderStatus(node, route.ProviderID)
		if route.AccountID != "" {
			status.Account = domain.AccountNotRequired
		}
		if decision.blocked == nil && !canScheduleMemberOn(node.Transport, status, route.Model) {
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
		batch, through, err := pendingRunBatch(tx, w, trigger, project)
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
		var sources []domain.ProjectRoot
		var repositories []worktreeRun
		var selectionErr error
		if w.TaskID == "" || task.Assignment == nil || task.Assignment.MemberID == member.ID {
			if len(task.RepositoryIDs) == 0 {
				sources, err = projectRoots(tx, w.Scope, member.ID)
				if err != nil {
					return err
				}
			} else {
				sources, repositories, selectionErr = claimTaskRepositories(tx, task.Task, member.ID)
				if selectionErr != nil && !errors.Is(selectionErr, domain.PreconditionFailed) {
					return selectionErr
				}
			}
			if err := s.checkWorktreeClaims(tx, sources); err != nil {
				return err
			}
		}
		session, err := tx.MemberSession(w.Scope, w.MemberID, w.TaskID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if session.CompactionState == domain.CompactionRequested {
			return domain.Conflict
		}
		if session.ID == "" || session.ArchivedAt != nil || !sessionMatchesRoute(session, route) || executor != nil && executor.Status == domain.SwitchReady {
			session = domain.Session{ID: newID(), Scope: w.Scope, MemberID: w.MemberID, TaskID: w.TaskID, ProviderID: route.ProviderID, Route: route,
				Generation: session.Generation + 1, CompactionState: domain.CompactionIdle, ResumedFromID: session.ID, CreatedAt: at, UpdatedAt: at}
			if err := tx.SaveSession(session); err != nil {
				return err
			}
		}
		var process domain.ProcessIdentity
		if p, ok := node.Transport.(domain.GatedLaunchProvider); ok && p.GatesLaunch(route.ProviderID) {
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
		if err := tx.SaveTurnRoute(turn.ID, route); err != nil {
			return err
		}
		if w.TaskID != "" && task.Assignment.MemberID == member.ID {
			if err := tx.ConsumeTaskDependencies(w.Scope, w.TaskID); err != nil {
				return err
			}
			if attempt.ID == "" {
				attempt = domain.Attempt{ID: newID(), ProjectID: w.ProjectID, ChannelID: w.ChannelID, TaskID: w.TaskID,
					TaskRevision: task.Revision, AssignmentID: w.AssignmentID, ActorID: w.MemberID, State: domain.RunStarting, CreatedAt: at, UpdatedAt: at}
			}
			attempt.TurnID, w.AttemptID = turn.ID, attempt.ID
			if err := bindPublicationRun(tx, events, attempt, trigger.ID, w, previousWorktree); err != nil {
				return err
			}
			if err := tx.SaveAttempt(attempt); err != nil {
				return err
			}
			if previousWorktree != "" {
				if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: w.Scope, ActorID: member.ID, Type: "worktree_answer_source",
					EntityType: "worktree", EntityID: attempt.ID, Payload: auditPayload(map[string]domain.ID{"continued_from": previousWorktree}), CreatedAt: at}); err != nil {
					return err
				}
			}
			task.ActiveAttemptID = attempt.ID
			if err := tx.SaveTask(task.Task); err != nil {
				return err
			}
		}
		var pendingWrites []domain.TurnExecutionRoot
		for _, g := range sources {
			pendingWrites = append(pendingWrites, domain.TurnExecutionRoot{
				TurnID: turn.ID, NodeID: g.NodeID, ResourceKey: g.ResourceKey, Scope: w.Scope,
				AttemptID: attempt.ID, MemberID: w.MemberID, SourceRootID: g.ID, ResolvedRoot: g.ResolvedRoot, CreatedAt: at,
			})
		}
		var gitCommon *gitDirectory
		if len(pendingWrites) > 0 && w.TaskID == "" && node.ID == s.defaultNode {
			writeGit, err := sharedGitBatch(tx, batch, trigger)
			if err != nil {
				return err
			}
			if writeGit {
				gitCommon = projectGitDirectory(project.RootPath)
				pendingWrites = gitCommon.claim(pendingWrites)
			} else {
				mode, err := chatProjectMode(tx, w, trigger)
				if err != nil {
					return err
				}
				if mode != originalProject {
					job.view.mode = mode
					job.view.setupErr = s.createProjectViewDirs(turn, project, &job.view)
					if job.view.setupErr == nil {
						if err := claimProjectView(tx, turn, job.view.work); err != nil {
							return err
						}
					}
					pendingWrites = nil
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
		if w.Reason == "authorized_work" && w.RetryOfTurnID != "" {
			if err := tx.RebindRetriedDelegations(w, turn); err != nil {
				return err
			}
		}
		emit(events, domain.EventTurn, w.Scope, turn.ID)
		subarea := w.TaskID
		if subarea == "" || queuedDelegateTurn(w.Reason) != "" {
			subarea = trigger.SubareaID
		}
		job = run{executor: executor, subareaID: subarea, turn: turn, wakeup: w, member: member, route: route, attempt: attempt, session: session, project: project, sources: sources,
			node:             node,
			gitCommon:        gitCommon,
			view:             job.view,
			worktreeRun:      worktreeRun{treeID: attempt.ID, previousWorktree: previousWorktree},
			repositories:     repositories,
			pausedWorktree:   pausedWorktree,
			worktreeEligible: len(sources) > 0 && task.Assignment != nil && task.Assignment.MemberID == member.ID}
		if executor != nil && executor.Status == domain.SwitchReady {
			if err := bindTaskExecutor(tx, events, executor, w); err != nil {
				return err
			}
		}
		if selectionErr != nil {
			job.budgetError = selectionErr
			return nil
		}
		if decision.blocked != nil {
			job.budgetError = decision.blocked
			return nil
		}
		if decision.reason != "" || executor != nil {
			job.configured = &member
			job.member.ProviderID, job.member.Model, job.member.ThinkingLevel = route.ProviderID, route.Model, route.ThinkingLevel
		}
		if decision.reason != "" {
			emit(events, domain.EventMember, w.Scope, member.ID)
			if err := tx.RecordRouteSwitch(member.ID, decision.reason, at); err != nil {
				return err
			}
			eventType := "model_selected"
			if decision.backup {
				eventType = "account_switched"
			}
			if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: w.Scope, ActorID: domain.Platform, Type: eventType, EntityType: "turn", EntityID: turn.ID, Payload: auditPayload(route), CreatedAt: at}); err != nil {
				return err
			}
		}
		if err := reserveBudget(tx, &job, decision); err != nil || job.budgetError != nil {
			return err
		}
		if w.Reason == "authorized_work" && attempt.ID != "" {
			if err := s.launchAssignmentRequests(tx, events, w.Scope, task); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		job.view.remove()
	}
	return job, err
}

func rejectOverlappingClaims(tx domain.Reader, _ []domain.Turn, writes []domain.ProjectRoot) error {
	if len(writes) == 0 {
		return nil
	}
	pending := make([]domain.TurnExecutionRoot, 0, len(writes))
	for _, g := range writes {
		pending = append(pending, domain.TurnExecutionRoot{
			NodeID:       g.NodeID,
			ResourceKey:  g.ResourceKey,
			SourceRootID: g.ID,
			ResolvedRoot: g.ResolvedRoot,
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
	return rejectOverlappingRoots(tx, pending, heldRoots)
}

func rejectOverlappingRoots(tx domain.Reader, pending, heldRoots []domain.TurnExecutionRoot) error {
	for _, held := range heldRoots {
		for _, want := range pending {
			if want.NodeID == held.NodeID {
				if want.ResourceKey != "" && held.ResourceKey != "" && want.ResourceKey == held.ResourceKey {
					if want.SharedSource && held.SharedSource && want.TurnID != held.TurnID &&
						want.ProjectID == held.ProjectID && want.ResolvedRoot == held.ResolvedRoot {
						continue
					}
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

func suppressWake(tx domain.Transaction, events *[]domain.Event, w domain.Wakeup) error {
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
	return saveFinishedWake(tx, events, w)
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
	s.events.PublishLiveActivity(job.turn.Scope, job.turn.ID, job.member.ID, domain.ProviderActivity{
		SubareaID: job.subareaID, AttemptID: job.attempt.ID, State: domain.RunStarting,
		Delegated: usesTaskLocalContext(job.wakeup.Reason),
	})
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	var plan preparedRun
	err := job.budgetError
	if err == nil && len(job.repositories) > 0 {
		err = s.prepareRepositoryWorktrees(ctx, &job)
		defer job.closeRepositoryWorktrees()
	} else if err == nil && (job.wakeup.UseWorktree || job.worktreeEligible) {
		job.useVolume = supportsWorktreeVolume(job.node.Transport, job.member.ProviderID)
		job.attempt.Worktree, err = s.prepareWorktree(ctx, &job, job.useVolume)
		if job.continuation != nil {
			defer job.continuation.Close()
		}
	}
	if pending, ok := err.(unconfirmedSetup); ok {
		receipt.State, receipt.Process, receipt.Reason = domain.RunUnknown, pending.process, pending.Error()
	}
	if err == nil && job.view.mode != originalProject {
		err = s.prepareProjectView(ctx, &job)
	} else if err == nil && len(job.sources) > 0 && len(job.repositories) == 0 {
		job.preexisting = job.sourceChanges(ctx)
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
		if job.attempt.Worktree != nil && job.useVolume {
			err = s.prepareWorktreeVolumeLaunch(ctx, job, &plan.request)
		} else if supportsNativeScope(job.node.Transport, job.member.ProviderID) {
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
	if err == nil && plan.request.NativeScope == nil && job.attempt.Worktree == nil && len(job.sources) > 0 {
		if job.view.mode == originalProject {
			err = s.observeProject(ctx, &job, plan.request.CWD)
		} else {
			err = job.view.check()
		}
	}
	if err == nil && plan.request.CWD == "" {
		if job.project.RootPath == "" {
			plan.request.CWD, err = s.ensureProjectWorkDir(job.project)
		} else {
			plan.request.CWD = filepath.Join(s.cfg.DataDir, "execution", string(plan.request.SessionID))
			err = os.MkdirAll(plan.request.CWD, 0700)
		}
	}
	if err == nil && plan.request.NativeScope == nil && job.attempt.Worktree == nil && job.project.RootPath == "" && plan.request.CWD == s.projectWorkDir(job.project) {
		err = s.observeManagedProject(ctx, &job, plan.request.CWD)
	}
	if err == nil && plan.request.NativeScope == nil {
		if kernel, ok := job.node.Transport.(domain.OrdinaryKernelProvider); ok {
			plan.request.OrdinaryKernel = kernel.OrdinaryKernelRun(plan.request.ProviderID)
		}
	}
	if err == nil && plan.request.NativeScope == nil && plan.request.WorktreeVolume == nil && job.node.ID == s.defaultNode {
		var writable []string
		if len(job.repositories) > 0 {
			for _, tree := range job.attempt.RepositoryWorktrees[1:] {
				writable = append(writable, tree.Worktree.Path)
			}
		} else if job.attempt.Worktree != nil {
			if common, gitErr := workspacefs.ProjectGitCommon(job.attempt.Worktree.Path); gitErr == nil && common != "" {
				writable = append(writable, common)
			}
		}
		if plan.request.AccountHome != "" {
			writable = append(writable, plan.request.AccountHome)
		}
		readOnly := plan.referenceRoots
		if artifacts := plan.request.TaskArtifacts; artifacts != nil {
			readOnly = append(readOnly, artifacts.ReadDir)
			if artifacts.WriteDir != "" {
				writable = append(writable, artifacts.WriteDir)
			}
		}
		plan.request.Boundary = s.buildRunBoundary(job.project, plan.request.CWD, readOnly, writable)
		if len(job.repositories) > 0 {
			err = s.bindRepositoryWorktrees(ctx, job, &plan.request)
		}
	}
	if err == nil {
		if plan.discussion != publicChat || job.wakeup.Reason == independentReply && job.view.mode == independentView {
			s.events.MarkLiveReplySent(job.turn.ID)
		}
		if plan.canAsk {
			plan.request.OpenQuestion = func(ctx context.Context, question domain.NativeQuestion) (domain.NativePrompt, error) {
				return s.openNativeQuestion(ctx, job, question)
			}
		}
		if len(job.repositories) == 0 && (job.project.RootPath != "" || job.node.ID == s.defaultNode) && job.view.mode != discussionView && !usesTaskLocalContext(job.wakeup.Reason) {
			job.liveChanges = s.startLiveWorkspaceChanges(ctx, job, plan)
		} else if job.project.RootPath != "" && job.view.mode == discussionView {
			if snap, ok := s.events.WorkspaceChangesSnapshot(job.project.ID); ok && !snap.IsGit {
				s.events.ClearWorkspaceChanges(job.project.ID)
			}
		}
		job.taskBefore = s.observeTaskArtifacts(ctx, job, plan.request.TaskArtifacts)
		events := turnEvents{sessionReason: plan.sessionReason}
		native := plan.request.NativeSessionID
		runCtx, cancel := context.WithCancel(ctx)
		receipt, err = events.execute(runCtx, cancel, job.node.Transport.Run, plan.request, func(e domain.ProviderEvent) error {
			if e.AcceptedAt != nil && e.NativeSessionID != "" {
				if native != "" && e.NativeSessionID != native {
					job.nativeConflict = true
					if e.Process == nil {
						return domain.PreconditionFailed
					}
					e.AcceptedAt, e.NativeSessionID, e.Activity = nil, "", nil
				} else {
					native = e.NativeSessionID
				}
			}
			if e.Activity != nil && e.Process == nil && e.AcceptedAt == nil && e.NativeWorker == nil &&
				e.WorktreeVolumeLease == nil {
				s.publishProviderActivity(job, e)
				return nil
			}
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := s.acceptProviderEvent(saveCtx, job, e, plan); err != nil {
				return err
			}
			if job.nativeConflict {
				return domain.PreconditionFailed
			}
			s.bindProviderRun(job, e, plan.request.OrdinaryKernel)
			s.publishProviderActivity(job, e)
			if e.Process != nil {
				t, err := view(saveCtx, s, func(r domain.Reader) (domain.Turn, error) { return r.Turn(job.turn.ID) })
				if err != nil {
					return err
				}
				if t.State == domain.RunCancelRequested {
					_ = job.node.Transport.Cancel(saveCtx, job.route.ProviderID, t.Process, t.ClaimToken)
				}
			}
			return nil
		})
		if job.nativeConflict || native != "" && receipt.NativeSessionID != "" && native != receipt.NativeSessionID {
			job.nativeConflict = true
			receipt = domain.ExecutionReceipt{State: domain.RunUnknown, Process: receipt.Process, AcceptedAt: receipt.AcceptedAt,
				NativeWorker: receipt.NativeWorker, WorktreeVolumeLease: receipt.WorktreeVolumeLease, WorktreeVolumeLaunchStopped: receipt.WorktreeVolumeLaunchStopped,
				Reason: "原生会话与本轮请求或接收回执不符，等待核对"}
		}
		if job.liveChanges != nil {
			job.liveChanges.stop()
		}
	}
	if err != nil && job.view.mode != originalProject && receipt.State == domain.RunSucceeded {
		receipt.State, receipt.Text = domain.RunUnknown, ""
	}
	if err != nil && receipt.Reason == "" {
		var problem domain.Problem
		if errors.As(err, &problem) && problem.Message != "" {
			receipt.Reason = problem.Message
		} else {
			receipt.Reason = "执行未完成，查看运行状态或对账"
		}
	}
	if !consistentWriteEvidence(receipt) {
		receipt.WriteEvidence = ""
	}
	if err := s.finishRun(context.WithoutCancel(ctx), job, receipt, plan); err != nil {
		slog.Error("执行回执落盘失败", "turn_id", job.turn.ID, "error", err)
		frozen := domain.ExecutionReceipt{State: domain.RunUnknown, Process: receipt.Process, Reason: "执行回执落盘失败，等待对账", WriteEvidence: receipt.WriteEvidence}
		freezeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		if freezeErr := s.finishRun(freezeCtx, job, frozen, plan); freezeErr != nil {
			slog.Error("执行冻结落盘失败", "turn_id", job.turn.ID, "error", freezeErr)
			s.events.FinishLiveActivity(job.turn.ID, "", "")
			if job.liveChanges != nil {
				s.finishLiveWorkspaceChanges(freezeCtx, job, domain.RunUnknown, domain.RunChanges{})
			}
		}
	}
}

func detectHostRepoRoot(dataDir string) string {
	home, _ := os.UserHomeDir()
	if realHome, err := filepath.EvalSymlinks(home); err == nil {
		home = realHome
	}
	search := func(start string) string {
		if start == "" {
			return ""
		}
		cur, err := filepath.Abs(start)
		if err != nil {
			return ""
		}
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			cur = real
		}
		for cur != "" && cur != "/" && cur != "." {
			if home != "" && cur == home {
				break
			}
			for _, marker := range []string{".git", "AGENTS.md"} {
				if _, err := os.Lstat(filepath.Join(cur, marker)); err == nil {
					return cur
				}
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
		return ""
	}
	if root := search(dataDir); root != "" {
		return root
	}
	if wd, err := os.Getwd(); err == nil {
		return search(wd)
	}
	return ""
}

func (s *Service) buildRunBoundary(project domain.Project, workDir string, readOnlyRoots, writableRoots []string) *domain.RunBoundary {
	hostRepo := detectHostRepoRoot(s.cfg.DataDir)
	if hostRepo != "" && project.RootPath != "" && containsPath(hostRepo, project.RootPath) {
		hostRepo = ""
	}
	protected, err := s.protectedHostPaths()
	if err != nil {
		protected = nil
	}
	return &domain.RunBoundary{
		DataDir:        s.cfg.DataDir,
		HostRepoRoot:   hostRepo,
		ProjectWorkDir: workDir,
		ReadOnlyRoots:  readOnlyRoots,
		WritableRoots:  writableRoots,
		ProtectedHomes: protected,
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
		update.PhaseSummary = ""
		if update.Tool != nil {
			tool := *update.Tool
			tool.LiveToolDetails = domain.LiveToolDetails{}
			update.Tool = &tool
		}
	}
	update.SubareaID, update.AttemptID, update.State = job.subareaID, job.attempt.ID, ""
	if event.AcceptedAt != nil {
		update.State = domain.RunRunning
	}
	update.Steerable = s.runCanSteer(job)
	s.events.PublishLiveActivity(job.turn.Scope, job.turn.ID, job.member.ID, update)
	if event.Activity != nil && event.Activity.Tool != nil {
		switch event.Activity.Tool.Kind {
		case domain.LiveEdit, domain.LiveWrite, domain.LiveCommand:
			hint := event.Activity.Tool.Detail
			if hint == "" {
				hint = event.Activity.Tool.Summary
			}
			s.signalLiveWorkspaceChanges(job.turn.ID, hint)
		}
	}
}

func liveRunReason(turn domain.Turn, wakeupReason, token string) string {
	var fallback string
	switch turn.State {
	case domain.RunUnknown:
		const review = "请核对原运行。在确认前，执行锁会保留。"
		if turn.CancelRequestedAt != nil {
			return "已请求停止，执行结果未确认。" + review
		}
		if turn.Receipt != nil {
			if reason := turn.Receipt.Interruption.Message(); reason != "" {
				return reason + "。" + review
			}
		}
		return review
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

func (s *Service) createWorktree(ctx context.Context, job run, useVolume bool) (*domain.Worktree, error) {
	if job.attempt.ID == "" {
		return nil, domain.Forbidden
	}
	source := job.worktreeSourceRoot()
	if source.ID == "" {
		if !job.wakeup.UseWorktree && job.continuation == nil {
			return nil, nil
		}
		return nil, domain.Forbidden
	}
	granted, err := s.checkSetupTarget(ctx, job, source.ID, job.treeID, useVolume)
	if err != nil {
		return nil, err
	}
	resolved, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		if granted {
			return nil, setupRecheck
		}
		return nil, err
	}
	base := job.wakeup.BaseCommit
	if base == "" {
		var err error
		base, err = workspacefs.ResolveWorktreeBase(ctx, resolved.LocalPath)
		if err != nil && granted {
			return nil, setupRecheck
		}
		if errors.Is(err, workspacefs.ErrWorktreeUnavailable) && !job.wakeup.UseWorktree && job.continuation == nil {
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
	if err := s.pinWorktreeBase(ctx, job, source, base, filepath.Join(dir, string(job.treeID))); err != nil {
		return nil, err
	}
	tree, err := s.createAuthorizedWorktree(ctx, job, source, dir, base, granted)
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
		if job.continuation != nil || job.repository.ID != "" {
			if err := verifyWorktreeLaunch(tx, job, source); err != nil {
				return err
			}
		}
		a, err := tx.Attempt(job.turn.ProjectID, job.attempt.ID)
		if err != nil {
			return err
		}
		if job.repository.ID == "" {
			a.Worktree, a.UpdatedAt = &tree, now()
			if err := tx.SaveAttempt(a); err != nil {
				return err
			}
		} else if tree.Path != filepath.Join(dir, string(job.treeID)) || tree.BaseCommit != base || key == source.ResourceKey {
			return domain.PreconditionFailed
		}
		if err := tx.MoveStartingClaim(domain.ResourceClaim{Key: key, Scope: job.turn.Scope, TurnID: job.turn.ID,
			AttemptID: a.ID, MemberID: job.member.ID}, source.ResourceKey); err != nil {
			return err
		}
		if key == source.ResourceKey {
			return nil
		}
		return tx.InsertTurnExecutionRoot(domain.TurnExecutionRoot{
			TurnID:       job.turn.ID,
			NodeID:       job.project.NodeID,
			ResourceKey:  key,
			Scope:        job.turn.Scope,
			AttemptID:    a.ID,
			MemberID:     job.member.ID,
			SourceRootID: source.ID,
			ResolvedRoot: path,
			CreatedAt:    now(),
		})
	})
	if err != nil {
		return nil, err
	}
	if granted {
		err = s.runRepositorySetup(ctx, job, source.ID, job.treeID, tree)
	}
	return &tree, err
}

func (s *Service) pinWorktreeBase(ctx context.Context, job run, source domain.ProjectRoot, base, path string) error {
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if err := verifyWorktreeLaunch(tx, job, source); err != nil {
			return err
		}
		a, err := tx.Attempt(job.turn.ProjectID, job.attempt.ID)
		if err != nil {
			return err
		}
		tree := &domain.Worktree{Path: path, BaseCommit: base, State: domain.WorktreeActive}
		if job.treeID == a.ID {
			w, err := tx.Wakeup(job.wakeup.ID)
			if err != nil {
				return err
			}
			w.UseWorktree, w.BaseCommit, w.UpdatedAt = true, base, now()
			if err := tx.SaveWakeup(w); err != nil {
				return err
			}
			a.Worktree, a.UpdatedAt = tree, w.UpdatedAt
			if err := tx.SaveAttempt(a); err != nil {
				return err
			}
		}
		if job.repository.ID != "" {
			return tx.InsertRepositoryWorktree(a, domain.RepositoryWorktree{ID: job.treeID, RepositoryID: job.repository.ID, Name: job.repository.Name, Worktree: tree})
		}
		return nil
	})
}

func verifyWorktreeLaunch(r domain.Reader, job run, source domain.ProjectRoot) error {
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
	if task.Mandate == nil || task.Revision != job.attempt.TaskRevision || task.Mandate.AssigneeMemberID != job.member.ID ||
		task.ActiveAttemptID != job.attempt.ID || task.Assignment == nil || task.Assignment.ID != job.attempt.AssignmentID || task.Assignment.MemberID != job.member.ID {
		return domain.Forbidden
	}
	if _, err := taskAuthority(r, turn.Scope, task); err != nil {
		return err
	}
	if len(task.RepositoryIDs) > 0 {
		if job.repository.ID == "" || source != repositorySource(job.repository, job.member.ID) {
			return domain.Forbidden
		}
		return verifySelectedSource(r, job, task)
	}
	project, err := r.Project(turn.ProjectID)
	if err != nil {
		return err
	}
	if project.ID != source.ID || project.NodeID != source.NodeID || project.RootResourceKey != source.ResourceKey || project.RootPath != source.ResolvedRoot {
		return domain.PreconditionFailed
	}
	return nil
}

func (s *Service) createAuthorizedWorktree(ctx context.Context, job run, source domain.ProjectRoot, dir, base string, setup bool) (domain.Worktree, error) {
	if job.repository.ID == "" {
		s.commit.Lock()
		defer s.commit.Unlock()
	}
	if err := s.read(ctx, func(r domain.Reader) error { return verifyWorktreeLaunch(r, job, source) }); err != nil {
		return domain.Worktree{}, err
	}
	resolved, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		return domain.Worktree{}, err
	}
	create := workspacefs.CreateWorktreeFrom
	if setup {
		create = workspacefs.CreateSetupWorktree
	}
	return create(ctx, resolved.LocalPath, dir, job.treeID, base, job.continuation)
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
		if len(job.repositories) > 0 && t.AcceptedAt == nil && (e.Process != nil || e.AcceptedAt != nil) {
			if err := verifyRepositoryLaunch(tx, job); err != nil {
				return err
			}
		}
		if e.Process != nil && t.Process != *e.Process && t.AcceptedAt == nil {
			if err := checkRunAuthorization(tx, job); err != nil {
				return err
			}
			if err := plan.checkRoster(tx, t.Scope, job.member.BotID); err != nil {
				return err
			}
		}
		if err := acceptVolumeProviderEvent(tx, job, t, plan.request, e); err != nil {
			return err
		}
		if e.NativeWorker != nil {
			if plan.request.WorktreeVolume != nil {
				return domain.PreconditionFailed
			}
			if err := armNativeWorker(tx, job, plan.request.NativeScope, *e.NativeWorker, plan.nativeBaseline); err != nil {
				return err
			}
		}
		if e.Process != nil {
			if job.nativeConflict && t.Process.PID != 0 || plan.request.OrdinaryKernel && t.Process != *e.Process && !stoppedBeforeLaunch(t) {
				return domain.PreconditionFailed
			}
			t.Process = *e.Process
		}
		if e.AcceptedAt != nil {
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
	if queuedDelegateTurn(job.wakeup.Reason) != "" {
		if err := runtimeMemberCurrent(r, job); err != nil {
			return err
		}
		if _, err := taskTargetWake(r, job.turn); err != nil {
			return err
		}
	} else if !usesTaskLocalContext(job.wakeup.Reason) {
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
	if job.wakeup.Reason == independentReply {
		p, err := policy(r, job.turn.Scope)
		if err != nil {
			return err
		}
		if !discussionMember(p, job.member) {
			return domain.Forbidden
		}
	}
	return nil
}

func recordAcceptedInput(tx domain.Transaction, events *[]domain.Event, turn *domain.Turn, job run, plan preparedRun, native string, at time.Time) error {
	if turn.AcceptedAt != nil {
		return nil
	}
	turn.AcceptedAt, turn.AcceptedNativeID = &at, native
	if err := acceptRunBatch(tx, events, *turn, at); err != nil {
		return err
	}
	if x := job.executor; x != nil && x.Status == domain.SwitchReady && x.WakeupID == turn.WakeupID {
		applied := *x
		applied.Status = domain.SwitchApplied
		if err := tx.SaveExecutorSwitch(applied, domain.SwitchReady); err != nil {
			return err
		}
		emit(events, domain.EventTask, turn.Scope, turn.TaskID)
	}
	for _, id := range plan.reportDeliveries {
		delivery, err := tx.Delivery(turn.Scope, id)
		if err != nil {
			return err
		}
		if delivery.State != domain.DeliveryQueued || delivery.RecipientMemberID != turn.MemberID {
			continue
		}
		if err := tx.AcceptDelivery(id, at); err != nil {
			return err
		}
		emit(events, domain.EventDelivery, turn.Scope, id)
	}
	if err := recordDeliveredContext(tx, *turn, native, plan.delivered); err != nil {
		return err
	}
	if native != "" || plan.request.NativeSessionID != "" {
		if err := plan.recordRoster(tx); err != nil {
			return err
		}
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

func (s *Service) finishRun(parent context.Context, job run, receipt domain.ExecutionReceipt, plan preparedRun) error {
	release := s.guardFiles("turn:" + string(job.turn.ID))
	defer release()
	var seal domain.WorktreeSeal
	var changes domain.RunChanges
	var authorTree domain.NativeVerificationTree
	job.artifacts = &artifactCapture{service: s, turn: job.turn, remaining: 1 << 30}
	completed := receipt.State != domain.RunNotStarted && scheduler.ProvenTerminal(receipt.State)
	local := job.projectBefore != nil || job.taskBefore != nil && job.attempt.Worktree == nil && plan.request.NativeScope == nil
	if completed && local {
		changes = job.artifacts.captureLocal(parent, job)
	}
	finalizeTimeout := 10 * time.Second
	if job.useVolume {
		finalizeTimeout = 2*time.Minute + 90*time.Second
	} else if (plan.request.NativeScope != nil || job.view.mode == independentView) && receipt.State == domain.RunSucceeded {
		finalizeTimeout += 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, finalizeTimeout)
	defer cancel()

	deadline, _ := ctx.Deadline()
	var stopArtifacts context.CancelFunc
	job.artifacts.ctx, stopArtifacts = context.WithDeadline(ctx, deadline.Add(-2*time.Second))
	defer stopArtifacts()
	volume, err := s.completeVolumeWorktree(ctx, job, receipt)
	if err != nil {
		return err
	}
	if plan.request.WorktreeVolume != nil && volume.before == nil {
		return domain.PreconditionFailed
	}
	workerDrained := volume.before == nil && (plan.request.NativeScope == nil || receipt.NativeWorker != nil && receipt.NativeWorker.Drained)
	interruptedTree := false
	if job.attempt.Worktree != nil && receipt.State == domain.RunAborted {
		interruptedTree, err = view(ctx, s, func(r domain.Reader) (bool, error) {
			a, err := r.Attempt(job.turn.ProjectID, job.attempt.ID)
			if err != nil {
				return false, err
			}
			x, err := r.CurrentExecutorSwitch(a.AssignmentID)
			if err != nil {
				return false, err
			}
			if x.Status == domain.SwitchStopping && x.AttemptID == a.ID && x.TurnID == a.TurnID && a.CancelRequestedAt != nil {
				return true, nil
			}
			return r.InterruptedByPause(a)
		})
		if err != nil {
			return err
		}
	}
	treeFailed := receipt.State == domain.RunFailed || receipt.State == domain.RunAborted
	if len(job.repositories) > 0 && (receipt.State == domain.RunSucceeded || interruptedTree) {
		if !repositoryReceipt(&receipt) {
			receipt.State, receipt.Reason, receipt.Text = domain.RunFailed, "未收到选仓任务的系统沙箱执行回执，已保留工作树", ""
			interruptedTree = false
		} else {
			var complete bool
			changes, complete = s.captureRepositoryChanges(ctx, job)
			if !complete && receipt.State == domain.RunSucceeded {
				receipt.State, receipt.Reason, receipt.Text = domain.RunFailed, "未能核实并封存全部仓库的工作树，已保留现有结果", ""
			}
		}
	} else if (receipt.State == domain.RunSucceeded || interruptedTree) && job.attempt.Worktree != nil {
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
			seal, changes = s.captureWorktreeChanges(ctx, &job, seal, volume)
		}
	}
	if job.attempt.Worktree != nil && !interruptedTree && treeFailed && (workerDrained || volume.sealed) {
		if len(job.repositories) == 0 {
			isolated := job
			s.captureWorktreeChanges(ctx, &isolated, volume.seal, volume)
		} else if repositoryReceipt(&receipt) {
			isolated := job
			isolated.repositories = append([]worktreeRun(nil), job.repositories...)
			s.captureRepositoryChanges(ctx, isolated)
		}
	}
	var observedScope *domain.NativeExecutionScope
	if job.nativeBefore != nil && workerDrained && receipt.NativeWorker != nil && receipt.State != domain.RunNotStarted && scheduler.ProvenTerminal(receipt.State) {
		observedScope = plan.request.NativeScope
		changes = s.captureNativeChanges(ctx, job, receipt, plan)
	}
	if completed && !local && job.taskBefore != nil {
		job.artifacts.captureTask(job)
	}
	var ordinary ordinaryKernelExit
	if plan.request.OrdinaryKernel {
		ordinary, err = s.observeOrdinaryExit(ctx, job)
		if err != nil {
			return err
		}
	}
	var edits projectEdits
	if receipt.State != domain.RunNotStarted && scheduler.ProvenTerminal(receipt.State) && job.view.mode == independentView && job.view.files != nil {
		edits.files, edits.partial, edits.scanErr = job.view.files.Changes(ctx, job.preexisting)
		if receipt.State != domain.RunSucceeded {
			job.artifacts.files(job, nil, job.view.files.Artifacts(edits.files, true), "conflict", "conflict")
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
		if job.nativeConflict && plan.revision != "" {
			session, err := tx.Session(t.Scope, t.SessionID)
			if err != nil {
				return err
			}
			if session.ArchivedAt == nil && session.Generation == job.session.Generation &&
				(session.ContextRevision == job.session.ContextRevision || session.ContextRevision == plan.revision) {
				session.NativeSessionID, session.ContextRevision, session.UpdatedAt = "", nativeConflictRevision, now()
				if err := tx.SaveSession(session); err != nil {
					return err
				}
			}
		}
		if !plan.request.OrdinaryKernel && volume.before == nil && receipt.Process != (domain.ProcessIdentity{}) {
			if t.Process.PID != 0 && t.Process != receipt.Process {
				receipt.State, receipt.Reason = domain.RunUnknown, "进程回执与原执行不符，等待核对"
			} else {
				t.Process = receipt.Process
			}
		}
		if (job.wakeup.Reason == "message" || isDiscussionWake(job.wakeup.Reason)) && receipt.Text != "" {
			forwarded, err := tx.TurnPassedToPeer(t)
			if err != nil {
				return err
			}
			if forwarded || t.ReplyMessageID != "" {
				receipt.Text = ""
			} else if plan.discussion != publicChat {
				receipt.Text = discussionBody(receipt.Text)
			}
		}
		var feedbackReports map[domain.ID]artifactReport
		var acknowledged []domain.ID
		receipt.Text, feedbackReports, acknowledged = parseArtifactReport(receipt.Text, plan.feedbackKey)
		t.UpdatedAt, t.Reason = now(), receipt.Reason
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
		} else {
			workerTerminal, err = nativeTerminal(tx, t, plan.request.NativeScope, &receipt)
			if err != nil {
				return err
			}
		}
		t.Reason = receipt.Reason
		terminal := workerTerminal && scheduler.ProvenTerminal(receipt.State)
		if job.view.mode != originalProject && receipt.State == domain.RunSucceeded && t.AcceptedAt == nil && receipt.AcceptedAt == nil {
			terminal = false
			t.Reason, receipt.Reason = "未核实本轮输入接收回执，等待对账", "未核实本轮输入接收回执，等待对账"
		}
		if (job.view.mode != originalProject || plan.discussion != publicChat) && (!terminal || receipt.State != domain.RunSucceeded || t.CancelRequestedAt != nil) {
			receipt.Text = ""
		}
		if !terminal {
			t.State = domain.RunUnknown
			if scheduler.ProvenTerminal(receipt.State) || receipt.WriteEvidence != "" || receipt.Interruption != "" || receipt.AcceptedAt != nil || receipt.Usage != nil || receipt.FirstCallUsage != nil || len(receipt.Tools) > 0 || len(receipt.Phases) > 0 {
				t.Receipt = &receipt
			}
			if t.Reason == "" {
				t.Reason = "执行终态未确认，等待对账"
			}
		} else {
			t.State, t.Receipt = receipt.State, &receipt
			if receipt.AcceptedAt != nil {
				if err := recordAcceptedInput(tx, events, &t, job, plan, receipt.NativeSessionID, *receipt.AcceptedAt); err != nil {
					return err
				}
			}
			if job.view.mode != originalProject && receipt.State == domain.RunSucceeded {
				changes, err = job.finishProjectView(ctx, tx, events, &t, edits)
				if err != nil {
					return err
				}
			}
			if receipt.Text != "" && receipt.State == domain.RunSucceeded && (plan.discussion == reviewOpinion || plan.discussion == privateDiscussion) {
				if err := s.finishPrivateOpinion(tx, events, t, plan.discussion); err != nil {
					return err
				}
			}
			followup := queuedDelegateTurn(job.wakeup.Reason) != ""
			if receipt.Text != "" && receipt.State == domain.RunSucceeded && t.CancelRequestedAt == nil && t.ReplyMessageID == "" && (!usesTaskLocalContext(job.wakeup.Reason) || followup) {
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
				if followup {
					if err := checkRunAuthorization(tx, job); err != nil {
						if !staleMessageRoute(err) {
							return err
						}
						current = false
					}
				}
				if job.wakeup.Reason == independentReply || plan.discussion != publicChat || followup {
					delivery, err := tx.Delivery(t.Scope, t.DeliveryID)
					if err != nil {
						return err
					}
					replyTo = delivery.MessageID
				}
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
							if err != nil {
								return err
							}
							if branch.TaskTurnID == "" && plan.discussion != openDiscussion {
								replyTo = branch.TriggerMessageID
							}
						}
					}
				}
				if current && discussing && plan.discussion == openDiscussion {
					replyTo, err = discussionReplySource(tx, t, replyTo)
					if err != nil {
						return err
					}
				}
				if current {
					message, err := recordReply(tx, events, t, job.subareaID, receipt.Text, replyTo)
					if err != nil {
						return err
					}
					t.ReplyMessageID = message.ID
					if followup {
						if err := linkTaskMessage(tx, t.Scope, t.TaskID, message.ID, t.MemberID, "delegate_answer"); err != nil {
							return err
						}
					}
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
		if err := confirmFeedbackReceipt(tx, events, t, plan, feedbackReports, acknowledged); err != nil {
			return err
		}
		if err := tx.UpdateTurn(t, job.turn.ClaimToken); err != nil {
			return err
		}
		unstarted := terminal && receipt.State == domain.RunNotStarted && t.AcceptedAt == nil && t.CancelRequestedAt == nil &&
			!changes.Partial && len(changes.Files) == 0 && len(job.repositories) == 0 && job.attempt.Worktree == nil && plan.request.NativeScope == nil
		safeRetry := job.executor == nil && unstarted && job.wakeup.RetryCount < 3
		retry := safeRetry && receipt.Provider != nil && (receipt.Provider.Outcome == domain.ModelNetworkFailure || receipt.Provider.Outcome == domain.ModelRateLimited)
		if terminal && receipt.Provider != nil && receipt.Provider.Outcome.Exhausted() {
			retry, err = s.finishRoute(tx, job, t, receipt, safeRetry)
			if err != nil {
				return err
			}
		}
		if retry {
			delay := time.Second * (1 << job.wakeup.RetryCount)
			jitter := rand.N(delay / 4)
			next := t.UpdatedAt.Add(delay + jitter)
			if err := requeueRunBatch(tx, events, t, domain.WakeupPending, &next); err != nil {
				return err
			}
		} else if err := updateAttempt(tx, t); err != nil {
			return err
		}
		if terminal {
			authorized := observedScope == nil || nativeChangesAuthorized(tx, job, *observedScope)
			if len(changes.Files) > 0 && authorized {
				changes.ReplyMessageID, changes.CreatedAt = t.ReplyMessageID, t.UpdatedAt
				if err := tx.InsertRunChanges(changes); err != nil {
					return err
				}
			}
			if authorized && len(job.artifacts.versions) > 0 && job.mayRecordArtifacts(tx, t) {
				if err := tx.InsertArtifactVersions(t, job.artifacts.versions); err != nil {
					return err
				}
			}
			for _, tree := range job.repositories {
				if err := saveWorktreeResult(tx, t, job.project, tree, tree.seal); err != nil {
					return err
				}
			}
			if receipt.State == domain.RunSucceeded || interruptedTree {
				if job.attempt.Worktree != nil && len(job.repositories) == 0 {
					if err := saveWorktreeResult(tx, t, job.project, job.worktreeRun, seal); err != nil {
						return err
					}
				}
				if authorTree.Pack.SHA256 != "" {
					if err := writeTerminalNativeVerificationTree(tx, t.Scope, authorTree); err != nil {
						return err
					}
				}
			}
			if !retry {
				if unstarted && replayableChatReceipt(job.wakeup, receipt) {
					if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: t.Scope, ActorID: domain.Platform, Type: "delivery_not_started",
						EntityType: "turn", EntityID: t.ID, Payload: auditPayload(t.DeliveryID), CreatedAt: t.UpdatedAt}); err != nil {
						return err
					}
				}
				if err := settleRunBatch(tx, events, t, domain.WakeupSettled); err != nil {
					return err
				}
				if err := settleDelegationBatches(tx, events, t, job.wakeup, t.State); err != nil {
					return err
				}
			}
			if err := finishArtifactFeedback(tx, t, plan, feedbackReports); err != nil {
				return err
			}
			if err := tx.ReleaseClaims(t.ID); err != nil {
				return err
			}
			if !retry {
				if err := settleExecutorSwitch(tx, events, t, job.wakeup); err != nil {
					return err
				}
				if err := completeTaskIfReady(tx, events, t.Scope, t.TaskID); err != nil {
					return err
				}
			}
			compact, err = s.automaticCompaction(tx, events, job, t, receipt, plan)
			if err != nil {
				return err
			}
		} else if err := settleExecutorSwitch(tx, events, t, job.wakeup); err != nil {
			return err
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
		if job.view.mode != originalProject && (finalState == domain.RunSucceeded && receipt.Reason == "" ||
			finalState == domain.RunNotStarted && receipt.AcceptedAt == nil) {
			job.view.remove()
		}
		s.events.FinishLiveActivity(job.turn.ID, finalState, finalReason)
		if s.cfg.ChannelNamer != nil && finalState == domain.RunSucceeded && job.turn.TaskID == "" && job.subareaID == "" {
			select {
			case s.namingWake <- struct{}{}:
			default:
			}
		}
		if job.liveChanges != nil {
			s.finishLiveWorkspaceChanges(ctx, job, finalState, changes)
		}
		if compact != nil {
			s.startCompaction(*compact)
		}
	}
	return err
}
