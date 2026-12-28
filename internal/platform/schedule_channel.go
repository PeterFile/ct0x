package platform

import (
	"errors"
	"fmt"
	"time"

	"agentworkspace/internal/domain"
)

func validateScheduledChannel(t domain.ScheduleTarget) error {
	if t.ProjectID == "" || t.DirectChatID != "" || t.AllowDuplicateRemoval {
		return domain.Invalid
	}
	if err := validateMessageInput(domain.MessageInput{Content: t.Content}); err != nil {
		return err
	}
	if chatFileLink.MatchString(t.Content) {
		return domain.Problem{Code: domain.Invalid, Message: "定时工作不能复用附件链接"}
	}
	if t.Kind == "new_channel" {
		if t.BotID == "" || t.ChannelID != "" || t.MemberID != "" || t.TaskID != "" || t.AssignmentID != "" {
			return domain.Invalid
		}
		return nil
	}
	if t.ChannelID == "" || t.MemberID == "" || t.BotID != "" {
		return domain.Invalid
	}
	switch t.Kind {
	case "channel", "new_subarea":
		if t.TaskID != "" || t.AssignmentID != "" {
			return domain.Invalid
		}
	case "subarea":
		if t.TaskID == "" {
			return domain.Invalid
		}
		return validateTaskInputSize(t.Content)
	default:
		return domain.Invalid
	}
	return nil
}

type scheduledChannelTarget struct {
	scope  domain.Scope
	policy domain.Policy
	task   domain.TaskDetails
}

func (s *Service) resolveScheduledChannel(r domain.Reader, in *domain.ScheduleInput, admission bool) error {
	_, err := s.scheduledChannelTarget(r, &in.Target, admission)
	return err
}

func (s *Service) scheduledChannelTarget(r domain.Reader, t *domain.ScheduleTarget, admission bool) (target scheduledChannelTarget, err error) {
	if err := validateScheduledChannel(*t); err != nil {
		return target, err
	}
	target.scope = domain.Scope{ProjectID: t.ProjectID, ChannelID: t.ChannelID}
	var member domain.Member
	var node *executionNode
	if t.Kind == "new_channel" {
		project, err := r.Project(t.ProjectID)
		if err != nil {
			return target, err
		}
		if project.ArchivedAt != nil {
			return target, archivedScope
		}
		bot, err := r.Bot(t.BotID)
		if err != nil {
			return target, err
		}
		if bot.WorkspaceID != project.WorkspaceID {
			return target, domain.Forbidden
		}
		node, err = s.executionNode(project.NodeID)
		if err != nil {
			return target, err
		}
		applyBot(&member.MemberInput, bot)
	} else {
		setup, err := s.channelSetup(r, target.scope)
		if err != nil {
			return target, err
		}
		node, target.policy = setup.node, setup.policy
		member, err = r.Member(target.scope, t.MemberID)
		if err != nil {
			return target, err
		}
		if member.Status != domain.MemberActive || member.TaskID != "" && member.TaskID != t.TaskID || !policyWorkerAllowed(target.policy, member.ID) {
			return target, ownerUnavailable
		}
	}
	if t.Kind == "subarea" {
		task, err := r.Task(target.scope, t.TaskID)
		if err != nil {
			return target, err
		}
		if err := activeChatAssignment(task); err != nil {
			return target, err
		}
		if task.AssigneeMemberID != t.MemberID || task.Assignment.MemberID != t.MemberID || task.Mandate.AssigneeMemberID != t.MemberID {
			return target, domain.Forbidden
		}
		if task.PauseState != "" || (admission || t.AssignmentID != "") && t.AssignmentID != task.Assignment.ID {
			return target, domain.Problem{Code: domain.PreconditionFailed, Message: "任务已暂停或原分派已变化，请核对任务和负责人"}
		}
		if _, err := taskAuthority(r, target.scope, task); err != nil {
			return target, err
		}
		t.AssignmentID, target.task = task.Assignment.ID, task
	}
	if !admission {
		return target, nil
	}
	w := domain.Wakeup{ID: newID(), Scope: target.scope, MemberID: t.MemberID, TaskID: t.TaskID, AssignmentID: t.AssignmentID, Reason: "message"}
	if t.TaskID != "" {
		w.Reason = "task_input"
	}
	d, executor, err := s.chooseTaskExecutor(r, node, member, w, target.task, now())
	if err != nil {
		return target, err
	}
	if d.blocked != nil {
		return target, d.blocked
	}
	if executor != nil && executor.Status == domain.SwitchReady {
		return target, staleExecutorSwitch
	}
	status := s.assignedStatus(node, d.route.ProviderID, domain.AccountPolicy{AccountID: d.route.AccountID})
	if !canScheduleMemberOn(node.Transport, status, d.route.Model) || !routeModelSupported(status, d.route.Model, d.route.ThinkingLevel) {
		return target, ownerUnavailable
	}
	if d.budget == nil {
		report, err := ExecutionBudget(r, domain.Turn{Scope: w.Scope, MemberID: w.MemberID, TaskID: w.TaskID})
		if err != nil {
			return target, err
		}
		d.budget = &report
	}
	if len(d.budget.Limits) > 0 && !d.subscription {
		_, err = EstimateBudget(*d.budget, d.route.ProviderID, d.route.Model)
	}
	return target, err
}

func scheduledChannelTitle(p domain.Schedule, run domain.ScheduleRun) string {
	at := run.ScheduledAt.Local()
	if p.Rule.Timezone != "" {
		if zone, err := time.LoadLocation(p.Rule.Timezone); err == nil {
			at = at.In(zone)
		}
	}
	return p.Title + " · " + at.Format("2006-01-02 15:04:05 -07:00")
}

func (s *Service) enqueueScheduledChannel(tx domain.Transaction, events *[]domain.Event, p domain.Schedule, run domain.ScheduleRun) (domain.ScheduleChannelResult, error) {
	var out domain.ScheduleChannelResult
	t := p.Target
	target, err := s.scheduledChannelTarget(tx, &t, true)
	if err != nil {
		return out, err
	}
	out.Scope, out.MemberID, out.TaskID = target.scope, t.MemberID, t.TaskID
	title := scheduledChannelTitle(p, run)
	switch t.Kind {
	case "new_channel":
		channel, err := createEmptyChannel(tx, events, t.ProjectID, domain.ChannelInput{Name: title})
		if errors.Is(err, domain.Conflict) {
			channel, err = createEmptyChannel(tx, events, t.ProjectID, domain.ChannelInput{Name: fmt.Sprintf("%s · %.8s", title, run.ID)})
		}
		if err != nil {
			return out, err
		}
		out.ChannelID = channel.ID
		member, err := saveMember(tx, out.Scope, "", domain.LocalUser, domain.MemberInput{BotID: t.BotID}, "", domain.ManualJoin)
		if err != nil {
			return out, err
		}
		out.MemberID, channel.DefaultChatMemberID = member.ID, member.ID
		if err := tx.SaveChannelMetadata(channel); err != nil {
			return out, err
		}
		emit(events, domain.EventMember, out.Scope, member.ID)
	case "new_subarea":
		input := domain.TaskInput{Title: title, Description: t.Content, AssigneeMemberID: t.MemberID}
		task, err := createTask(tx, events, out.Scope, input, nil)
		if err != nil {
			return out, err
		}
		out.TaskID, target.task.Task = task.ID, task
	}
	input := domain.MessageInput{Content: t.Content, RecipientMemberIDs: []domain.ID{out.MemberID}, TaskID: out.TaskID, SubareaID: out.TaskID}
	sent, err := sendMessage(tx, events, out.Scope, input, domain.Platform, domain.SourcePlatform)
	if err != nil {
		return out, err
	}
	out.MessageID = sent.Message.ID
	switch t.Kind {
	case "new_subarea":
		auth := admissionAuthority{source: out.MessageID, kind: domain.ExplicitAuthority, generation: 1}
		_, assignment, err := assignAuthorized(tx, out.Scope, target.task.Task, out.MemberID, target.policy, auth)
		if err != nil {
			return out, err
		}
		if _, err := recordAnnouncement(tx, events, out.Scope, out.TaskID, domain.Platform, domain.SourcePlatform, "已安排任务："+title); err != nil {
			return out, err
		}
		_, err = queueNewTask(tx, events, out.Scope, target.task.Task, assignment, sent.Message)
		return out, err
	case "subarea":
		_, err = addAuthorizedWorkInput(tx, events, target.task, target.policy, domain.WorkInput{Content: t.Content}, sent.Message)
	default:
		err = queueChatMessage(tx, events, sent.Message, out.MemberID)
	}
	return out, err
}
