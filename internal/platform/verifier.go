package platform

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const verifierPrefix = domain.VerifierWakeupPrefix
const verifierKind = "成员独立验证"

func (s *Service) verifierMCPURL() string {
	base, ok := strings.CutSuffix(s.cfg.MCPURL, domain.MemberMCPPath)
	if !ok || base == "" {
		return ""
	}
	return base + domain.VerifierMCPPath
}

type verificationWork struct {
	task       domain.TaskDetails
	policy     domain.Policy
	request    domain.Verification
	submission domain.Submission
	artifacts  map[domain.ArtifactRef]domain.ArtifactVersion
	tree       *domain.NativeVerificationTree
}

type verificationContext struct {
	taskPromptText
	ConfirmedState []domain.ThreadFact     `json:"confirmed_state,omitempty"`
	WorkInputs     []verificationWorkInput `json:"work_inputs,omitempty"`
}

type taskPromptText struct {
	Title              string      `json:"title,omitempty"`
	Description        string      `json:"description,omitempty"`
	Acceptance         string      `json:"acceptance,omitempty"`
	DescriptionSources []domain.ID `json:"description_sources,omitempty"`
	AcceptanceSourceID domain.ID   `json:"acceptance_source_id,omitempty"`
	acceptanceSequence int64
	includeDescription bool
	parentTaskID       domain.ID
}

type verificationWorkInput struct {
	SourceMessageID domain.ID `json:"source_message_id"`
	SourceSequence  int64     `json:"source_sequence"`
	Content         string    `json:"content"`
}

func loadVerificationContext(r domain.Reader, scope domain.Scope, task domain.TaskDetails, sub domain.Submission) (verificationContext, error) {
	var out verificationContext
	text, err := loadTaskPromptText(r, scope, task)
	if err != nil {
		return out, err
	}
	out.taskPromptText = text
	for _, taskID := range []domain.ID{"", task.ID} {
		facts, err := r.ThreadState(scope, taskID)
		if err != nil {
			return out, err
		}
		for _, fact := range facts {
			if (fact.Kind != domain.ThreadConstraint && fact.Kind != domain.ThreadDecision) ||
				(taskID != "" && fact.TaskRevision != sub.TaskRevision) {
				continue
			}
			source, err := verificationUserSource(r, scope, fact.SourceMessageID)
			if err != nil {
				return out, err
			}
			if source.ID != "" {
				out.ConfirmedState = append(out.ConfirmedState, fact)
			}
		}
	}
	seal, err := r.SubmissionSealSequence(scope, sub.ID)
	if err != nil {
		return out, err
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		inputs, err := r.WorkInputs(scope, sub.TaskID, q)
		if err != nil {
			return out, err
		}
		for _, input := range inputs.Items {
			if input.TaskRevision != sub.TaskRevision || input.AssignmentID != task.Assignment.ID {
				continue
			}
			source, err := verificationUserSource(r, scope, input.SourceMessageID)
			if err != nil {
				return out, err
			}
			if source.ID == "" {
				continue
			}
			if seal == 0 {
				return out, domain.Problem{Code: domain.PreconditionFailed, Message: "无法确认此提交封存时的补充输入。请按当前要求重新提交后再安排独立验证。"}
			}
			if source.Sequence < seal {
				out.WorkInputs = append(out.WorkInputs, verificationWorkInput{SourceMessageID: source.ID, SourceSequence: source.Sequence, Content: input.Content})
			}
		}
		if inputs.NextCursor == "" {
			slices.SortFunc(out.WorkInputs, func(a, b verificationWorkInput) int { return cmp.Compare(b.SourceSequence, a.SourceSequence) })
			return out, nil
		}
		q.Before = inputs.NextCursor
	}
}

func loadTaskPromptText(r domain.Reader, scope domain.Scope, task domain.TaskDetails) (out taskPromptText, err error) {
	if scope.ThreadID != task.ThreadID {
		return out, nil
	}
	origin, err := r.TaskTextOrigin(scope, task.ID)
	if errors.Is(err, domain.NotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if origin.ApprovedDraft || (origin.AuthorityKind == domain.ExplicitAuthority && origin.MessageID == "") {
		return taskPromptText{Title: task.Title, Description: task.Description, Acceptance: task.Acceptance}, nil
	}
	request, err := verificationSource(r, scope, origin.MessageID)
	if err != nil || request.ID == "" {
		return out, err
	}
	switch {
	case origin.Preparation && request.SourceKind == domain.SourceMember:
		return taskPromptText{Title: task.Title, Description: origin.PreparationDescription, Acceptance: task.Acceptance,
			parentTaskID: origin.ParentTaskID}, nil
	case origin.AuthorityKind == domain.RepairAuthority && request.SourceKind == domain.SourcePolicy && request.SenderID == domain.LocalUser:
		return repairTaskPromptText(r, scope, task, origin.MandateID, request)
	case request.SourceKind == domain.SourceUser && request.SenderID == domain.LocalUser:
		return chatTaskPromptText(r, scope, request, origin.TaskTextSources)
	case origin.AuthorityKind == domain.PolicyAuthority && request.SourceKind == domain.SourceMember:
		return taskPromptText{Title: task.Title, Description: request.Content, Acceptance: task.Acceptance, DescriptionSources: []domain.ID{request.ID}, includeDescription: true}, nil
	}
	return out, nil
}

func chatTaskPromptText(r domain.Reader, scope domain.Scope, request domain.Message, sources domain.TaskTextSources) (taskPromptText, error) {
	out := taskPromptText{Title: taskRouteTitle(request.Content), Description: request.Content, Acceptance: chatAcceptanceDefault,
		DescriptionSources: []domain.ID{request.ID}}
	goal, err := verificationSource(r, scope, sources.ObjectiveMessageID)
	if err == nil && goal.ID != "" && sources.GoalSummary != "" {
		var revision int64
		goal, revision, err = currentTaskTextSource(r, request, goal.ID)
		if errors.Is(err, domain.PreconditionFailed) || (err == nil && revision != sources.ObjectiveRevision) {
			goal, err = domain.Message{}, nil
		}
	}
	if err != nil {
		return out, err
	}
	if (goal.SourceKind == domain.SourceUser && goal.SenderID == domain.LocalUser) ||
		(goal.SourceKind == domain.SourceMember && goal.ID == request.ReplyToMessageID) {
		out.Title = taskRouteTitle(goal.Content)
		out.Description += "\n" + goal.Content
		out.DescriptionSources = append(out.DescriptionSources, goal.ID)
	}
	if sources.AcceptanceQuote != "" {
		if sources.AcceptanceMessageID == "" {
			return out, nil
		}
		acceptance, revision, err := currentRouteCriterion(r, request, routeproposal.AcceptanceCriterion{
			MessageID: sources.AcceptanceMessageID, Quote: sources.AcceptanceQuote,
		})
		if errors.Is(err, domain.PreconditionFailed) || (err == nil && revision != sources.AcceptanceRevision) {
			return out, nil
		}
		if err == nil {
			out.Acceptance, out.AcceptanceSourceID, out.acceptanceSequence = sources.AcceptanceQuote, acceptance.ID, acceptance.Sequence
		}
		return out, err
	}
	acceptance, err := verificationSource(r, scope, sources.AcceptanceMessageID)
	if acceptance.SourceKind == domain.SourceUser && acceptance.SenderID == domain.LocalUser && strings.TrimSpace(acceptance.Content) != "" {
		out.Acceptance, out.AcceptanceSourceID, out.acceptanceSequence = acceptance.Content, acceptance.ID, acceptance.Sequence
	}
	return out, err
}

func repairTaskPromptText(r domain.Reader, scope domain.Scope, task domain.TaskDetails, mandateID domain.ID, request domain.Message) (taskPromptText, error) {
	out := taskPromptText{Title: "修复任务", Description: request.Content, DescriptionSources: []domain.ID{request.ID}}
	for _, link := range task.Lineage {
		if link.Kind != "repair" || link.Scope != scope || link.ChildTaskID != task.ID || link.ChildMandateID != mandateID {
			continue
		}
		parent, err := r.Task(scope, link.ParentTaskID)
		if err != nil {
			return out, err
		}
		text, err := loadTaskPromptText(r, scope, parent)
		if text.Title != "" {
			out.Title = "修复：" + text.Title
		}
		if text.Description != "" {
			out.Description = text.Description + "\n" + out.Description
			out.DescriptionSources = append(text.DescriptionSources, request.ID)
		}
		out.Acceptance, out.AcceptanceSourceID, out.acceptanceSequence = text.Acceptance, text.AcceptanceSourceID, text.acceptanceSequence
		return out, err
	}
	return out, nil
}

func verificationSource(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, error) {
	if id == "" {
		return domain.Message{}, nil
	}
	source, err := r.Message(scope, id)
	if errors.Is(err, domain.NotFound) {
		return domain.Message{}, nil
	}
	return source, err
}

func verificationUserSource(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, error) {
	source, err := verificationSource(r, scope, id)
	if source.SenderID != domain.LocalUser || (source.SourceKind != domain.SourceUser && source.SourceKind != domain.SourcePolicy) {
		return domain.Message{}, err
	}
	return source, err
}

type verificationTarget struct {
	task         domain.TaskDetails
	submission   domain.Submission
	scope        domain.Scope
	policy       domain.Policy
	tree         *domain.NativeVerificationTree
	sealedDarwin *sealedDarwinVerificationSource
}

type verifierAccount struct {
	node         domain.ExecutionNodeID
	selection    domain.ProviderSelection
	state        domain.AccountState
	defaultModel domain.PiModel
	ref          string
}

func (a verifierAccount) matchesDefaultRef() bool {
	return a.ref == "" || a.ref == a.defaultModel.Model || a.ref == a.defaultModel.Provider+"/"+a.defaultModel.Model
}

var verifierAccountUnavailable = domain.Problem{Code: domain.Forbidden, Message: "该成员的运行器账户尚不可用，请检查登录状态"}

func (s *Service) verifierProviderAccount(node *executionNode, status domain.ProviderStatus, ref string) (verifierAccount, error) {
	if !s.supportsMCPTools(status) {
		return verifierAccount{}, domain.Problem{Code: domain.Forbidden, Message: "该成员的运行器未启用独立验证工具"}
	}
	_, checkable := node.Transport.(domain.ModelAccountChecker)
	ready := readyProvider(status)
	if !ready && (!checkable || !canScheduleMemberOn(node.Transport, status, ref)) {
		return verifierAccount{}, verifierAccountUnavailable
	}
	account := verifierAccount{node: node.ID, selection: status.Selection(), state: status.Account, defaultModel: status.PiResolvedModel, ref: ref}
	if checkable && ready && account.selection.ID == "pi" && account.selection.Bound() &&
		account.defaultModel.Valid() && status.PiAccountProvider == account.defaultModel.Provider && account.matchesDefaultRef() {
		account.ref = account.defaultModel.Provider + "/" + account.defaultModel.Model
	}
	return account, nil
}

func (s *Service) checkVerifierAccount(ctx context.Context, account verifierAccount) error {
	node, err := s.executionNode(account.node)
	if err != nil {
		return err
	}
	p, ok := node.Transport.(domain.ModelAccountChecker)
	if !ok || account.selection.ID != "pi" || !account.selection.Bound() {
		return nil
	}
	if err := p.CheckModelAccount(ctx, account.selection, account.ref); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return verifierAccountUnavailable
	}
	return nil
}

func loadVerificationTarget(r domain.Reader, scope domain.Scope, taskID, subID domain.ID) (target verificationTarget, err error) {
	target.task, err = r.Task(scope, taskID)
	if err != nil {
		return target, err
	}
	task := target.task
	if task.Assignment == nil || task.Mandate == nil || task.Assignment.MandateID != task.Mandate.ID {
		return target, domain.PreconditionFailed
	}
	target.submission, err = verificationSubmission(r, scope, task, subID)
	if err != nil {
		return target, err
	}
	target.scope, err = submissionVerificationScope(r, task.Task, target.submission)
	if err != nil {
		return target, err
	}
	if scope.ThreadID != "" && scope != target.scope {
		return target, domain.NotFound
	}
	target.policy, err = taskAuthority(r, target.scope, task)
	if err != nil {
		return target, err
	}
	target.tree, err = nativeVerificationTreeForSubmission(r, target.scope, target.submission)
	if errors.Is(err, domain.PreconditionFailed) {
		sealed, sourceErr := existingDarwinVerificationSource(r, target.scope, target.submission)
		if sourceErr != nil {
			return target, sourceErr
		}
		if sealed != nil {
			target.sealedDarwin = sealed
			err = nil
		}
	}
	return target, err
}

func (s *Service) verificationCandidates(r domain.Reader, scope domain.Scope, taskID, subID domain.ID, q domain.PageQuery) (domain.Page[domain.Member], error) {
	target, err := loadVerificationTarget(r, scope, taskID, subID)
	if err != nil {
		return domain.Page[domain.Member]{}, err
	}
	versions, err := submissionArtifactVersions(r, target.scope, target.submission)
	if err != nil {
		return domain.Page[domain.Member]{}, err
	}
	reportAuthors, err := r.DeliveredWorkReportAuthors(target.scope, target.submission.TaskID, target.submission.TaskRevision)
	if err != nil {
		return domain.Page[domain.Member]{}, err
	}
	node, err := s.projectExecutionNode(r, target.scope.ProjectID)
	if err != nil {
		return domain.Page[domain.Member]{}, err
	}
	page, err := r.Members(target.scope, q)
	if err == nil {
		page.Items = slices.DeleteFunc(page.Items, func(member domain.Member) bool {
			return !verifierEligibleForSubmission(target.task, target.submission, member, reportAuthors) ||
				verifierAuthoredArtifact(member.ID, versions) || ((target.tree != nil || target.sealedDarwin != nil) && !supportsPinnedVerifier(node.Transport, s.nodeProviderStatus(node, member.ProviderID)))
		})
	}
	return page, err
}

const (
	verifierCandidateConcurrency = 4
	verifierCandidateBudget      = 10 * time.Second
	verifierCandidateReadback    = time.Second
)

type verifierCandidateCheck struct {
	account verifierAccount
	err     error
}

func (s *Service) checkCandidateAccounts(ctx context.Context, accounts []verifierAccount, checked map[verifierAccount]bool) {
	if len(accounts) == 0 {
		return
	}
	results := make(chan verifierCandidateCheck, len(accounts))
	record := func(result verifierCandidateCheck) {
		if !errors.Is(result.err, context.Canceled) && !errors.Is(result.err, context.DeadlineExceeded) {
			checked[result.account] = result.err == nil
		}
	}
	for next, running := 0, 0; ctx.Err() == nil && (next < len(accounts) || running != 0); {
		var slot chan struct{}
		if next < len(accounts) {
			slot = s.verifierProbes
		}
		select {
		case <-ctx.Done():
		case slot <- struct{}{}:
			account := accounts[next]
			next++
			running++
			go func() {
				defer func() { <-s.verifierProbes }()
				err := ctx.Err()
				if err == nil {
					err = s.checkVerifierAccount(ctx, account)
				}
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				results <- verifierCandidateCheck{account: account, err: err}
			}()
		case result := <-results:
			running--
			record(result)
		}
	}
	for len(results) != 0 {
		record(<-results)
	}
}

type verifierCandidateBatch struct {
	probes  []verifierAccount
	checked map[verifierAccount]bool
}

func (s *Service) candidateAccounts(node *executionNode, members []domain.Member) verifierCandidateBatch {
	checked := make(map[verifierAccount]bool)
	seen := make(map[verifierAccount]bool)
	_, checkable := node.Transport.(domain.ModelAccountChecker)
	var defaultAccounts, explicitAccounts []verifierAccount
	for _, member := range members {
		account, err := s.verifierProviderAccount(node, s.nodeProviderStatus(node, member.ProviderID), member.Model)
		if err != nil || seen[account] {
			continue
		}
		seen[account] = true
		switch {
		case !checkable || account.selection.ID != "pi" || !account.selection.Bound():
			checked[account] = true
		case account.matchesDefaultRef():
			defaultAccounts = append(defaultAccounts, account)
		default:
			explicitAccounts = append(explicitAccounts, account)
		}
	}
	return verifierCandidateBatch{probes: append(defaultAccounts, explicitAccounts...), checked: checked}
}

func (s *Service) VerificationCandidates(ctx context.Context, scope domain.Scope, taskID, subID domain.ID, q domain.PageQuery) (domain.VerificationCandidatePage, error) {
	ctx, cancel := context.WithTimeout(ctx, verifierCandidateBudget)
	defer cancel()
	node, err := s.scopedExecutionNode(ctx, scope.ProjectID)
	if err != nil {
		return domain.VerificationCandidatePage{}, err
	}
	batch, err := view(ctx, s, func(r domain.Reader) (verifierCandidateBatch, error) {
		page, err := s.verificationCandidates(r, scope, taskID, subID, q)
		if err != nil {
			return verifierCandidateBatch{}, err
		}
		batch := s.candidateAccounts(node, page.Items)
		if len(batch.probes) <= verifierCandidateConcurrency {
			return batch, nil
		}
		q.Limit = verifierCandidateConcurrency
		page, err = s.verificationCandidates(r, scope, taskID, subID, q)
		return s.candidateAccounts(node, page.Items), err
	})
	if err != nil {
		return domain.VerificationCandidatePage{}, err
	}
	deadline, _ := ctx.Deadline()
	probeCtx, cancelProbes := context.WithDeadline(ctx, deadline.Add(-verifierCandidateReadback))
	s.checkCandidateAccounts(probeCtx, batch.probes, batch.checked)
	cancelProbes()
	return view(ctx, s, func(r domain.Reader) (domain.VerificationCandidatePage, error) {
		page, err := s.verificationCandidates(r, scope, taskID, subID, q)
		result := domain.VerificationCandidatePage{Page: page}
		if err == nil {
			result.Items = slices.DeleteFunc(page.Items, func(member domain.Member) bool {
				account, err := s.verifierProviderAccount(node, s.nodeProviderStatus(node, member.ProviderID), member.Model)
				if err != nil {
					return true
				}
				ready, checked := batch.checked[account]
				if !checked {
					result.PendingItems = append(result.PendingItems, member)
				}
				return !ready
			})
			result.ChecksIncomplete = len(result.PendingItems) != 0
		}
		return result, err
	})
}

type verificationAdmission struct {
	verificationTarget
	member    domain.Member
	artifacts map[domain.ArtifactRef]domain.ArtifactVersion
}

func loadVerificationRequest(r domain.Reader, scope domain.Scope, taskID domain.ID, in domain.VerificationRequestInput,
	automatic *domain.AutomaticVerification,
) (verificationAdmission, error) {
	if err := requireActiveScope(r, scope); err != nil {
		return verificationAdmission{}, err
	}
	if automatic != nil {
		if err := checkAutomaticVerification(r, *automatic); err != nil {
			return verificationAdmission{}, err
		}
	}
	if in.SubmissionID == "" || in.VerifierMemberID == "" {
		return verificationAdmission{}, domain.Invalid
	}
	target, err := loadVerificationTarget(r, scope, taskID, in.SubmissionID)
	if err != nil {
		return verificationAdmission{}, err
	}
	member, err := r.Member(target.scope, in.VerifierMemberID)
	if err != nil {
		return verificationAdmission{}, err
	}
	artifacts, err := checkVerifierEligibility(r, target.scope, target.task, target.submission, member)
	if err == nil {
		_, err = verificationPrompt(r, target.scope, target.task, target.submission, target.tree != nil || target.sealedDarwin != nil)
		var budget *contextpack.BudgetError
		if errors.As(err, &budget) {
			err = domain.Problem{Code: domain.PreconditionFailed, Message: fmt.Sprintf(
				"摘要与任务上下文合计超过独立验证的 %d KiB 上限。请用简短摘要和完整的钉选成果重新提交。任务说明或约束过长时，请精简后重新提交。", budget.Limit>>10)}
		}
	}
	return verificationAdmission{verificationTarget: target, member: member, artifacts: artifacts}, err
}

func (s *Service) checkVerificationArtifacts(ctx context.Context, artifacts map[domain.ArtifactRef]domain.ArtifactVersion) error {
	for _, version := range artifacts {
		if err := s.blobs.ValidateVersion(ctx, version); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) RequestVerification(ctx context.Context, scope domain.Scope, taskID domain.ID, in domain.VerificationRequestInput, m domain.Mutation) (domain.Verification, error) {
	record := domain.IdempotencyRecord{Operation: "request_verification:" + string(taskID), ActorID: domain.LocalUser, ScopeID: scopeID(scope), Key: m.Key, PayloadSHA256: m.PayloadSHA256}
	return s.requestVerification(ctx, scope, taskID, in, record, nil)
}

func (s *Service) requestVerification(ctx context.Context, scope domain.Scope, taskID domain.ID, in domain.VerificationRequestInput,
	record domain.IdempotencyRecord, automatic *domain.AutomaticVerification) (out domain.Verification, err error) {
	if !validIdempotency(record) {
		return out, domain.Invalid
	}
	load := func(r domain.Reader) (verificationAdmission, error) {
		return loadVerificationRequest(r, scope, taskID, in, automatic)
	}
	var prior *domain.IdempotencyRecord
	snapshot, err := view(ctx, s, func(r domain.Reader) (verificationAdmission, error) {
		prior, err = r.Idempotency(record)
		if err != nil || prior != nil {
			return verificationAdmission{}, err
		}
		return load(r)
	})
	if err != nil {
		return out, err
	}
	if prior != nil {
		err = json.Unmarshal(prior.Result, &out)
		return out, err
	}
	node, err := s.scopedExecutionNode(ctx, snapshot.scope.ProjectID)
	if err != nil {
		return out, err
	}
	status := s.nodeProviderStatus(node, snapshot.member.ProviderID)
	if automatic != nil && !canScheduleMemberOn(node.Transport, status, snapshot.member.Model) {
		return out, errAutomaticVerificationWaiting
	}
	checked, checkErr := s.verifierProviderAccount(node, status, snapshot.member.Model)
	if checkErr == nil && (snapshot.tree != nil || snapshot.sealedDarwin != nil) && !supportsPinnedVerifier(node.Transport, status) {
		checkErr = domain.Problem{Code: domain.Unavailable, Message: "该验证成员没有就绪的只读内核运行器"}
	}
	if checkErr == nil {
		checkErr = s.checkVerificationArtifacts(ctx, snapshot.artifacts)
	}
	if checkErr == nil {
		checkErr = s.checkVerifierAccount(ctx, checked)
	}
	if checkErr == nil && snapshot.sealedDarwin != nil {
		snapshot.tree, err = s.saveExistingDarwinVerificationTree(ctx, scope, taskID, in, *snapshot.sealedDarwin, automatic)
		if err != nil {
			return out, err
		}
	}
	return commitMutation(ctx, s, record, nil, func(tx domain.Transaction, events *[]domain.Event) (domain.Verification, error) {
		var out domain.Verification
		target, err := load(tx)
		if err != nil {
			return out, err
		}
		currentNode, err := s.projectExecutionNode(tx, target.scope.ProjectID)
		if err != nil {
			return out, err
		}
		if currentNode.ID != node.ID {
			return out, domain.PreconditionFailed
		}
		status := s.nodeProviderStatus(currentNode, target.member.ProviderID)
		if automatic != nil && !canScheduleMemberOn(currentNode.Transport, status, target.member.Model) {
			return out, errAutomaticVerificationWaiting
		}
		current, err := s.verifierProviderAccount(currentNode, status, target.member.Model)
		if err != nil {
			return out, err
		}
		if current != checked || target.policy.ID != snapshot.policy.ID || target.policy.Revision != snapshot.policy.Revision || (target.tree == nil) != (snapshot.tree == nil) ||
			(target.tree != nil && *target.tree != *snapshot.tree) {
			return out, domain.PreconditionFailed
		}
		if checkErr != nil {
			return out, checkErr
		}
		if target.tree != nil && !supportsPinnedVerifier(currentNode.Transport, status) {
			return out, domain.Problem{Code: domain.Unavailable, Message: "该验证成员没有就绪的只读内核运行器"}
		}
		sender, noticeText := domain.LocalUser, "安排独立验证"
		if automatic != nil {
			exists, err := tx.HasVerificationRequest(*automatic)
			if err != nil {
				return out, err
			}
			if err := tx.FinishAutomaticVerification(*automatic); err != nil || exists {
				return out, err
			}
			sender, noticeText = domain.Platform, "策略已安排独立验证"
		} else {
			existing, err := tx.InProgressAutomaticVerification(target.scope, currentNode.ID, taskID, target.policy.ID, in)
			if !errors.Is(err, domain.NotFound) {
				return existing, err
			}
		}
		task, sub, submittedScope := target.task, target.submission, target.scope
		id := newID()
		out = domain.Verification{ID: id, RequestID: id, TaskID: taskID, TaskRevision: sub.TaskRevision, VerifierID: in.VerifierMemberID,
			Artifacts: sub.Artifacts, PolicyID: target.policy.ID, Automatic: automatic != nil, CreatedAt: now(),
			VerificationInput: domain.VerificationInput{SubmissionID: sub.ID, Kind: verifierKind, Outcome: domain.VerificationPending}}
		notice, err := recordMessage(tx, events, submittedScope, sender, domain.SourcePolicy, noticeText)
		if err != nil {
			return out, err
		}
		delivery, err := enqueue(tx, events, notice, in.VerifierMemberID, domain.Wakeup{TaskID: taskID, AssignmentID: task.Assignment.ID,
			Reason: verifierPrefix + string(id)})
		if err != nil {
			return out, err
		}
		emit(events, domain.EventTask, submittedScope, taskID)
		request := out
		request.DeliveryID = delivery.ID
		if err := tx.InsertVerification(submittedScope, request); err != nil {
			return out, err
		}
		if target.tree != nil {
			pin := makeNativeVerificationTarget(request.ID, sub.ID, *target.tree)
			if err := insertNativeVerificationAudit(tx, submittedScope, "verification", request.ID, domain.NativeVerificationTargetEvent, pin); err != nil {
				return out, err
			}
		}
		return out, nil
	})
}

func verificationSubmission(r domain.Reader, scope domain.Scope, task domain.TaskDetails, subID domain.ID) (domain.Submission, error) {
	var sub domain.Submission
	if task.Status != domain.TaskSubmitted || task.CurrentSubmissionID != subID {
		return sub, domain.PreconditionFailed
	}
	sub, err := r.Submission(scope, subID)
	if err != nil {
		return sub, err
	}
	if sub.TaskID != task.ID || sub.TaskRevision != task.Revision || sub.AttemptID != task.ActiveAttemptID {
		return sub, domain.PreconditionFailed
	}
	return sub, nil
}

func submissionVerificationScope(r domain.Reader, task domain.Task, sub domain.Submission) (domain.Scope, error) {
	origin := domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID, ThreadID: task.ThreadID}
	attempt, err := r.Attempt(origin.ProjectID, sub.AttemptID)
	if err != nil {
		return domain.Scope{}, err
	}
	if attempt.ChannelID != origin.ChannelID || attempt.TaskID != task.ID || attempt.TaskRevision != sub.TaskRevision {
		return domain.Scope{}, domain.PreconditionFailed
	}
	if attempt.TurnID == "" {
		if sub.SubmittedBy != domain.LocalUser || origin.ThreadID == "" {
			return domain.Scope{}, domain.PreconditionFailed
		}
		return origin, nil
	}
	turn, err := r.Turn(attempt.TurnID)
	if err != nil {
		return domain.Scope{}, err
	}
	if turn.ProjectID != origin.ProjectID || turn.ChannelID != origin.ChannelID || turn.ThreadID == "" {
		return domain.Scope{}, domain.NotFound
	}
	if turn.Scope != origin {
		if _, err := r.Task(turn.Scope, task.ID); err != nil {
			return domain.Scope{}, err
		}
	}
	return turn.Scope, nil
}

func checkVerifierEligibility(r domain.Reader, scope domain.Scope, task domain.TaskDetails, sub domain.Submission, member domain.Member) (map[domain.ArtifactRef]domain.ArtifactVersion, error) {
	reportAuthors, err := r.DeliveredWorkReportAuthors(scope, sub.TaskID, sub.TaskRevision)
	if err != nil {
		return nil, err
	}
	if !verifierEligibleForSubmission(task, sub, member, reportAuthors) {
		return nil, domain.Forbidden
	}
	versions, err := submissionArtifactVersions(r, scope, sub)
	if err != nil {
		return nil, err
	}
	if verifierAuthoredArtifact(member.ID, versions) {
		return nil, domain.Forbidden
	}
	return versions, nil
}

func verifierEligibleForSubmission(task domain.TaskDetails, sub domain.Submission, member domain.Member, reportAuthors []domain.ID) bool {
	return member.ID != sub.SubmittedBy && member.ID != task.Assignment.MemberID &&
		!slices.Contains(reportAuthors, member.ID) && verifierMemberAllowed(member, task.ID)
}

func verifierMemberAllowed(member domain.Member, taskID domain.ID) bool {
	return member.Status == domain.MemberActive && (member.TaskID == "" || member.TaskID == taskID)
}

func verifierAuthoredArtifact(memberID domain.ID, versions map[domain.ArtifactRef]domain.ArtifactVersion) bool {
	for _, version := range versions {
		if version.AuthorID == memberID {
			return true
		}
	}
	return false
}

func checkVerifierArtifactAuthors(r domain.Reader, scope domain.Scope, refs []domain.ArtifactRef, verifier domain.ID) error {
	for _, ref := range refs {
		version, err := r.ArtifactVersion(scope, ref)
		if err != nil {
			return err
		}
		if version.AuthorID == verifier {
			return domain.Forbidden
		}
	}
	return nil
}

func verificationForWake(r domain.Reader, w domain.Wakeup, task domain.TaskDetails, p domain.Policy, member domain.Member) (work verificationWork, err error) {
	work.task, work.policy = task, p
	id, ok := strings.CutPrefix(w.Reason, verifierPrefix)
	if !ok || id == "" || w.UseWorktree {
		return work, domain.Forbidden
	}
	work.request, err = r.Verification(w.Scope, domain.ID(id))
	if err != nil {
		return work, err
	}
	check := work.request
	if check.ID != check.RequestID || check.Outcome != domain.VerificationPending || check.TaskID != w.TaskID ||
		check.VerifierID != w.MemberID || check.PolicyID != p.ID || check.TaskRevision != task.Revision {
		return work, domain.PreconditionFailed
	}
	work.submission, err = verificationSubmission(r, w.Scope, task, check.SubmissionID)
	if err != nil {
		return work, err
	}
	scope, err := submissionVerificationScope(r, task.Task, work.submission)
	if err != nil {
		return work, err
	}
	if scope != w.Scope {
		return work, domain.PreconditionFailed
	}
	work.artifacts, err = checkVerifierEligibility(r, scope, task, work.submission, member)
	if err != nil {
		return work, err
	}
	work.tree, err = nativeVerificationTreeForSubmission(r, scope, work.submission)
	if err != nil || work.tree == nil {
		return work, err
	}
	if work.request.DeliveryID != w.DeliveryID {
		return work, nativeVerificationUnavailable
	}
	pin, err := r.NativeVerificationTarget(scope, work.request.ID)
	if errors.Is(err, domain.NotFound) || err == nil && pin != makeNativeVerificationTarget(work.request.ID, work.submission.ID, *work.tree) {
		return work, nativeVerificationUnavailable
	}
	return work, err
}

func boundVerifierAccess(r domain.Reader, id domain.ExecutionIdentity) (access, error) {
	a, err := boundAccess(r, id)
	if err != nil {
		return a, err
	}
	if !strings.HasPrefix(a.wakeup.Reason, verifierPrefix) {
		return a, domain.Unauthorized
	}
	a.member, err = r.Member(a.turn.Scope, a.turn.MemberID)
	if err == nil && !verifierMemberAllowed(a.member, a.wakeup.TaskID) {
		err = domain.Forbidden
	}
	return a, err
}

func currentVerificationWork(r domain.Reader, a access) (work verificationWork, err error) {
	task, err := r.Task(a.turn.Scope, a.wakeup.TaskID)
	if err != nil {
		return work, err
	}
	if task.Assignment == nil || task.Mandate == nil || task.Assignment.ID != a.wakeup.AssignmentID ||
		task.Assignment.MandateID != task.Mandate.ID {
		return work, domain.PreconditionFailed
	}
	p, err := taskAuthority(r, a.turn.Scope, task)
	if err != nil {
		return work, err
	}
	work, err = verificationForWake(r, a.wakeup, task, p, a.member)
	if err != nil {
		return work, err
	}
	attempt, err := r.TurnAttempt(a.turn.ID)
	if err != nil {
		return work, err
	}
	if attempt.ID != a.wakeup.AttemptID || attempt.ActorID != a.turn.MemberID || attempt.TaskID != task.ID ||
		attempt.TaskRevision != task.Revision || attempt.AssignmentID != a.wakeup.AssignmentID || attempt.ID == work.submission.AttemptID {
		return work, domain.PreconditionFailed
	}
	return work, nil
}

func (s *Service) CallVerifierTool(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
	switch call.Name {
	case domain.ToolReadArtifact:
		in, ok := call.Input.(domain.ToolVerifierReadArtifactInput)
		if !ok || !validVerifierArtifactRead(in) {
			return nil, domain.Invalid
		}
		return s.readVerifierArtifact(ctx, id, in, call.DeferReceipt)
	case domain.ToolRecordVerification:
		in, ok := call.Input.(domain.ToolRecordVerificationInput)
		if !ok {
			return nil, domain.Invalid
		}
		var a access
		m := domain.Mutation{Key: in.IdempotencyKey, PayloadSHA256: call.PayloadSHA256}
		return guardedMutation(ctx, s, "mcp:"+string(call.Name), id.MemberID, id.TurnID, m, func(tx domain.Transaction) error {
			var err error
			a, err = boundVerifierAccess(tx, id)
			return err
		}, func(tx domain.Transaction, events *[]domain.Event) (domain.Verification, error) {
			if strings.TrimSpace(in.Evidence) == "" || len(in.Evidence) > 8192 {
				return domain.Verification{}, domain.Invalid
			}
			switch in.Outcome {
			case domain.VerificationPassed, domain.VerificationFailed, domain.VerificationInconclusive:
			default:
				return domain.Verification{}, domain.Invalid
			}
			work, err := currentVerificationWork(tx, a)
			if err != nil {
				return domain.Verification{}, err
			}
			if in.Outcome == domain.VerificationPassed && work.tree != nil {
				proven, err := tx.SuccessfulNativeVerificationCommand(a.turn.Scope, a.turn.ID, work.request.ID)
				if err != nil {
					return domain.Verification{}, err
				}
				if !proven {
					return domain.Verification{}, domain.Problem{Code: domain.PreconditionFailed, Message: "当前固定代码快照尚无完成并成功退出的验证命令"}
				}
			}
			var artifactReadSequence int64
			if in.Outcome == domain.VerificationPassed && len(work.submission.Artifacts) != 0 {
				artifactReadSequence, err = tx.SubmissionArtifactReadSequence(a.turn, work.submission.ID)
				if err != nil {
					return domain.Verification{}, err
				}
				if artifactReadSequence <= 0 {
					return domain.Verification{}, domain.PreconditionFailed
				}
			}
			out := domain.Verification{ID: newID(), TaskID: work.submission.TaskID, TaskRevision: work.submission.TaskRevision, Artifacts: work.submission.Artifacts,
				VerifierID: a.turn.MemberID, TurnID: a.turn.ID, AttemptID: a.wakeup.AttemptID, RequestID: work.request.ID, PolicyID: work.request.PolicyID,
				ArtifactReadSequence: artifactReadSequence, CreatedAt: now(),
				VerificationInput: domain.VerificationInput{SubmissionID: work.submission.ID, Kind: verifierKind, Outcome: in.Outcome, Evidence: in.Evidence}}
			if err := tx.InsertVerification(a.turn.Scope, out); err != nil {
				return out, err
			}
			emit(events, domain.EventTask, a.turn.Scope, out.TaskID)
			emit(events, domain.EventTurn, a.turn.Scope, a.turn.ID)
			return out, tx.InsertAudit(domain.AuditEvent{ID: out.ID, Scope: a.turn.Scope, ActorID: a.turn.MemberID,
				Type: domain.VerificationRecordedEvent, EntityType: "turn", EntityID: a.turn.ID,
				Payload: json.RawMessage(`{}`), CreatedAt: out.CreatedAt})
		})
	default:
		return nil, domain.Invalid
	}
}

func (s *Service) readVerifierArtifact(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolVerifierReadArtifactInput, deferReceipt func(domain.ToolResponseReceipt)) (domain.ToolReadArtifactResult, error) {
	return s.readArtifactVersion(ctx, id, &in, deferReceipt, func(r domain.Reader) (domain.ArtifactVersion, error) {
		a, err := boundVerifierAccess(r, id)
		if err != nil {
			return domain.ArtifactVersion{}, err
		}
		work, err := currentVerificationWork(r, a)
		if err != nil {
			return domain.ArtifactVersion{}, err
		}
		version, ok := work.artifacts[in.ArtifactRef]
		if !ok {
			return version, domain.Forbidden
		}
		return version, nil
	})
}
