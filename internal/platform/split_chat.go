package platform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) splitChatWork(tx domain.Transaction, events *[]domain.Event, admin access, source domain.Message, original domain.Task, in domain.ToolCreateTaskInput) (*domain.WorkDelegation, error) {
	task, err := tx.Task(source.Scope, original.ID)
	if err != nil {
		return nil, err
	}
	if task.Status != domain.TaskOpen || task.Assignment == nil || task.Mandate == nil || task.PauseState != "" || task.AssigneeMemberID != original.AssigneeMemberID || task.Revision != original.Revision || task.Mandate.OriginMessageID != source.ID || task.Mandate.AuthorityGeneration != 1 {
		return nil, domain.PreconditionFailed
	}
	p, err := taskAuthority(tx, source.Scope, task)
	if err != nil {
		return nil, err
	}
	p = delegationPolicy(p, task)
	if !teamCoordinator(p, admin.member.ID) || !preparationAllowed(p) || !policyWorkerAllowed(p, in.AssigneeMemberID) {
		return nil, domain.Forbidden
	}
	owner, err := tx.Member(source.Scope, task.AssigneeMemberID)
	if err != nil {
		return nil, err
	}
	if !memberAllowsTool(owner, domain.ToolDelegateWork) || owner.Status != domain.MemberActive {
		return nil, domain.Forbidden
	}
	if len(in.HandoffFiles) > 0 {
		return nil, domain.Problem{Code: domain.Invalid, Message: "协作成员使用独立目录，请将文件交给总负责人，在分工中说明接口和交付要求"}
	}
	req := domain.DelegationInput{DependsOn: in.DependsOn, DelegateMemberID: in.AssigneeMemberID, Question: strings.TrimSpace(in.Title + "\n" + in.Handoff)}
	if len(req.Question) > domain.MaxDelegationQuestionBytes {
		return nil, domain.Invalid
	}
	prior, err := assignmentRequests(tx, source.Scope, task.Assignment.ID)
	if err != nil {
		return nil, err
	}
	for _, result := range prior {
		if result.DelegateMemberID == req.DelegateMemberID && result.Question == req.Question {
			if !slices.Equal(result.DependsOn, req.DependsOn) {
				return nil, domain.Problem{Code: domain.Conflict, Message: "该分工已登记，请勿用不同的 depends_on 重复派工"}
			}
			if result.ID != "" {
				current, err := tx.Delegation(source.Scope, result.ID)
				if err == nil {
					return &current, nil
				}
				if !errors.Is(err, domain.NotFound) {
					return nil, err
				}
			}
			return &result, nil
		}
	}
	if len(prior) >= delegationLimit(p) {
		return nil, domain.Problem{Code: domain.Conflict, Message: "分工已达上限，请由负责人整合剩余工作"}
	}
	var result domain.WorkDelegation
	if task.ActiveAttemptID == "" {
		target, err := tx.Member(source.Scope, req.DelegateMemberID)
		if err != nil {
			return nil, err
		}
		if err = s.delegationEligibility(tx, target, task.ID); err != nil {
			return nil, err
		}
		if err := validatePrerequisites(req.DependsOn, "", prior); err != nil {
			return nil, err
		}
		result = domain.WorkDelegation{ID: newID(), DelegationPrerequisites: domain.DelegationPrerequisites{DependsOn: req.DependsOn}, Scope: source.Scope, TaskID: task.ID, AssignmentID: task.Assignment.ID, OwnerMemberID: owner.ID, DelegateMemberID: req.DelegateMemberID, Question: req.Question, Status: "queued"}
	} else {
		a, err := localCollaboration(tx, source.Scope, task.ID)
		if err != nil {
			return nil, err
		}
		if !toolActive(a.turn) && a.turn.State != domain.RunStarting {
			return nil, domain.PreconditionFailed
		}
		result, err = s.delegateWork(tx, events, a, admin.member.ID, rootBudgetCoordinatorSplit, req, "")
		if err != nil || result.ID == "" {
			return &result, err
		}
	}
	if result.NoticeMessageID == "" {
		notice, err := collaborationMessage(tx, source.Scope, task.ID, admin.member.ID, req.Question)
		if err != nil {
			return nil, err
		}
		result.NoticeMessageID = notice.ID
	}
	result.AuthorID = admin.member.ID
	metadata := result
	metadata.Question = ""
	err = tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: source.Scope, ActorID: admin.member.ID, Type: "split_work", EntityType: "assignment_request", EntityID: task.Assignment.ID, Payload: auditPayload(metadata), CreatedAt: now()})
	return &result, err
}

func (s *Service) launchAssignmentRequests(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task domain.TaskDetails) error {
	requests, err := assignmentRequests(tx, scope, task.Assignment.ID)
	if err != nil || len(requests) == 0 {
		return err
	}
	a, err := localCollaboration(tx, scope, task.ID)
	if err != nil {
		return err
	}
	for _, d := range requests {
		if d.Status != "queued" {
			continue
		}
		if d.ID != "" {
			if _, err := tx.Delegation(scope, d.ID); err == nil {
				continue
			} else if !errors.Is(err, domain.NotFound) {
				return err
			}
		}
		var reason string
		if teamCoordinator(a.policy, d.AuthorID) && memberAllowsTool(a.member, domain.ToolDelegateWork) {
			result, err := s.delegateWork(tx, events, a, d.AuthorID, rootBudgetCoordinatorSplit, domain.DelegationInput{DelegateMemberID: d.DelegateMemberID, Question: d.Question, DependsOn: d.DependsOn}, d.ID)
			if err == nil && result.ID != "" {
				continue
			}
			if err != nil && !errors.Is(err, domain.Forbidden) && !errors.Is(err, domain.Conflict) && !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Invalid) {
				return err
			}
			reason = result.Notice
		}
		noticeText := "分工未能启动，请负责人接手或重新安排：" + d.Question
		if reason != "" {
			noticeText = "分工未能启动（" + reason + "），请负责人接手或重新安排：" + d.Question
		}
		if _, err := recordTaskMessage(tx, events, scope, task.ID, domain.Platform, domain.SourcePlatform, noticeText); err != nil {
			return err
		}
	}
	return nil
}

func assignmentRequests(r domain.Reader, scope domain.Scope, assignment domain.ID) ([]domain.WorkDelegation, error) {
	events, err := r.AssignmentRequests(scope, assignment)
	if err != nil {
		return nil, err
	}
	var requests []domain.WorkDelegation
	for _, event := range events {
		var d domain.WorkDelegation
		if err := json.Unmarshal(event.Payload, &d); err != nil {
			return nil, err
		}
		m, err := r.Message(scope, d.NoticeMessageID)
		if err != nil {
			return nil, err
		}
		d.Question = m.Content
		requests = append(requests, d)
	}
	return requests, nil
}
