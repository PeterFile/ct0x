package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type structuredCompaction struct {
	request    *contextpack.SummaryRequest
	snapshot   contextpack.SummarySnapshot
	assignment domain.ID
	model      string
}

func (s *Service) compactWithSummary(ctx context.Context, session domain.Session) error {
	result := compactionAudit{State: domain.CompactionFailed, Mode: "structured"}
	if session.Route.AccountID != "" {
		return s.observeCompactionStop(ctx, session, result, "当前账号不支持结构化摘要，已保留原会话")
	}
	if s.cfg.SummaryGateway == nil {
		return s.observeCompactionStop(ctx, session, result, "结构化摘要服务尚未配置")
	}
	plan, err := view(ctx, s, func(r domain.Reader) (structuredCompaction, error) {
		current, err := currentCompaction(r, session)
		if err != nil {
			return structuredCompaction{}, err
		}
		if !sameCompactionContext(current, session) {
			return structuredCompaction{}, domain.PreconditionFailed
		}
		return prepareStructuredCompaction(r, current)
	})
	if err != nil {
		return s.observeCompactionStop(ctx, session, result, "无法核验已投递且当前获准的摘要来源")
	}
	if plan.request == nil {
		result.State = domain.CompactionReplaced
		err := s.recordCompaction(ctx, session, result, func(tx domain.Transaction, events *[]domain.Event, current domain.Session) error {
			if !sameCompactionContext(current, session) {
				return domain.PreconditionFailed
			}
			return replaceCompaction(tx, events, current, nil, "已建立独立会话并保留近期原文")
		})
		if errors.Is(err, domain.PreconditionFailed) {
			result.State = domain.CompactionFailed
			return s.observeCompactionStop(ctx, session, result, "压缩期间会话上下文已变化")
		}
		return err
	}

	requestID := compactionRequestID(session)
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	var process domain.ProcessIdentity
	var driver processDriver
	receipt, modelErr := s.cfg.SummaryGateway.Summarize(callCtx, SummaryModelRequest{
		ID: requestID, ProviderID: session.ProviderID, Model: plan.model, Prompt: plan.request.ModelInput(),
		Bind: func(event domain.ProviderEvent) error {
			if event.Process == nil || process.PID != 0 {
				return domain.PreconditionFailed
			}
			node, err := s.executionNode(s.defaultNode)
			if err != nil {
				return err
			}
			if err := s.bindCompactionProcess(callCtx, session, node, event, false); err != nil {
				return err
			}
			process, driver = *event.Process, processDriver{node: node, providerID: event.Selection.ID}
			return nil
		},
	})
	cancel()
	if driver.node != nil && !compactionProcessAbsent(ctx, driver.node.Transport, driver.providerID, process) {
		result.State = domain.CompactionRequested
		return s.observeCompactionStop(ctx, session, result, "结构化摘要进程退出未获证实，需对账")
	}
	if receipt.RequestID != requestID {
		result.State = domain.CompactionRequested
		return s.observeCompactionStop(ctx, session, result, "未收到对应本次结构化摘要请求的终态，可建立替代会话")
	}
	result.ProviderID, result.Model, result.Accounting = receipt.ProviderID, receipt.Model, receipt.Accounting
	if receipt.State == domain.CompactionFailed {
		return s.observeCompactionStop(ctx, session, result, "结构化摘要服务未完成本次请求")
	}
	if modelErr != nil || receipt.State != domain.CompactionCompleted {
		result.State = domain.CompactionRequested
		return s.observeCompactionStop(ctx, session, result, "结构化摘要终态未知，可建立替代会话")
	}
	if receipt.Process != process || driver.providerID != "" && receipt.ProviderID != driver.providerID {
		result.State = domain.CompactionRequested
		return s.observeCompactionStop(ctx, session, result, "结构化摘要终态未匹配已登记进程，需对账")
	}
	if driver.node != nil {
		result.Trust = domain.OSKernelSandbox
	}
	summary, err := plan.request.BindProposal(receipt.Proposal)
	if err != nil {
		return s.observeCompactionStop(ctx, session, result, "模型摘要未通过来源和结构核验")
	}

	result.State = domain.CompactionReplaced
	err = s.recordCompaction(ctx, session, result, func(tx domain.Transaction, events *[]domain.Event, current domain.Session) error {
		if !sameCompactionContext(current, session) {
			return domain.PreconditionFailed
		}
		evidence, err := verifyCompactionAuthority(tx, current, plan.snapshot, plan.assignment, summary.SourceRefs())
		if err != nil {
			return err
		}
		if err := contextpack.VerifySummary(summary, plan.snapshot, evidence); err != nil {
			return err
		}
		return replaceCompaction(tx, events, current, summary, "已建立含可回查摘要的独立会话")
	})
	if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) ||
		errors.Is(err, domain.PreconditionFailed) || errors.Is(err, contextpack.ErrInvalid) {
		result.State = domain.CompactionFailed
		return s.observeCompactionStop(ctx, session, result, "摘要生成期间授权或来源已变化")
	}
	return err
}

func prepareStructuredCompaction(r domain.Reader, session domain.Session) (structuredCompaction, error) {
	lane, err := compactionCandidates(r, session)
	if err != nil {
		return structuredCompaction{}, err
	}
	if len(lane.Sources) == 0 {
		return structuredCompaction{}, domain.PreconditionFailed
	}
	authority, err := compactionAuthority(r, session, lane.TaskID, lane.TaskRevision, lane.AssignmentID)
	if err != nil {
		return structuredCompaction{}, err
	}
	evidence, err := exactSummaryEvidence(r, session, lane.TaskID, lane.TaskRevision, lane.Sources, false)
	if err != nil {
		return structuredCompaction{}, err
	}
	if len(evidence) == 0 {
		return structuredCompaction{}, domain.PreconditionFailed
	}
	previous, _, priorEvidence, err := readStructuredSummary(r, session, lane.TaskID, lane.TaskRevision, lane.AssignmentID)
	if err != nil {
		return structuredCompaction{}, err
	}
	if len(evidence) <= compactionRecentMessages {
		return noNewCompactionSources(previous)
	}
	pending, err := pendingCompactionSources(r, session.Scope, lane.TaskID, lane.TaskRevision)
	if err != nil {
		return structuredCompaction{}, err
	}
	evidence = evidence[:len(evidence)-compactionRecentMessages]
	evidence = slices.DeleteFunc(evidence, func(row contextpack.SummaryEvidence) bool {
		kind := row.Message.SourceKind
		return pending[row.Message.ID] || kind == domain.SourcePlatform || kind == domain.SourcePolicy
	})
	if len(evidence) == 0 {
		return noNewCompactionSources(previous)
	}

	snapshot := contextpack.SummarySnapshot{Scope: session.Scope, TaskID: lane.TaskID, TaskRevision: lane.TaskRevision,
		SessionID: session.ID, Generation: string(compactionRequestID(session)), ContextRevision: compactionContextRevision(session),
		AuthorityRevision: authority}
	if previous != nil {
		snapshot.PriorAnchor = previous.CoverageAnchor
		if evidence[len(evidence)-1].Message.Sequence <= snapshot.PriorAnchor.Sequence {
			return noNewCompactionSources(previous)
		}
		evidence = append(evidence, priorEvidence...)
		slices.SortStableFunc(evidence, func(a, b contextpack.SummaryEvidence) int { return messageOrder(a.Message, b.Message) })
		evidence = slices.CompactFunc(evidence, func(a, b contextpack.SummaryEvidence) bool { return a.Message.ID == b.Message.ID })
	}
	evidence = evidence[max(0, len(evidence)-compactionMaxSources):]
	request, err := contextpack.PrepareSummary(snapshot, evidence)
	var budget *contextpack.BudgetError
	for errors.As(err, &budget) && len(evidence) > 1 {
		evidence = evidence[len(evidence)/2:]
		request, err = contextpack.PrepareSummary(snapshot, evidence)
	}
	if err != nil {
		return structuredCompaction{}, err
	}
	member, err := r.Member(session.Scope, session.MemberID)
	if err != nil {
		return structuredCompaction{}, err
	}
	return structuredCompaction{request: request, snapshot: snapshot, assignment: lane.AssignmentID, model: member.Model}, nil
}

func noNewCompactionSources(previous *contextpack.Summary) (structuredCompaction, error) {
	if previous != nil {
		return structuredCompaction{}, domain.PreconditionFailed
	}
	return structuredCompaction{}, nil
}

func pendingCompactionSources(r domain.Reader, scope domain.Scope, taskID domain.ID, revision int64) (map[domain.ID]bool, error) {
	pending := make(map[domain.ID]bool)
	if taskID == "" {
		return pending, nil
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.WorkInputs(scope, taskID, q)
		if err != nil {
			return nil, err
		}
		for _, input := range page.Items {
			if input.SourceMessageID != "" && input.TaskRevision == revision && input.Status == "pending" {
				pending[input.SourceMessageID] = true
			}
		}
		if page.NextCursor == "" {
			return pending, nil
		}
		q.Before = page.NextCursor
	}
}

func verifyCompactionAuthority(r domain.Reader, session domain.Session, snapshot contextpack.SummarySnapshot,
	assignment domain.ID, sources []contextpack.Source) ([]contextpack.SummaryEvidence, error) {
	if snapshot.SessionID != session.ID || snapshot.Scope != session.Scope ||
		snapshot.ContextRevision != compactionContextRevision(session) || snapshot.Generation != string(compactionRequestID(session)) {
		return nil, domain.PreconditionFailed
	}
	authority, err := compactionAuthority(r, session, snapshot.TaskID, snapshot.TaskRevision, assignment)
	if err != nil {
		return nil, err
	}
	if authority != snapshot.AuthorityRevision {
		return nil, domain.Forbidden
	}
	pending, err := pendingCompactionSources(r, session.Scope, snapshot.TaskID, snapshot.TaskRevision)
	if err != nil {
		return nil, err
	}
	for _, source := range sources {
		if pending[source.ID] {
			return nil, domain.PreconditionFailed
		}
	}
	return exactSummaryEvidence(r, session, snapshot.TaskID, snapshot.TaskRevision, sources, true)
}

func compactionContextRevision(session domain.Session) string {
	if session.ContextRevision == "" {
		return hash("会话未保存原生上下文修订")
	}
	return session.ContextRevision
}

func saveReplacementSummary(replacement *domain.Session, summary *contextpack.Summary) error {
	if summary == nil {
		return nil
	}
	data, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	replacement.CompactionSummaryJSON = string(data)
	replacement.CompactedThroughSequence = summary.CoverageAnchor.Sequence
	replacement.CompactedThroughMessageID = summary.CoverageAnchor.ID
	return nil
}

func recoverySummary(r domain.Reader, session domain.Session) (*contextpack.Summary, error) {
	prior, err := decodeSessionSummary(session)
	if err != nil || prior == nil || prior.Version != contextpack.StructuredSummaryVersion {
		return nil, err
	}
	binding := prior.Binding.Snapshot
	var assignment domain.ID
	if binding.TaskID != "" {
		task, err := r.Task(session.Scope, binding.TaskID)
		if errors.Is(err, domain.NotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if task.Assignment == nil {
			return nil, nil
		}
		assignment = task.Assignment.ID
	}
	summary, _, _, err := readStructuredSummary(r, session, binding.TaskID, binding.TaskRevision, assignment)
	return summary, err
}

func readStructuredSummary(r domain.Reader, session domain.Session, taskID domain.ID, taskRevision int64,
	assignment domain.ID) (*contextpack.Summary, *contextpack.SummarySnapshot, []contextpack.SummaryEvidence, error) {
	summary, err := decodeSessionSummary(session)
	if err != nil || summary == nil || summary.Version != contextpack.StructuredSummaryVersion {
		return nil, nil, nil, err
	}
	binding := summary.Binding.Snapshot
	if binding.TaskID != taskID || binding.TaskRevision != taskRevision || session.ResumedFromID == "" {
		return nil, nil, nil, nil
	}
	if session.ResumedFromID != binding.SessionID {
		parent, err := r.Session(session.Scope, session.ResumedFromID)
		if errors.Is(err, domain.NotFound) {
			return nil, nil, nil, nil
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if parent.CompactionState != domain.CompactionReplaced || parent.MemberID != session.MemberID ||
			parent.ProviderID != session.ProviderID || parent.CompactionSummaryJSON != session.CompactionSummaryJSON {
			return nil, nil, nil, nil
		}
	}
	sourceSession, err := r.Session(session.Scope, binding.SessionID)
	if errors.Is(err, domain.NotFound) {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if sourceSession.CompactionState != domain.CompactionReplaced || sourceSession.MemberID != session.MemberID ||
		sourceSession.ProviderID != session.ProviderID {
		return nil, nil, nil, nil
	}
	evidence, err := verifyCompactionAuthority(r, sourceSession, binding, assignment, summary.SourceRefs())
	if errors.Is(err, domain.NotFound) || errors.Is(err, domain.Forbidden) || errors.Is(err, domain.PreconditionFailed) {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if err := contextpack.VerifySummary(summary, binding, evidence); err != nil {
		return nil, nil, nil, nil
	}
	return summary, &binding, evidence, nil
}
