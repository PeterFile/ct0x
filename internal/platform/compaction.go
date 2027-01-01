package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type SummaryModelRequest struct {
	ID         domain.ID
	ProviderID string
	Model      string
	Prompt     []byte
	Bind       func(domain.ProviderEvent) error
}

type SummaryModelReceipt struct {
	RequestID  domain.ID
	State      domain.CompactionState
	Process    domain.ProcessIdentity
	ProviderID string
	Model      string
	Proposal   []byte
	Accounting *domain.InferenceAccounting
}

type SummaryGateway interface {
	Summarize(context.Context, SummaryModelRequest) (SummaryModelReceipt, error)
}

type sessionCompaction struct {
	session     domain.Session
	probeNative bool
}

func (s *Service) CompactSession(ctx context.Context, scope domain.Scope, id domain.ID, m domain.Mutation) (domain.Session, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed || s.runtime == nil {
		return domain.Session{}, domain.Unavailable
	}
	s.executionAdmission.Lock()
	defer s.executionAdmission.Unlock()
	var queued *sessionCompaction
	session, err := mutateScope(ctx, s, "compact_session:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Session, error) {
		current, err := tx.Session(scope, id)
		if err != nil {
			return current, err
		}
		active, err := checkCompactionSession(tx, current)
		if err != nil {
			return current, err
		}
		if current.CompactionState == domain.CompactionRequested {
			return current, domain.Conflict
		}
		if current.NativeSessionID == "" && current.DeliveredThroughSequence == 0 && current.CompactionSummaryJSON == "" {
			if err := requestCompaction(tx, events, &current, domain.CompactionManual); err != nil {
				return current, err
			}
			if err := replaceCompaction(tx, events, current, nil, "已建立独立会话并保留原记录"); err != nil {
				return current, err
			}
			return tx.Session(scope, id)
		}
		if current.NativeSessionID == "" && s.cfg.SummaryGateway == nil {
			return current, domain.Problem{Code: domain.Unavailable, Message: "结构化摘要服务尚未配置"}
		}
		if err := s.checkRunCapacity(tx, active); err != nil {
			if errors.Is(err, domain.Unavailable) {
				err = domain.Problem{Code: domain.Unavailable, Message: "当前执行名额已满，暂不能压缩会话"}
			}
			return current, err
		}
		if err := requestCompaction(tx, events, &current, domain.CompactionManual); err != nil {
			return current, err
		}
		queued = &sessionCompaction{session: current, probeNative: true}
		return current, nil
	})
	if err != nil {
		return session, err
	}
	if queued == nil {
		return view(ctx, s, func(r domain.Reader) (domain.Session, error) { return r.Session(scope, id) })
	}
	s.activeCompactions++
	s.startCompaction(*queued)
	return session, nil
}

func (s *Service) RecoverCompaction(ctx context.Context, scope domain.Scope, id domain.ID, m domain.Mutation) (domain.Session, error) {
	return mutate(ctx, s, "recover_compaction:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Session, error) {
		session, err := tx.Session(scope, id)
		if err != nil || session.CompactionState == domain.CompactionReplaced {
			return session, err
		}
		if session.CompactionState != domain.CompactionRequested || session.CompactionError == "" {
			return session, domain.PreconditionFailed
		}
		if _, err := checkCompactionSession(tx, session); err != nil {
			return session, err
		}
		launches, err := tx.CompactionProcessEvents(session.Scope, compactionRequestID(session))
		if err != nil {
			return session, err
		}
		for _, launch := range launches {
			var bound compactionLaunch
			if json.Unmarshal(launch.Payload, &bound) != nil || !s.compactionLaunchStopped(ctx, bound) {
				return session, domain.Problem{Code: domain.Conflict, Message: "压缩进程退出未获证实，暂不能建立替代会话"}
			}
		}
		prior, err := recoverySummary(tx, session)
		if err != nil {
			return session, err
		}
		if err := replaceCompaction(tx, events, session, prior, "压缩终态未知，已建立独立会话并保留原记录"); err != nil {
			return session, err
		}
		return tx.Session(scope, id)
	})
}

func checkCompactionSession(r domain.Reader, session domain.Session) (int, error) {
	latest, err := r.MemberSession(session.Scope, session.MemberID, session.TaskID)
	if err != nil {
		return 0, err
	}
	if latest.ID != session.ID || latest.ArchivedAt != nil {
		return 0, domain.Conflict
	}
	active, err := r.ActiveTurns()
	if err != nil {
		return 0, err
	}
	for _, turn := range active {
		if turn.MemberID == session.MemberID && turn.Scope == session.Scope && turn.TaskID == session.TaskID {
			return 0, domain.Conflict
		}
	}
	return occupiedSlots(active), nil
}

func requestCompaction(tx domain.Transaction, events *[]domain.Event, session *domain.Session, trigger domain.CompactionTrigger) error {
	before, err := currentSessionWindow(tx, *session)
	if err != nil {
		return err
	}
	at := now()
	session.CompactionRequestedAt, session.UpdatedAt, session.CompactionState = &at, at, domain.CompactionRequested
	session.CompactionCompletedAt, session.CompactionError = nil, ""
	if err := tx.SaveSession(*session); err != nil {
		return err
	}
	emit(events, domain.EventSession, session.Scope, session.ID)
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: session.Scope, ActorID: domain.Platform,
		Type: "session_compaction_requested", EntityType: "session", EntityID: session.ID,
		Payload: auditPayload(compactionAudit{RequestID: compactionRequestID(*session), State: domain.CompactionRequested, Trigger: trigger, Before: before}), CreatedAt: at})
}

func replaceCompaction(tx domain.Transaction, events *[]domain.Event, current domain.Session, summary *contextpack.Summary, reason string) error {
	at := now()
	current.CompactionState, current.UpdatedAt, current.CompactionCompletedAt = domain.CompactionReplaced, at, &at
	current.CompactionError = reason
	replacement := domain.Session{ID: newID(), Scope: current.Scope, MemberID: current.MemberID, TaskID: current.TaskID, ProviderID: current.ProviderID, Route: current.Route,
		Generation: current.Generation + 1, ResumedFromID: current.ID, CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
	if err := saveReplacementSummary(&replacement, summary); err != nil {
		return err
	}
	if err := tx.SaveSession(replacement); err != nil {
		return err
	}
	if err := tx.SaveSession(current); err != nil {
		return err
	}
	emit(events, domain.EventSession, current.Scope, current.ID)
	emit(events, domain.EventSession, current.Scope, replacement.ID)
	return nil
}

func compactionRequestID(session domain.Session) domain.ID {
	if session.CompactionRequestedAt == nil {
		return ""
	}
	return domain.ID(hash(string(session.ID) + "\n" + session.CompactionRequestedAt.UTC().Format(time.RFC3339Nano)))
}

func currentCompaction(r domain.Reader, original domain.Session) (domain.Session, error) {
	current, err := r.Session(original.Scope, original.ID)
	if err != nil {
		return current, err
	}
	if current.CompactionState != domain.CompactionRequested || current.CompactionError != "" ||
		compactionRequestID(original) == "" || compactionRequestID(current) != compactionRequestID(original) {
		return current, domain.PreconditionFailed
	}
	if _, err := checkCompactionSession(r, current); err != nil {
		return current, err
	}
	return current, nil
}

func sameCompactionContext(current, original domain.Session) bool {
	return current.Route == original.Route && current.NativeSessionID == original.NativeSessionID &&
		current.ContextRevision == original.ContextRevision && current.BotRosterJSON == original.BotRosterJSON
}

func contextGeneration(session domain.Session, revision string) string {
	var completed string
	if session.CompactionCompletedAt != nil {
		completed = session.CompactionCompletedAt.UTC().Format(time.RFC3339Nano)
	}
	return hash(string(session.ID) + "\n" + revision + "\n" + completed)
}

func (s *Service) startCompaction(job sessionCompaction) {
	s.wg.Go(func() {
		defer func() {
			s.executionAdmission.Lock()
			s.activeCompactions--
			s.executionAdmission.Unlock()
			s.wakeScheduler()
		}()
		if err := s.compact(s.runtime, job); err != nil && !errors.Is(err, domain.PreconditionFailed) {
			slog.Error("会话压缩回执落盘失败", "session_id", job.session.ID, "error", err)
		}
	})
}

type compactionAudit struct {
	Trigger    domain.CompactionTrigger    `json:"trigger,omitempty"`
	Before     *domain.SessionWindow       `json:"before,omitempty"`
	FirstAfter *domain.SessionWindow       `json:"first_after,omitempty"`
	RequestID  domain.ID                   `json:"request_id"`
	State      domain.CompactionState      `json:"state"`
	Mode       string                      `json:"mode,omitempty"`
	Trust      domain.TrustLevel           `json:"trust,omitempty"`
	ProviderID string                      `json:"provider_id,omitempty"`
	Model      string                      `json:"model,omitempty"`
	Accounting *domain.InferenceAccounting `json:"accounting,omitempty"`
}

func (s *Service) recordCompaction(ctx context.Context, session domain.Session, result compactionAudit,
	settle func(domain.Transaction, *[]domain.Event, domain.Session) error) error {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.update(saveCtx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, err := currentCompaction(tx, session)
		if err != nil {
			return err
		}
		if err := settle(tx, events, current); err != nil {
			return err
		}
		result.RequestID = compactionRequestID(current)
		return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: current.Scope, ActorID: domain.Platform,
			Type: "session_compaction_result", EntityType: "session", EntityID: current.ID,
			Payload: auditPayload(result), CreatedAt: now()})
	})
}

func (s *Service) observeCompactionStop(ctx context.Context, session domain.Session, result compactionAudit, reason string) error {
	return s.recordCompaction(ctx, session, result, func(tx domain.Transaction, events *[]domain.Event, current domain.Session) error {
		current.CompactionState, current.UpdatedAt, current.CompactionError = result.State, now(), reason
		emit(events, domain.EventSession, current.Scope, current.ID)
		return tx.SaveSession(current)
	})
}

func (s *Service) compact(ctx context.Context, job sessionCompaction) error {
	session := job.session
	var member domain.Member
	var project domain.Project
	var route domain.ExecutionRoute
	var prefix, nativePolicy string
	var currentRoster bool
	err := s.read(ctx, func(r domain.Reader) error {
		current, err := currentCompaction(r, session)
		if err != nil {
			return err
		}
		if !sameCompactionContext(current, session) {
			return domain.PreconditionFailed
		}
		member, err = r.Member(session.Scope, session.MemberID)
		if err != nil {
			return err
		}
		if member.Status != domain.MemberActive {
			return domain.Forbidden
		}
		project, err = r.Project(session.ProjectID)
		if err != nil {
			return err
		}
		node, err := s.executionNode(project.NodeID)
		if err != nil {
			return err
		}
		route, err = s.compactionRoute(r, node, member, session)
		if err != nil || !sessionMatchesRoute(session, route) {
			return domain.PreconditionFailed
		}
		if session.NativeSessionID != "" {
			_, err := currentBotRoster(r, session.Scope, member.BotID, session.BotRosterJSON)
			if err != nil && err != staleBotRoster {
				return err
			}
			currentRoster = err == nil
		}
		prefix = toolRevisionPrefix(member)
		p, err := policy(r, session.Scope)
		nativePolicy = hash(string(auditPayload(p)))
		return err
	})
	if err != nil {
		return s.observeCompactionStop(ctx, session, compactionAudit{State: domain.CompactionFailed}, "无法再次核验压缩授权")
	}
	node, err := s.scopedExecutionNode(ctx, session.ProjectID)
	if err != nil {
		return s.observeCompactionStop(ctx, session, compactionAudit{State: domain.CompactionFailed}, "原执行节点不可用")
	}
	if !currentRoster || !strings.HasPrefix(strings.TrimPrefix(session.ContextRevision, "compacted:"), prefix) ||
		(!job.probeNative && !s.nodeProviderStatus(node, session.ProviderID).Capabilities.Compact) {
		return s.compactWithSummary(ctx, session)
	}
	var dir string
	if project.RootPath == "" {
		dir, err = s.ensureProjectWorkDir(project)
	} else {
		dir = filepath.Join(s.cfg.DataDir, "execution", string(session.ID))
		err = os.MkdirAll(dir, 0700)
	}
	if err != nil {
		return s.observeCompactionStop(ctx, session, compactionAudit{State: domain.CompactionFailed}, "无法建立压缩运行目录")
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	kernel, _ := node.Transport.(domain.OrdinaryKernelProvider)
	ordinaryKernel := kernel != nil && kernel.OrdinaryKernelRun(session.ProviderID)
	gated, _ := node.Transport.(domain.GatedLaunchProvider)
	requireBinding := ordinaryKernel || gated != nil && gated.GatesLaunch(session.ProviderID)
	var process domain.ProcessIdentity
	var selection domain.ProviderSelection
	var bind func(domain.ProviderEvent) error
	if requireBinding {
		bootID := s.nodeLaunchBootID(node)
		bind = func(event domain.ProviderEvent) error {
			if event.Process == nil {
				return nil
			}
			if process.PID != 0 || !event.Selection.Bound() || event.Selection.ID != session.ProviderID ||
				bootID != "" && event.Process.BootID != bootID {
				return domain.PreconditionFailed
			}
			if err := s.bindCompactionProcess(callCtx, session, node, event, true); err != nil {
				return err
			}
			process, selection = *event.Process, event.Selection
			return nil
		}
	}
	request := domain.RunRequest{SessionID: session.ID, NativeSessionID: session.NativeSessionID,
		ContextGeneration: string(compactionRequestID(session)), PromptCacheKey: string(session.ID), CWD: dir,
		Trust: domain.TrustedLocal, OrdinaryKernel: ordinaryKernel, BindCompaction: bind}
	s.bindRoute(&request, route)
	if node.ID == s.defaultNode {
		var writable []string
		if request.AccountHome != "" {
			writable = append(writable, request.AccountHome)
		}
		request.Boundary = s.buildRunBoundary(project, dir, nil, writable)
	}
	receipt, compactErr := node.Transport.Compact(callCtx, request)
	cancel()
	if process.PID != 0 && !compactionProcessAbsent(ctx, node.Transport, selection.ID, process) {
		return s.observeCompactionStop(ctx, session, compactionAudit{State: domain.CompactionRequested, Mode: "native"},
			"原生压缩进程退出未获证实，需对账")
	}
	if requireBinding && !matchesCompactionLaunch(receipt, process, selection) {
		return s.observeCompactionStop(ctx, session, compactionAudit{State: domain.CompactionRequested, Mode: "native"},
			"原生压缩回执与已登记的进程不符，需对账")
	}
	if receipt.State == domain.CompactionFailed && receipt.NativeSessionID == session.NativeSessionID {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		err := s.update(saveCtx, func(tx domain.Transaction, _ *[]domain.Event) error {
			if _, err := currentCompaction(tx, session); err != nil {
				return err
			}
			return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: session.Scope, ActorID: domain.Platform,
				Type: "native_compaction_failed", EntityType: "session", EntityID: session.ID, CreatedAt: now(),
				Payload: auditPayload(compactionAudit{RequestID: compactionRequestID(session), State: receipt.State, Mode: "native", Accounting: receipt.Accounting})})
		})
		if err != nil {
			return err
		}
		return s.compactWithSummary(ctx, session)
	}
	if compactErr != nil || receipt.State != domain.CompactionCompleted || receipt.NativeSessionID != session.NativeSessionID {
		return s.observeCompactionStop(ctx, session, compactionAudit{State: domain.CompactionRequested, Mode: "native"},
			"未收到可核验的原生压缩终态，可建立替代会话")
	}
	if receipt.Provider != nil {
		evidence := *receipt.Provider
		receipt.Provider = &evidence
		if ordinaryKernel {
			receipt.Provider.Trust = domain.OSKernelSandbox
		} else if evidence.Trust == domain.OSKernelSandbox {
			receipt.Provider.Trust = domain.TrustedLocal
		}
	}
	return s.completeNativeCompaction(ctx, session, receipt, prefix, nativePolicy, route.Model)
}

func matchesCompactionLaunch(receipt domain.CompactionReceipt, process domain.ProcessIdentity, selection domain.ProviderSelection) bool {
	if receipt.State == domain.CompactionFailed && receipt.Process == (domain.ProcessIdentity{}) && receipt.Provider == nil {
		return true
	}
	if process.PID == 0 || receipt.Process != process {
		return false
	}
	if receipt.Provider == nil {
		return receipt.State == domain.CompactionFailed
	}
	return receipt.Provider.Selection == selection
}

func (s *Service) completeNativeCompaction(ctx context.Context, session domain.Session, receipt domain.CompactionReceipt, prefix, policyRevision, model string) error {
	result := compactionAudit{State: domain.CompactionCompleted, Mode: "native", Accounting: receipt.Accounting}
	if receipt.Provider != nil {
		result.Trust = receipt.Provider.Trust
	}
	err := s.recordCompaction(ctx, session, result, func(tx domain.Transaction, events *[]domain.Event, current domain.Session) error {
		member, err := tx.Member(current.Scope, current.MemberID)
		if err != nil {
			return err
		}
		if _, err := currentBotRoster(tx, current.Scope, member.BotID, current.BotRosterJSON); err != nil {
			if err == staleBotRoster {
				return domain.Forbidden
			}
			return err
		}
		p, err := policy(tx, current.Scope)
		if err != nil {
			return err
		}
		node, err := s.projectExecutionNode(tx, current.ProjectID)
		if err != nil {
			return err
		}
		route, err := s.compactionRoute(tx, node, member, current)
		if err != nil || !sameCompactionContext(current, session) || toolRevisionPrefix(member) != prefix ||
			member.Status != domain.MemberActive || route.ProviderID != current.ProviderID ||
			route.Model != model || hash(string(auditPayload(p))) != policyRevision {
			return domain.Forbidden
		}
		at := now()
		current.CompactionState, current.UpdatedAt, current.CompactionCompletedAt = domain.CompactionCompleted, at, &at
		current.ContextRevision = "compacted:" + strings.TrimPrefix(current.ContextRevision, "compacted:")
		if err := tx.SaveSession(current); err != nil {
			return err
		}
		emit(events, domain.EventSession, current.Scope, current.ID)
		if receipt.Provider != nil && receipt.Provider.Selection.ID == current.ProviderID {
			return observeProvider(tx, events, *receipt.Provider, domain.AdapterCapabilities{Compact: true})
		}
		return nil
	})
	if errors.Is(err, domain.Forbidden) {
		return s.observeCompactionStop(ctx, session, compactionAudit{State: domain.CompactionRequested, Mode: "native", Accounting: receipt.Accounting},
			"原生压缩期间授权已变化，可建立替代会话")
	}
	return err
}

func compactionProcessAbsent(ctx context.Context, provider domain.ExecutionTransport, providerID string, process domain.ProcessIdentity) bool {
	if !validCompactionProcess(process) {
		return false
	}
	state, err := provider.Inspect(ctx, providerID, process)
	return err == nil && state == domain.ProcessAbsent
}

func validCompactionProcess(process domain.ProcessIdentity) bool {
	return process.PID > 1 && process.PGID == process.PID && process.BootID != "" && process.StartedAt != ""
}

type compactionLaunch struct {
	NodeID     domain.ExecutionNodeID `json:"node_id"`
	ProviderID string                 `json:"provider_id,omitempty"`
	Process    domain.ProcessIdentity `json:"process"`
}

func (s *Service) compactionLaunchStopped(ctx context.Context, launch compactionLaunch) bool {
	node, err := s.executionNode(launch.NodeID)
	if err != nil || !validCompactionProcess(launch.Process) {
		return false
	}
	if gated, ok := node.Transport.(domain.GatedLaunchProvider); ok {
		boot, err := gated.LaunchBootID()
		if err == nil && boot != "" && boot != launch.Process.BootID {
			return true
		}
	}
	return compactionProcessAbsent(ctx, node.Transport, launch.ProviderID, launch.Process)
}

func (s *Service) bindCompactionProcess(ctx context.Context, session domain.Session, node *executionNode, event domain.ProviderEvent, native bool) error {
	if event.Process == nil || !validCompactionProcess(*event.Process) {
		return domain.PreconditionFailed
	}
	launch := compactionLaunch{NodeID: node.ID, ProviderID: event.Selection.ID, Process: *event.Process}
	state, err := node.Transport.Inspect(ctx, launch.ProviderID, launch.Process)
	if err != nil {
		return err
	}
	if state != domain.ProcessMatching {
		return domain.PreconditionFailed
	}
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		current, err := currentCompaction(tx, session)
		if err != nil {
			return err
		}
		if !sameCompactionContext(current, session) {
			return domain.PreconditionFailed
		}
		if native {
			member, err := tx.Member(current.Scope, current.MemberID)
			if err != nil {
				return err
			}
			if _, err := currentBotRoster(tx, current.Scope, member.BotID, current.BotRosterJSON); err != nil {
				return err
			}
		}
		return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: session.Scope, ActorID: domain.Platform,
			Type: "session_compaction_process_bound", EntityType: "compaction_process", EntityID: compactionRequestID(current),
			Payload: auditPayload(launch), CreatedAt: now()})
	})
}
