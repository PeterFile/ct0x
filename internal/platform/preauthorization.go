package platform

import (
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func splitTask(tx domain.Transaction, events *[]domain.Event, a access, in domain.TaskInput) (domain.Task, error) {
	parent, scope := a.task, a.turn.Scope
	m := parent.Mandate
	if a.attempt.ID == "" || parent.Status != domain.TaskOpen || m.Scope != scope || m.ParentMandateID != "" {
		return domain.Task{}, domain.Forbidden
	}
	p, err := policy(tx, scope)
	if err != nil {
		return domain.Task{}, err
	}
	if !p.Enabled || !p.AllowPreparation || !policyWorkerAllowed(p, a.member.ID) {
		return domain.Task{}, domain.Forbidden
	}
	if parent.Revision != m.TaskRevision || p.Revision != m.PolicyRevision {
		return domain.Task{}, domain.PreconditionFailed
	}
	active, err := tx.ActiveTasks(scope)
	if err != nil {
		return domain.Task{}, err
	}
	if len(active) >= admissionLimit(p) {
		return domain.Task{}, domain.Problem{Code: domain.Conflict, Message: "当前频道已达到任务准入上限"}
	}
	parentGrants, err := taskGrants(tx, scope, parent, a.member.ID)
	if err != nil {
		return domain.Task{}, err
	}
	grants := []domain.ID{}
	if readPreparationAllowed(p) {
		for _, grant := range parentGrants {
			if !grant.TaskOnly {
				grants = append(grants, grant.ID)
			}
		}
	}
	in.AssigneeMemberID = a.member.ID
	notice, err := recordMessage(tx, events, scope, a.member.ID, domain.SourceMember,
		preparationNoticeText(in.Title, in.Description, in.Requirement))
	if err != nil {
		return domain.Task{}, err
	}
	if err := recordTaskTextSources(tx, notice, domain.TaskTextSources{PreparationDescription: in.Description}); err != nil {
		return domain.Task{}, err
	}
	child, err := admitTask(tx, events, p, in, notice, admissionAuthority{source: notice.ID, kind: domain.PolicyAuthority,
		generation: 1, grants: grants, parent: m.ID})
	if err != nil {
		return child, err
	}
	facts, err := tx.ContextFacts(scope, parent.ID)
	if err != nil {
		return child, err
	}
	revision := int64(1)
	for _, fact := range slices.Backward(facts) {
		if fact.Kind != domain.FactConstraint || fact.TaskRevision != parent.Revision {
			continue
		}
		revision = max(revision+1, fact.Revision)
		fact.TaskID, fact.TaskRevision, fact.Revision = child.ID, child.Revision, revision
		if err := tx.InsertContextFact(fact); err != nil {
			return child, err
		}
	}
	return child, nil
}

func preparationNoticeText(title, description, requirement string) string {
	text := "准备子任务：" + title
	if description != "" {
		text += "\n准备事项：" + description
	}
	if requirement != "" {
		text += "\n补充要求：" + requirement
	}
	return text
}

func preparationGoal(r domain.Reader, scope domain.Scope, child taskPromptText) (string, error) {
	parent, err := r.Task(scope, child.parentTaskID)
	if err != nil {
		return "", err
	}
	text, err := loadTaskPromptText(r, scope, parent)
	if err != nil {
		return "", err
	}
	lines := []string{child.Title}
	if text.Title != "" {
		lines = append(lines, "父任务目标："+text.Title)
	}
	if text.Description != "" {
		lines = append(lines, "父任务要求："+text.Description)
	}
	if text.RequirementSourceID != "" {
		lines = append(lines, "父任务补充要求："+text.Requirement)
	}
	return strings.Join(lines, "\n"), nil
}
