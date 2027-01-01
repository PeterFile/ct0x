package platform

import (
	"context"
	"errors"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) PreviewSchedule(ctx context.Context, in domain.SchedulePreviewInput) (domain.SchedulePreview, error) {
	var result domain.SchedulePreview
	var c scheduleClock
	var err error
	at := now()
	if in.ScheduleID == "" {
		if in.Version != 0 {
			return result, domain.Invalid
		}
		c, err = newScheduleClock(in.ScheduleRule, at)
	} else {
		p, readErr := s.Schedule(ctx, in.ScheduleID)
		if readErr != nil {
			return result, readErr
		}
		if p.Version != in.Version {
			return result, scheduleChanged
		}
		c, err = prepareScheduleEdit(&p, in.ScheduleRule, at)
		at = scheduleBoundary(p, at)
	}
	if err != nil {
		return result, err
	}
	for range 3 {
		at = c.next(at)
		if at.IsZero() || at.Year() > 9999 {
			break
		}
		result.Times = append(result.Times, at)
	}
	return result, nil
}

func (s *Service) Schedules(ctx context.Context, q domain.PageQuery) (domain.Page[domain.Schedule], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Schedule], error) { return r.Schedules(q) })
}

func (s *Service) BotSchedules(ctx context.Context, bot domain.ID, q domain.PageQuery) (domain.Page[domain.Schedule], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Schedule], error) {
		if _, err := r.Bot(bot); err != nil {
			return domain.Page[domain.Schedule]{}, err
		}
		return r.BotSchedules(bot, q)
	})
}

func (s *Service) Schedule(ctx context.Context, id domain.ID) (domain.Schedule, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Schedule, error) { return r.Schedule(id) })
}

func channelScheduleKind(kind string) bool {
	switch kind {
	case "channel", "new_channel", "subarea", "new_subarea":
		return true
	}
	return false
}

func (s *Service) resolveScheduleTarget(r domain.Reader, in *domain.ScheduleInput) (domain.DirectChat, error) {
	t := &in.Target
	var chat domain.DirectChat
	if t.Kind != "inspection" && t.GrantID != "" {
		return chat, domain.Invalid
	}
	if channelScheduleKind(t.Kind) {
		_, err := s.scheduledChannelTarget(r, t, false)
		return chat, err
	}
	if t.ChannelID != "" || t.MemberID != "" || t.TaskID != "" || t.AssignmentID != "" {
		return chat, domain.Invalid
	}
	if t.Kind == "inspection" {
		_, err := s.scheduledInspectionAccess(r, *t)
		return chat, err
	}
	if t.Kind == "memory" {
		if !t.AllowDuplicateRemoval || t.Content != "" || t.ProjectID != "" || t.DirectChatID != "" || t.BotID == "" {
			return chat, domain.Problem{Code: domain.Invalid, Message: "请指定 Bot 并明确允许自动移出完全重复的记忆"}
		}
		_, err := r.Bot(t.BotID)
		return chat, err
	}
	if t.BotID == "" || t.AllowDuplicateRemoval {
		return chat, domain.Invalid
	}
	if err := validateMessageInput(domain.MessageInput{Content: t.Content}); err != nil {
		return chat, err
	}
	if chatFileLink.MatchString(t.Content) {
		return chat, domain.Problem{Code: domain.Invalid, Message: "定时私聊不能复用附件链接"}
	}
	switch t.Kind {
	case "direct_chat":
		if t.DirectChatID == "" {
			return chat, domain.Invalid
		}
		current, err := s.directChat(r, t.DirectChatID)
		if err != nil {
			return chat, err
		}
		if current.BotID != t.BotID || t.ProjectID != "" && current.ProjectID != t.ProjectID {
			return chat, domain.Forbidden
		}
		t.ProjectID, chat = current.ProjectID, current
	case "new_direct_chat":
		if t.DirectChatID != "" {
			return chat, domain.Invalid
		}
		input := domain.DirectChatInput{Title: in.Title, BotID: t.BotID, ProjectID: t.ProjectID}
		target, err := s.newDirectTarget(r, input)
		if err != nil {
			return chat, err
		}
		chat = newDirectChat(input, target)
	default:
		return chat, domain.Invalid
	}
	return chat, nil
}

func (s *Service) admitSchedule(ctx context.Context, r domain.Reader, in *domain.ScheduleInput, chat domain.DirectChat) (domain.ID, error) {
	if channelScheduleKind(in.Target.Kind) {
		target, err := s.scheduledChannelTarget(r, &in.Target, true)
		return target.botID, err
	}
	if in.Target.Kind == "inspection" {
		a, err := s.scheduledInspectionAccess(r, in.Target)
		if err != nil {
			return "", err
		}
		_, err = s.inspectionBudget(r, a, domain.Turn{Scope: a.grant.Scope, MemberID: a.member.ID, CreatedAt: now()})
		return in.Target.BotID, err
	}
	if chat.ID == "" {
		return in.Target.BotID, nil
	}
	_, err := s.admitDirectMessage(ctx, r, chat, newID(), false)
	return in.Target.BotID, err
}

func prepareScheduleClock(in *domain.ScheduleInput, bot domain.ID, after time.Time) (scheduleClock, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || !validDirectTitle(in.Title) {
		return scheduleClock{}, domain.Problem{Code: domain.Invalid, Message: "请填写不超过 120 字的计划名称"}
	}
	if bot != "" && in.Rule.Kind == "interval" && in.Rule.IntervalMinutes < 5 {
		return scheduleClock{}, domain.Problem{Code: domain.Invalid, Message: "Bot 定时工作的间隔不能少于 5 分钟"}
	}
	clock, err := newScheduleClock(in.Rule, after)
	in.Rule = clock.rule
	return clock, err
}

func (s *Service) prepareNewSchedule(ctx context.Context, tx domain.Reader, in domain.ScheduleInput, chat domain.DirectChat) (domain.Schedule, error) {
	bot, err := s.admitSchedule(ctx, tx, &in, chat)
	if err != nil {
		return domain.Schedule{}, err
	}
	at := now()
	c, err := prepareScheduleClock(&in, bot, at)
	if err != nil {
		return domain.Schedule{}, err
	}
	if bot != "" {
		count, err := tx.BotScheduleCount(bot)
		if err != nil {
			return domain.Schedule{}, err
		}
		if count >= 50 {
			return domain.Schedule{}, domain.Problem{Code: domain.Conflict, Message: "该 Bot 已有 50 个定时计划，请先停用不再需要的计划"}
		}
	}
	next := c.next(at)
	p := domain.Schedule{ScheduleInput: in, ID: newID(), Version: 1, State: domain.ScheduleActive, NextAt: &next, CreatedAt: at, UpdatedAt: at}

	p.ExecutorBotID = bot
	return p, nil
}

func (s *Service) CreateSchedule(ctx context.Context, in domain.ScheduleInput, m domain.Mutation) (domain.Schedule, error) {
	var chat domain.DirectChat
	id, err := commitWith(ctx, s.updateRecords, localMutation("create_schedule", "workspace", m), func(tx domain.Transaction) error {
		var err error
		chat, err = s.resolveScheduleTarget(tx, &in)
		return err
	}, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		p, err := s.prepareNewSchedule(ctx, tx, in, chat)
		if err != nil {
			return "", err
		}
		return p.ID, tx.InsertSchedule(p)
	})
	if err != nil {
		return domain.Schedule{}, err
	}
	s.wakeSchedules()
	return s.Schedule(ctx, id)
}

var scheduleChanged = domain.Problem{Code: domain.PreconditionFailed, Message: "计划已变化，请刷新后重试"}

func scheduleBoundary(p domain.Schedule, at time.Time) time.Time {
	if p.LastSlot != nil && p.LastSlot.After(at) {
		return *p.LastSlot
	}
	return at
}

func prepareScheduleEdit(p *domain.Schedule, rule domain.ScheduleRule, at time.Time) (scheduleClock, error) {
	if p.Rule.Kind == "interval" && p.Rule.At != nil && rule.Kind == "interval" && p.Rule.IntervalMinutes == rule.IntervalMinutes &&
		(rule.At == nil || rule.At.Equal(*p.Rule.At)) {
		rule.At, at = p.Rule.At, time.Time{}
	}
	p.Rule = rule
	return prepareScheduleClock(&p.ScheduleInput, p.ExecutorBotID, at)
}

func (s *Service) prepareEditedSchedule(ctx context.Context, tx domain.Reader, p domain.Schedule, in domain.ScheduleEdit) (domain.Schedule, time.Time, error) {
	if p.Version != in.Version {
		return domain.Schedule{}, time.Time{}, scheduleChanged
	}
	if p.ExecutorBotID == "" || in.AllowDuplicateRemoval != p.Target.AllowDuplicateRemoval {
		return domain.Schedule{}, time.Time{}, domain.Invalid
	}
	if p.Target.Kind == "subarea" && p.Target.AssignmentID == "" {
		return domain.Schedule{}, time.Time{}, scheduleChanged
	}
	if p.State == domain.ScheduleDisabled || p.State == domain.ScheduleCompleted {
		return domain.Schedule{}, time.Time{}, domain.Problem{Code: domain.Conflict, Message: "计划已停用或结束，无法再编辑"}
	}
	if p.ActiveRunID != "" {
		return domain.Schedule{}, time.Time{}, domain.Problem{Code: domain.Conflict, Message: "请先核对上一轮的运行结果"}
	}
	at := now()
	p.Title, p.Target.Content = in.Title, in.Content
	clock, err := prepareScheduleEdit(&p, in.Rule, at)
	if err != nil {
		return domain.Schedule{}, time.Time{}, err
	}
	chat, err := s.resolveScheduleTarget(tx, &p.ScheduleInput)
	if err != nil {
		return domain.Schedule{}, time.Time{}, err
	}
	if _, err := s.admitSchedule(ctx, tx, &p.ScheduleInput, chat); err != nil {
		return domain.Schedule{}, time.Time{}, err
	}
	next := clock.next(scheduleBoundary(p, at))
	if p.State == domain.ScheduleActive {
		if next.IsZero() || next.Year() > 9999 {
			return domain.Schedule{}, time.Time{}, domain.Problem{Code: domain.Invalid, Message: "请设置将来的首次运行时间"}
		}
		p.NextAt = &next
	} else if p.State == domain.ScheduleAutoPaused && p.Rule.Kind == "once" {
		p.State = domain.SchedulePaused
	}
	p.Version++
	p.UpdatedAt = at

	return p, next, nil
}

func (s *Service) EditSchedule(ctx context.Context, id domain.ID, in domain.ScheduleEdit, m domain.Mutation) (domain.Schedule, error) {
	var p domain.Schedule
	_, err := commitWith(ctx, s.updateRecords, localMutation("edit_schedule", id, m), func(tx domain.Transaction) error {
		var err error
		p, err = tx.Schedule(id)
		return err
	}, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		updated, _, err := s.prepareEditedSchedule(ctx, tx, p, in)
		if err != nil {
			return "", err
		}
		return id, tx.EditSchedule(updated)
	})
	if err != nil {
		return domain.Schedule{}, err
	}
	s.wakeSchedules()
	return s.Schedule(ctx, id)
}

func (s *Service) ChangeSchedule(ctx context.Context, id domain.ID, in domain.ScheduleAction, m domain.Mutation) (domain.Schedule, error) {
	var p domain.Schedule
	_, err := commitWith(ctx, s.updateRecords, localMutation("change_schedule", id, m), func(tx domain.Transaction) error {
		var err error
		p, err = tx.Schedule(id)
		return err
	}, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		if p.Version != in.Version {
			return "", scheduleChanged
		}
		if p.State == domain.ScheduleDisabled {
			return "", domain.Conflict
		}
		at := now()
		switch in.Action {
		case "pause":
			if p.State != domain.ScheduleActive {
				return "", domain.Conflict
			}
			p.State, p.NextAt = domain.SchedulePaused, nil
		case "disable":
			p.State, p.NextAt = domain.ScheduleDisabled, nil
		case "resume":
			if p.State != domain.SchedulePaused && p.State != domain.ScheduleAutoPaused {
				return "", domain.Conflict
			}
			if p.ActiveRunID != "" {
				return "", domain.Problem{Code: domain.Conflict, Message: "请先核对上一轮的运行结果"}
			}
			if p.Target.Kind == "subarea" && p.Target.AssignmentID == "" {
				return "", scheduleChanged
			}
			chat, err := s.resolveScheduleTarget(tx, &p.ScheduleInput)
			if err != nil {
				return "", err
			}
			if _, err := s.admitSchedule(ctx, tx, &p.ScheduleInput, chat); err != nil {
				return "", err
			}
			clock, err := newScheduleClock(p.Rule, time.Time{})
			if err != nil {
				return "", err
			}
			next := clock.next(scheduleBoundary(p, at))
			if next.IsZero() {
				return "", domain.Problem{Code: domain.Conflict, Message: "单次计划的时间已过，可手动运行一次"}
			}
			p.NextAt, p.State, p.ConsecutiveFailures = &next, domain.ScheduleActive, 0
		default:
			return "", domain.Invalid
		}
		p.UpdatedAt = at
		p.Version++
		return id, tx.UpdateSchedule(p)
	})
	if err != nil {
		return domain.Schedule{}, err
	}
	s.wakeSchedules()
	return s.Schedule(ctx, id)
}

func (s *Service) RunSchedule(ctx context.Context, id domain.ID, version int64, m domain.Mutation) (domain.ScheduleRun, error) {
	var p domain.Schedule
	runID, err := commitWith(ctx, s.updateRecords, localMutation("run_schedule", id, m), func(tx domain.Transaction) error {
		var err error
		p, err = tx.Schedule(id)
		return err
	}, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		if version != p.Version {
			return "", scheduleChanged
		}
		if p.State == domain.ScheduleDisabled || p.State == domain.ScheduleAutoPaused && p.Rule.Kind != "once" {
			return "", domain.Problem{Code: domain.Conflict, Message: "计划已停用或自动暂停，无法直接运行"}
		}
		if p.ActiveRunID != "" {
			return p.ActiveRunID, nil
		}
		if p.Target.Kind == "inspection" {
			if _, err := s.scheduledInspectionAccess(tx, p.Target); err != nil {
				return "", err
			}
		}
		at := now()
		run := domain.ScheduleRun{ID: newID(), ScheduleID: id, Version: version, Trigger: "manual", State: domain.ScheduleRunning, ScheduledAt: at, StartedAt: at}
		return run.ID, tx.InsertScheduleRun(run, "manual:"+hash(m.Key))
	})
	if err != nil {
		return domain.ScheduleRun{}, err
	}
	s.wakeSchedules()
	return view(ctx, s, func(r domain.Reader) (domain.ScheduleRun, error) {
		run, err := r.ScheduleRun(runID)
		if err != nil {
			return run, err
		}
		return s.visibleScheduleRun(r, run)
	})
}

func (s *Service) visibleScheduleRun(r domain.Reader, run domain.ScheduleRun) (domain.ScheduleRun, error) {
	if run.DirectChatID != "" {
		if _, err := s.readableDirectChat(r, run.DirectChatID); err != nil {
			if !errors.Is(err, domain.Forbidden) && !errors.Is(err, domain.NotFound) {
				return domain.ScheduleRun{}, err
			}
			run.DirectChatID, run.TurnID, run.MessageID = "", "", ""
		}
	}
	return run, nil
}

func (s *Service) ScheduleRuns(ctx context.Context, id domain.ID, q domain.PageQuery) (domain.ScheduleRunPage, error) {
	return view(ctx, s, func(r domain.Reader) (domain.ScheduleRunPage, error) {
		plan, err := r.Schedule(id)
		if err != nil {
			return domain.ScheduleRunPage{}, err
		}
		page, err := r.ScheduleRuns(plan, q)
		if err != nil {
			return domain.ScheduleRunPage{}, err
		}
		active := plan.ActiveRunID
		for i, run := range page.Items {
			page.Items[i], err = s.visibleScheduleRun(r, run)
			if err != nil {
				return domain.ScheduleRunPage{}, err
			}
			if run.ID == active {
				active = ""
			}
		}
		result := domain.ScheduleRunPage{Page: page}
		if active != "" && plan.ExecutorBotID != "" {
			run, err := r.ScheduleRun(active)
			if err != nil {
				return domain.ScheduleRunPage{}, err
			}
			if run.ScheduleID != id {
				return domain.ScheduleRunPage{}, domain.NotFound
			}
			run, err = s.visibleScheduleRun(r, run)
			if err != nil {
				return domain.ScheduleRunPage{}, err
			}
			result.ActiveRun = &run
		}
		return result, nil
	})
}

func (s *Service) scheduleFailure(r domain.Reader, run domain.ScheduleRun) (domain.ScheduleFailure, error) {
	if !run.DeadLetter {
		return domain.ScheduleFailure{}, domain.NotFound
	}
	p, err := r.Schedule(run.ScheduleID)
	if err != nil {
		return domain.ScheduleFailure{}, err
	}
	run, err = s.visibleScheduleRun(r, run)
	return domain.ScheduleFailure{Run: run, Schedule: p, ArchivedAt: run.ArchivedAt}, err
}

func (s *Service) ScheduleFailures(ctx context.Context, state string, q domain.PageQuery) (domain.Page[domain.ScheduleFailure], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ScheduleFailure], error) {
		var page domain.Page[domain.ScheduleFailure]
		if state != "" && state != "open" && state != "archived" {
			return page, domain.Invalid
		}
		result, err := r.ScheduleFailures(state == "archived", q)
		if err != nil {
			return page, err
		}
		page.NextCursor = result.NextCursor
		page.Items = make([]domain.ScheduleFailure, len(result.Items))
		for i, x := range result.Items {
			page.Items[i], err = s.scheduleFailure(r, x)
			if err != nil {
				return domain.Page[domain.ScheduleFailure]{}, err
			}
		}
		return page, nil
	})
}

func (s *Service) ArchiveScheduleFailure(ctx context.Context, id domain.ID, m domain.Mutation) (domain.ScheduleFailure, error) {
	var x domain.ScheduleRun
	_, err := commitWith(ctx, s.updateRecords, localMutation("archive_schedule_failure", id, m), func(tx domain.Transaction) error {
		var err error
		x, err = tx.ScheduleRun(id)
		if err == nil && !x.DeadLetter {
			return domain.NotFound
		}
		return err
	}, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		if x.ArchivedAt != nil {
			return id, nil
		}
		at := now()
		x.ArchivedAt = &at
		return id, tx.UpdateScheduleRun(x)
	})
	if err != nil {
		return domain.ScheduleFailure{}, err
	}
	return view(ctx, s, func(r domain.Reader) (domain.ScheduleFailure, error) {
		run, err := r.ScheduleRun(id)
		if err != nil {
			return domain.ScheduleFailure{}, err
		}
		return s.scheduleFailure(r, run)
	})
}
