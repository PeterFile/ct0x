package platform

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

var routineExpired = domain.Problem{Code: domain.PreconditionFailed, Message: "预览时刻已过，请重新查看下一次时间后确认。"}
var routineDuplicate = domain.Problem{Code: domain.Conflict, Message: "当前私聊已有相同任务，请查看定时工作。"}

func routineTarget(c domain.DirectChat, task string) domain.ScheduleTarget {
	return domain.ScheduleTarget{Kind: "direct_chat", BotID: c.BotID, ProjectID: c.ProjectID, DirectChatID: c.ID, Content: task}
}

func sameRoutineChat(c domain.DirectChat, p domain.Schedule) bool {
	return p.ExecutorBotID == c.BotID && p.Target == routineTarget(c, p.Target.Content)
}

func findRoutine(r domain.Reader, c domain.DirectChat, name string) (domain.Schedule, error) {
	plans, err := r.BotSchedules(c.BotID, domain.PageQuery{Limit: 50})
	if err != nil {
		return domain.Schedule{}, err
	}
	names := map[string]bool{name: true}
	for _, prefix := range []string{"", "计划", "定时任务", "定时工作"} {
		short := strings.TrimSpace(strings.TrimPrefix(name, prefix))
		for _, suffix := range []string{"", "的执行时间", "的时间", "执行时间", "时间"} {
			if key := strings.TrimSpace(strings.TrimSuffix(short, suffix)); key != "" {
				names[key] = true
			}
		}
	}
	var found domain.Schedule
	for _, p := range plans.Items {
		if !sameRoutineChat(c, p) || p.State == domain.ScheduleCompleted || p.State == domain.ScheduleDisabled || !names[p.Title] && !names[p.Target.Content] {
			continue
		}
		if found.ID != "" {
			return found, domain.Problem{Code: domain.Conflict, Message: "当前私聊有多个同名计划，请在侧栏选择要编辑的计划。"}
		}
		found = p
	}
	if found.ID == "" {
		return found, domain.Problem{Code: domain.NotFound, Message: "当前私聊没有这个计划，请核对名称。"}
	}
	return found, nil
}

func checkRoutineDuplicate(r domain.Reader, c domain.DirectChat, p domain.DirectRoutine) error {
	plans, err := r.BotSchedules(c.BotID, domain.PageQuery{Limit: 50})
	if err != nil {
		return err
	}
	for _, existing := range plans.Items {
		if !sameRoutineChat(c, existing) || p.Previous != nil && existing.ID == p.Previous.ID {
			continue
		}
		if existing.Target.Content != p.Target.Content {
			continue
		}
		a, b := existing.Rule, p.Rule
		if a.Kind == "interval" && b.Kind == "interval" {
			a.At, b.At = nil, nil
		}
		if a.Kind == "weekly" && b.Kind == "weekly" {
			a.Weekdays, b.Weekdays = slices.Clone(a.Weekdays), slices.Clone(b.Weekdays)
			slices.Sort(a.Weekdays)
			slices.Sort(b.Weekdays)
		}
		if p.Suggested || reflect.DeepEqual(a, b) {
			return routineDuplicate
		}
	}
	return nil
}

func (s *Service) routineCandidate(ctx context.Context, r domain.Reader, c domain.DirectChat, p domain.DirectRoutine) (domain.Schedule, time.Time, error) {
	var blank domain.Schedule
	if c.Branch != nil || p.ChatID != c.ID || p.Target != routineTarget(c, p.Target.Content) || !validRoutineZone(p.Timezone) || p.Rule.Timezone != "" && p.Rule.Timezone != p.Timezone {
		return blank, time.Time{}, domain.Forbidden
	}
	if err := checkRoutineDuplicate(r, c, p); err != nil {
		return blank, time.Time{}, err
	}
	if p.Previous != nil {
		current, err := r.Schedule(p.Previous.ID)
		if err != nil {
			return blank, time.Time{}, err
		}
		if !sameRoutineChat(c, current) || current.Target != p.Previous.Target || current.Version != p.Previous.Version || current.State != p.Previous.State {
			return blank, time.Time{}, scheduleChanged
		}
		return s.prepareEditedSchedule(ctx, r, current, domain.ScheduleEdit{Version: p.Previous.Version, Title: p.Title, Content: p.Target.Content, Rule: p.Rule})
	}
	in := p.ScheduleInput
	chat, err := s.resolveScheduleTarget(r, &in)
	if err != nil {
		return blank, time.Time{}, err
	}
	schedule, err := s.prepareNewSchedule(ctx, r, in, chat)
	if err != nil {
		return blank, time.Time{}, err
	}
	return schedule, *schedule.NextAt, nil
}

func (s *Service) previewRoutine(ctx context.Context, r domain.Reader, c domain.DirectChat, p *domain.DirectRoutine) error {
	if p.Rule.Kind == "interval" {
		p.Rule.At = nil
	}
	candidate, next, err := s.routineCandidate(ctx, r, c, *p)
	if err != nil {
		return err
	}
	at := now()
	if !next.After(at) || next.Year() > 9999 {
		return routineExpired
	}
	zone, _ := time.LoadLocation(p.Timezone)
	y, m, d := at.In(zone).Date()
	p.ReviewID, p.NextAt, p.ScheduleInput = newID(), next, candidate.ScheduleInput
	p.ExpiresAt = time.Date(y, m, d+1, 0, 0, 0, 0, zone).UTC()
	if p.ExpiresAt.After(next) {
		p.ExpiresAt = next
	}
	p.State = "pending"
	return nil
}

func routineNotice(tx domain.Transaction, c domain.DirectChat, text string) (domain.Message, error) {
	note := quotedMessage(domain.Scope{ProjectID: c.ProjectID}, domain.Platform, domain.SourcePlatform, text, domain.Message{})
	note.DirectChatID = c.ID
	return tx.InsertDirectMessage(note)
}

func routineProblem(err error) string {
	var problem domain.Problem
	if errors.As(err, &problem) && problem.Message != "" {
		return problem.Message
	}
	return "暂时无法核对定时工作，请先检查计划与当前私聊的设置。"
}

func (s *Service) localRoutine(ctx context.Context, tx domain.Transaction, c domain.DirectChat, bot domain.Bot, msg domain.Message, parsed routineText) (domain.DirectRoutineInput, error) {
	question := func(reason string) (domain.DirectRoutineInput, error) {
		_, err := routineNotice(tx, c, reason)
		return domain.DirectRoutineInput{}, err
	}
	if parsed.reason != "" {
		return question(parsed.reason)
	}
	in := domain.DirectRoutineInput{Timezone: parsed.zone, Action: "create_schedule"}
	p := domain.DirectRoutine{SourceID: msg.ID, ChatID: c.ID, BotVersion: bot.UpdatedAt, Timezone: parsed.zone}
	if parsed.name != "" {
		current, err := findRoutine(tx, c, parsed.name)
		if err != nil {
			return question(routineProblem(err))
		}
		in.Action, in.ScheduleID, in.Version = "edit_schedule", current.ID, current.Version
		if !parsed.explicitZone && current.Rule.Timezone != "" {
			if parsed.rule.Kind == "once" {
				return question("请注明单次执行的时区。")
			}
			in.Timezone, p.Timezone = current.Rule.Timezone, current.Rule.Timezone
			if parsed.rule.Timezone != "" {
				parsed.rule.Timezone = current.Rule.Timezone
			}
		}
		p.Previous = &current
		p.ScheduleInput = current.ScheduleInput
	} else {
		p.Title, p.Target = routineTitle(parsed.task), routineTarget(c, parsed.task)
	}
	if parsed.complex {
		return in, nil
	}
	p.Rule = parsed.rule
	if err := s.previewRoutine(ctx, tx, c, &p); err != nil {
		return question(routineProblem(err))
	}
	note, err := routineNotice(tx, c, "请确认定时工作")
	if err != nil {
		return domain.DirectRoutineInput{}, err
	}
	p.MessageID = note.ID
	return domain.DirectRoutineInput{}, tx.InsertDirectRoutine(p)
}

func (s *Service) DirectRoutine(ctx context.Context, chat, message domain.ID) (domain.DirectRoutine, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.DirectRoutine{}, domain.Forbidden
	}
	return view(ctx, s, func(r domain.Reader) (domain.DirectRoutine, error) {
		c, err := s.directChat(r, chat)
		if err != nil {
			return domain.DirectRoutine{}, err
		}
		p, err := r.DirectRoutine(c.ID, message)
		if err != nil {
			return p, err
		}
		if c.Branch != nil || p.Target != routineTarget(c, p.Target.Content) {
			return domain.DirectRoutine{}, domain.Forbidden
		}
		if p.State == "pending" && !now().Before(p.ExpiresAt) {
			p.State = "expired"
		}
		return p, nil
	})
}

func (s *Service) reviewRoutine(r domain.Reader, c domain.DirectChat, p domain.DirectRoutine) error {
	if err := checkDirectOutcome(r, c.ID); err != nil {
		return err
	}
	source, err := r.DirectMessage(c.ID, p.SourceID)
	if err != nil {
		return err
	}
	if source.SourceKind != domain.SourceUser || source.SenderID != c.OwnerID || source.ReplyToMessageID != "" || source.InheritedAuthor != "" || !routineEligible(source.Content) {
		return domain.Forbidden
	}
	files, err := r.DirectMessageFiles(c.ID, p.SourceID)
	if err != nil {
		return err
	}
	if len(files) != 0 || p.Suggested && p.SourceTurnID == "" {
		return domain.Forbidden
	}
	if p.SourceTurnID != "" {
		t, err := r.DirectTurn(p.SourceTurnID)
		if err != nil || t.Origin != domain.DirectLocalInput || t.MessageID != p.SourceID || t.ChatID != c.ID || t.State != domain.RunSucceeded || t.ReplyMessageID != p.MessageID || t.ContextThrough != source.Sequence {
			return domain.Forbidden
		}
		if t.Receipt == nil || t.Receipt.Provider == nil || t.Receipt.Provider.Outcome != domain.ModelResponse || t.Receipt.Interruption != "" || t.Receipt.WriteEvidence == domain.WriteInputNotSent || !p.Suggested && (len(t.Receipt.Tools) != 0 || t.Receipt.ToolsCropped) {
			return domain.Forbidden
		}
		if p.Suggested {
			valid, err := r.RepeatedDirectTask(t, t.UpdatedAt.AddDate(0, 0, -30))
			if err != nil {
				return err
			}
			if !valid {
				return domain.Forbidden
			}
		}
	}
	target, err := s.newDirectTarget(r, c.DirectChatInput)
	if err != nil {
		return err
	}
	if !target.bot.UpdatedAt.Equal(p.BotVersion) || p.Suggested && !target.bot.Primary {
		return domain.Problem{Code: domain.Conflict, Message: "Bot 配置或主 Bot 已变化，请重新提出计划。"}
	}
	return nil
}

func (s *Service) DecideDirectRoutine(ctx context.Context, chat, message domain.ID, in domain.DirectRoutineDecision, m domain.Mutation) (domain.DirectRoutine, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.DirectRoutine{}, domain.Forbidden
	}
	if in.ReviewID == "" || in.Action != "add" && in.Action != "update" && in.Action != "dismiss" && in.Action != "refresh" {
		return domain.DirectRoutine{}, domain.Invalid
	}
	var p domain.DirectRoutine
	var c domain.DirectChat
	result, err := guardedMutation(ctx, s, "decide_direct_routine", domain.LocalUser, message, m, func(tx domain.Transaction) error {
		var err error
		c, err = s.directChat(tx, chat)
		if err != nil {
			return err
		}
		p, err = tx.DirectRoutine(c.ID, message)
		if err != nil {
			return err
		}
		if c.Branch != nil || p.Target != routineTarget(c, p.Target.Content) || p.MessageID != message || p.ChatID != chat {
			return domain.Forbidden
		}
		return nil
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.DirectRoutine, error) {
		if p.State != "pending" || p.ReviewID != in.ReviewID {
			return p, scheduleChanged
		}
		if in.Action == "dismiss" {
			p.State = "dismissed"
		} else {
			if err := s.reviewRoutine(tx, c, p); err != nil {
				return p, err
			}
			if in.Action == "refresh" {
				if now().Before(p.ExpiresAt) {
					return p, domain.Conflict
				}
				if err := s.previewRoutine(ctx, tx, c, &p); err != nil {
					return p, err
				}
			} else {
				if (in.Action == "update") != (p.Previous != nil) {
					return p, domain.Invalid
				}
				if !now().Before(p.ExpiresAt) {
					return p, routineExpired
				}
				plan, next, err := s.routineCandidate(ctx, tx, c, p)
				if err != nil {
					return p, err
				}
				if !next.Equal(p.NextAt) || !now().Before(p.ExpiresAt) {
					return p, routineExpired
				}
				verb := "已创建"
				if p.Previous == nil {
					err = tx.InsertSchedule(plan)
					p.State = "created"
				} else {
					err = tx.EditSchedule(plan)
					p.State, verb = "updated", "已更新"
				}
				if err != nil {
					return p, err
				}
				stored, err := tx.Schedule(plan.ID)
				if err != nil {
					return p, err
				}
				note, err := routineNotice(tx, c, verb+"定时工作「"+strings.TrimSpace(stored.Title)+"」")
				if err != nil {
					return p, err
				}
				p.Saved, p.NoticeID = &stored, note.ID
			}
		}
		emit(events, domain.EventDirectChat, domain.Scope{}, c.ID)
		return p, tx.ResolveDirectRoutine(p, in.ReviewID)
	})
	if err == nil && result.Saved != nil {
		s.wakeSchedules()
	}
	return result, err
}
