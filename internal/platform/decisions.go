package platform

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) DecisionReceipts(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Decision], error) { return r.DecisionReceipts(scope, q) })
}

func saveProposedDecision(tx domain.Transaction, events *[]domain.Event, d domain.Decision) (domain.Decision, error) {
	current, err := tx.MatchingPendingDecision(d)
	switch {
	case err == nil:
		if reflect.DeepEqual(d.Question, current.Question) {
			if d.OwnerMemberID != current.OwnerMemberID {
				if err := recordDecisionReport(tx, events, current, d); err != nil {
					return d, err
				}
			}
			return current, nil
		}
		current.Question = d.Question
		current.Version++
		d = current
	case errors.Is(err, domain.NotFound):
		source, err := recordMessage(tx, events, d.Scope, d.AuthorMemberID, domain.SourceMember, d.Question.Text)
		if err != nil {
			return d, err
		}
		d.SourceMessageID = source.ID
	default:
		return d, err
	}
	emit(events, domain.EventDecision, d.Scope, d.ID)
	return d, tx.SaveDecision(d)
}

func recordDecisionReport(tx domain.Transaction, events *[]domain.Event, current, proposed domain.Decision) error {
	_, err := tx.CurrentDecisionReport(current.ID, proposed.AuthorMemberID)
	if !errors.Is(err, domain.NotFound) {
		return err
	}
	source, err := recordMessage(tx, events, proposed.Scope, proposed.AuthorMemberID, domain.SourceMember, proposed.Question.Text)
	if err != nil {
		return err
	}
	return tx.InsertDecisionReport(domain.DecisionReport{DecisionID: current.ID, DecisionVersion: current.Version,
		MemberID: proposed.AuthorMemberID, TurnID: proposed.AuthorTurnID, SourceMessageID: source.ID})
}

func reconcileStaleDecisions(tx domain.Transaction, events *[]domain.Event) error {
	type target struct {
		kind domain.EventType
		id   domain.ID
	}
	seen := make(map[target]struct{})
	for _, event := range *events {
		if event.Type != domain.EventTask && event.Type != domain.EventMember {
			continue
		}
		key := target{event.Type, event.EntityID}
		if _, handled := seen[key]; handled {
			continue
		}
		seen[key] = struct{}{}
		if event.Type == domain.EventMember {
			changed, err := tx.ReconcileMemberDecisions(event.Scope, event.EntityID, event.At)
			if err != nil {
				return err
			}
			for _, d := range changed {
				emit(events, domain.EventDecision, d.Scope, d.ID)
			}
			continue
		}
		changed, err := tx.WithdrawStaleTaskDecisions(event.Scope, event.EntityID, event.At)
		if err != nil {
			return err
		}
		if changed {
			emit(events, domain.EventDecision, event.Scope, event.EntityID)
		}
	}
	return nil
}

func withdrawCorrectedSourceDecisions(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, source domain.ID, at time.Time) error {
	decisions, err := tx.OpenDecisionsForCorrectedSource(scope, source)
	if err != nil {
		return err
	}
	for _, decision := range decisions {
		if decision.Question.Action != domain.ConfirmExperience {
			request, err := authoritySourceCurrent(tx, decision.Scope, decision.SourceMessageID)
			if err == nil && decision.Question.RequestedTask != nil {
				err = checkApprovedTaskText(tx, request, *decision.Question.RequestedTask)
			}
			if err == nil {
				continue
			}
			if !errors.Is(err, domain.PreconditionFailed) {
				return err
			}
		}
		decision.Status, decision.WithdrawnAt = domain.DecisionWithdrawn, &at
		if err := tx.SaveDecision(decision); err != nil {
			return err
		}
		emit(events, domain.EventDecision, decision.Scope, decision.ID)
	}
	return nil
}

func checkDecisionGrant(r domain.Reader, scope domain.Scope, option domain.DecisionOption, write bool) error {
	grant, err := r.Grant(scope, option.GrantID)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	if !usableGrant(grant, option.MemberID, write) {
		return domain.PreconditionFailed
	}
	member, err := r.Member(scope, option.MemberID)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	if member.Status != domain.MemberActive || (member.ThreadID != "" && member.ThreadID != scope.ThreadID) {
		return domain.PreconditionFailed
	}
	return nil
}

func checkDecisionGrantOptions(r domain.Reader, d domain.Decision, write bool) error {
	var stale error
	for _, option := range d.Question.Options {
		if option.GrantID == "" || (option.Effect != "authorize" && option.Effect != "authorize_permanent") {
			continue
		}
		err := checkDecisionGrant(r, d.Scope, option, write)
		if !errors.Is(err, domain.PreconditionFailed) {
			return err
		}
		stale = err
	}
	return stale
}

func (s *Service) AnswerDecision(ctx context.Context, id domain.ID, in domain.AnswerInput, m domain.Mutation) (domain.Decision, error) {
	return mutate(ctx, s, "answer_decision", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Decision, error) {
		d, err := tx.Decision(id)
		if err != nil {
			return d, err
		}
		if err := requireActiveScope(tx, d.Scope); err != nil {
			return d, err
		}
		if d.Status != domain.DecisionOpen || d.Version != in.Version {
			return d, domain.PreconditionFailed
		}
		if d.OwnerMemberID != "" && d.Kind != domain.HandoverDecision && d.Question.Action != domain.ReviewSubmission {
			owner, err := tx.Member(d.Scope, d.OwnerMemberID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return d, err
			}
			if owner.Status != domain.MemberActive {
				return d, domain.PreconditionFailed
			}
		}
		p, err := policy(tx, d.Scope)
		if err != nil {
			return d, err
		}
		if p.Revision != d.Question.PolicyRevision {
			return d, domain.PreconditionFailed
		}
		var t domain.TaskDetails
		if d.TaskID != "" {
			t, err = tx.Task(d.Scope, d.TaskID)
			if err != nil {
				return d, err
			}
			if t.Revision != d.TaskRevision || t.Status == domain.TaskCancelled || t.Status == domain.TaskAccepted ||
				(d.MandateID != "" && (t.Mandate == nil || t.Mandate.ID != d.MandateID || t.Mandate.AuthorityGeneration != d.AuthorityGeneration)) ||
				(d.AssignmentID != "" && d.Kind != domain.HandoverDecision && (t.Assignment == nil || t.Assignment.ID != d.AssignmentID)) {
				return d, domain.PreconditionFailed
			}
		}
		var changedPolicy *domain.Policy
		var option domain.DecisionOption
		if in.OptionIndex != nil {
			i := *in.OptionIndex
			if i < 0 || i >= len(d.Question.Options) {
				return d, domain.Invalid
			}
			option = d.Question.Options[i]
		}
		text := strings.TrimSpace(in.Text)
		if text == "" {
			text = option.Label
		}
		if text == "" && in.MemberID != "" {
			text = "确认交接"
		}
		if text == "" && in.Review != nil {
			text = "提交终审决定"
		}
		if text == "" {
			return d, domain.Invalid
		}
		answer, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: d.Scope, SenderID: domain.LocalUser, SourceKind: domain.SourcePolicy,
			Content: text, ReplyToMessageID: d.SourceMessageID, CreatedAt: now()})
		if err != nil {
			return d, err
		}
		emit(events, domain.EventMessage, d.Scope, answer.ID)
		worker := option.MemberID
		if in.MemberID != "" {
			worker = in.MemberID
		}
		switch d.Question.Action {
		case domain.AuthorizeWork:
			op := d.Question.PolicyOperation
			if d.Question.RequestedTask != nil && d.Question.RequestedTask.WorkspaceWrite {
				op = domain.WorkspaceWrite
			}
			requiresGrant := op == domain.WorkspaceWrite || op == domain.ReadOnlyInvestigation
			if option.Effect == "dismiss" {
				if requiresGrant {
					if err := checkDecisionGrantOptions(tx, d, op == domain.WorkspaceWrite); err != nil {
						return d, err
					}
				}
				break
			}
			if (option.Effect != "authorize" && option.Effect != "authorize_permanent") || d.Question.RequestedTask == nil {
				return d, domain.Invalid
			}
			source, err := authoritySourceCurrent(tx, d.Scope, d.SourceMessageID)
			if err != nil {
				return d, err
			}
			request := *d.Question.RequestedTask
			if err := checkApprovedTaskText(tx, source, request); err != nil {
				return d, err
			}
			if worker == "" {
				worker = request.AssigneeMemberID
			}
			if worker == "" {
				workers, err := availableWorkers(tx, d.Scope, p, nil)
				if err != nil {
					return d, err
				}
				if len(workers) != 1 {
					return d, domain.Problem{Code: domain.Conflict, Message: "请为该工作选择有效负责人"}
				}
				worker = workers[0].ID
			}
			if !slices.ContainsFunc(d.Question.Options, func(o domain.DecisionOption) bool { return o.MemberID == worker }) &&
				!policyWorkerAllowed(p, worker) {
				return d, domain.Forbidden
			}
			request.AssigneeMemberID = worker
			pinnedGrants := []domain.ID{}
			if requiresGrant {
				if option.GrantID == "" || option.MemberID != worker {
					return d, domain.PreconditionFailed
				}
				if err := checkDecisionGrant(tx, d.Scope, option, op == domain.WorkspaceWrite); err != nil {
					return d, err
				}
				pinnedGrants = append(pinnedGrants, option.GrantID)
				if err := checkDirectoryRequestGrants(tx, d.Scope, source, op == domain.WorkspaceWrite, pinnedGrants); err != nil {
					return d, err
				}
			}
			if option.Effect == "authorize_permanent" {
				if len(pinnedGrants) != 0 {
					rule := &domain.TopicGrantAuthorization{MemberID: worker, GrantID: pinnedGrants[0]}
					if base := topicGrantBase(p); base != nil {
						rule.InheritsChannel, rule.ChannelPolicyID = base.InheritsChannel, base.ChannelPolicyID
					} else if p.ID == "" || p.ThreadID == "" {
						rule.InheritsChannel, rule.ChannelPolicyID = true, p.ID
					}
					if op == domain.WorkspaceWrite {
						p.TopicWrite = rule
					} else {
						p.TopicRead = rule
					}
				} else {
					p.Enabled, p.AllowPreparation, p.AllowAutoText = true, true, true
				}
				p.Scope, p.ID, p.CreatedAt, p.OriginMessageID = d.Scope, newID(), answer.CreatedAt, answer.ID
				if p.ThreadID != "" {
					p.NetworkMode = nil
				}
				if p.Revision, err = tx.NextPolicyRevision(d.Scope); err != nil {
					return d, err
				}
				defaultPolicyLimits(&p.PolicyInput)
				if err := tx.InsertPolicy(p); err != nil {
					return d, err
				}
				changedPolicy = &p
			}
			var newTask domain.Task
			if d.TaskID == "" {
				newTask, err = createTask(tx, events, d.Scope, request)
			} else {
				if t.Mandate != nil || t.Assignment != nil || t.Status != domain.TaskOpen {
					return d, domain.PreconditionFailed
				}
				newTask = t.Task
				newTask.AssigneeMemberID = worker
				err = tx.SaveTask(newTask)
			}
			if err != nil {
				return d, err
			}
			_, a, err := assign(tx, d.Scope, newTask, worker, p, answer.ID, domain.ExplicitAuthority, 1, pinnedGrants)
			if err != nil {
				return d, err
			}
			if err := seedTask(tx, events, d.Scope, newTask, a, answer); err != nil {
				return d, err
			}
		case domain.HandoverTask:
			if t.Status != domain.TaskHandoverPending {
				return d, domain.Conflict
			}
			if option.Effect == "cancel" && in.MemberID == "" {
				if _, err := cancelTask(tx, events, d.Scope, t, text); err != nil {
					return d, err
				}
				break
			}
			if worker == "" || worker == d.OwnerMemberID || t.Mandate == nil {
				return d, domain.Invalid
			}
			grants, err := handoverDirectoryGrants(tx, d.Scope, p, t, worker)
			if err != nil {
				return d, err
			}
			if err := tx.EndMandate(d.Scope, t.Mandate.ID, domain.MandateSuperseded, text, now()); err != nil {
				return d, err
			}
			t.Status, t.AssigneeMemberID, t.CurrentSubmissionID, t.ActiveAttemptID = domain.TaskOpen, worker, "", ""
			if err := tx.SaveTask(t.Task); err != nil {
				return d, err
			}
			_, a, err := assign(tx, d.Scope, t.Task, worker, p, answer.ID, domain.ExplicitAuthority, t.Mandate.AuthorityGeneration+1, grants)
			if err != nil {
				return d, err
			}
			if _, err := enqueue(tx, events, answer, a.MemberID, domain.Wakeup{Reason: "authorized_work", TaskID: t.ID, AssignmentID: a.ID}); err != nil {
				return d, err
			}
			if in.Permanent {
				member, err := tx.Member(d.Scope, worker)
				if err != nil {
					return d, err
				}
				member.Lifecycle = domain.Permanent
				if err := tx.SaveMember(member); err != nil {
					return d, err
				}
				emit(events, domain.EventMember, d.Scope, worker)
			}
			emit(events, domain.EventTask, d.Scope, t.ID)
		case domain.RebindDependency:
			if option.Effect == "dismiss" {
				break
			}
			if d.Question.Pin == nil {
				return d, domain.Invalid
			}
			if _, err := rebind(tx, events, d.Scope, d.TaskID, d.Question.DependencyTaskID, *d.Question.Pin); err != nil {
				return d, err
			}
		case domain.ConfirmExperience:
			if err := answerExperienceConfirmation(tx, events, d, p, t, option, in, answer); err != nil {
				return d, err
			}
		case domain.ReviewSubmission:
			if in.Review == nil || in.Review.SubmissionID != d.Question.SubmissionID {
				return d, domain.Invalid
			}
			out, err := review(tx, events, d.Scope, d.TaskID, *in.Review)
			if err != nil {
				return d, err
			}
			d.AnswerReview = &domain.DecisionReviewReceipt{Outcome: out.Outcome, Reason: out.Reason, Repair: out.RepairTaskID != ""}
		default:
			if d.OwnerMemberID != "" {
				if _, err := enqueue(tx, events, answer, d.OwnerMemberID, domain.Wakeup{Reason: "decision_answer", TaskID: d.TaskID, AssignmentID: d.AssignmentID}); err != nil {
					return d, err
				}
			}
		}
		d.Status, d.AnswerID, d.AnswerText, d.AnswerOptionIndex, d.AnswerMessageID, d.AnsweredAt = domain.DecisionAnswered, newID(), text, in.OptionIndex, answer.ID, &answer.CreatedAt
		emit(events, domain.EventDecision, d.Scope, id)
		if err := tx.SaveDecision(d); err != nil {
			return d, err
		}
		if changedPolicy != nil {
			return d, publishPolicyChange(tx, events, *changedPolicy)
		}
		return d, nil
	})
}

func publishPolicyChange(tx domain.Transaction, events *[]domain.Event, p domain.Policy) error {
	if err := tx.WithdrawStalePolicyDecisions(p.Scope, p.CreatedAt); err != nil {
		return err
	}
	emit(events, domain.EventPolicy, p.Scope, p.ID)
	emit(events, domain.EventDecision, p.Scope, p.ID)
	return nil
}

func defaultPolicyLimits(in *domain.PolicyInput) {
	if in.MaxAdmissions == 0 {
		in.MaxAdmissions = 4
	}
	if in.MaxMembers == 0 {
		in.MaxMembers = 20
	}
}

func seedTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, t domain.Task, a domain.Assignment, source domain.Message) error {
	if err := tx.InsertThreadFact(domain.ThreadFact{Scope: scope, TaskID: t.ID, TaskRevision: t.Revision, Revision: 1, Kind: domain.ThreadGoal,
		Content: t.Title, SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: now()}); err != nil {
		return err
	}
	emit(events, domain.EventTask, scope, t.ID)
	if a.ID == "" {
		return nil
	}
	_, err := enqueue(tx, events, source, a.MemberID, domain.Wakeup{Reason: "authorized_work", TaskID: t.ID, AssignmentID: a.ID})
	return err
}
