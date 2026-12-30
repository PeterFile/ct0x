package platform

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) wakeSchedules() {
	select {
	case s.scheduleWake <- struct{}{}:
	default:
	}
}

func (s *Service) scheduleWork(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.scheduleWake:
		case <-timer.C:
		}
		delay, err := s.processSchedules(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("无法处理定时工作，稍后会重新核对记录")
			delay = 15 * time.Second
		}
		timer.Reset(delay)
	}
}

func (s *Service) processSchedules(ctx context.Context) (time.Duration, error) {
	var pending []domain.ScheduleRun
	var ready []domain.ID
	var deliveryErr error
	delay := time.Minute
	var id domain.ID
	var at time.Time
	err := s.read(ctx, func(r domain.Reader) error {
		var err error
		pending, err = r.PendingScheduleRuns()
		if err != nil {
			return err
		}
		deliveries, err := r.ScheduledDeliveries("")
		if err != nil {
			return err
		}
		if len(deliveries) > 0 {
			delay = time.Second
		}
		for _, d := range deliveries {
			state, _, err := scheduledDeliveryStatus(r, d)
			if err != nil {
				deliveryErr = err
				continue
			}
			if state != "" && d.RunState != state {
				ready = append(ready, d.RunID)
			}
		}
		id, at, err = r.NextSchedule()
		if errors.Is(err, domain.NotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, run := range ready {
		if err := s.finishScheduledDelivery(ctx, run); err != nil && !errors.Is(err, domain.NotFound) {
			deliveryErr = err
		}
	}
	if id != "" && !at.After(now()) {
		if err := s.claimSchedule(ctx, id); err != nil && !errors.Is(err, domain.NotFound) {
			return 0, err
		}
	}
	for _, run := range pending {
		if err := s.dispatchSchedule(ctx, run); err != nil && !errors.Is(err, domain.NotFound) {
			return 0, err
		}
	}
	if len(pending) > 0 {
		return 0, nil
	}
	if deliveryErr != nil {
		return 0, deliveryErr
	}
	if id == "" {
		return delay, nil
	}
	return min(delay, time.Until(at), 15*time.Second), nil
}

func (s *Service) claimSchedule(ctx context.Context, id domain.ID) error {
	return s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		p, err := tx.Schedule(id)
		if err != nil {
			return err
		}
		at := now()
		if p.State != domain.ScheduleActive || p.NextAt == nil || p.NextAt.After(at) {
			return nil
		}
		clock, err := newScheduleClock(p.Rule, time.Time{})
		if err != nil {
			return err
		}
		last, next, missed := clock.due(*p.NextAt, at)
		p.UpdatedAt = at
		p.LastSlot = &last
		p.NextAt = &next
		if next.IsZero() || next.Year() > 9999 {
			p.NextAt, p.State = nil, domain.ScheduleCompleted
		}
		slot := "scheduled:" + last.Format(time.RFC3339Nano)
		run := domain.ScheduleRun{ID: newID(), ScheduleID: p.ID, Version: p.Version, Trigger: "scheduled", State: domain.ScheduleRunning,
			ScheduledAt: last, StartedAt: at, Missed: missed}
		if p.ActiveRunID != "" {
			previous, err := tx.ScheduleRun(p.ActiveRunID)
			if err != nil {
				return err
			}
			if previous.Trigger == "scheduled" && awaitingScheduleDispatch(previous) {
				if p.Target.Kind == "inspection" && previous.Version == p.Version {
					previous.ScheduledAt = last
					previous.Missed += missed + 1
					if err := tx.CoalesceScheduledInspection(previous, slot); err != nil {
						return err
					}
					return tx.UpdateSchedule(p)
				}
				if err := settleSchedule(tx, previous, domain.ScheduleSkipped, "已错过后续执行时间，仅补跑最近一次"); err != nil {
					return err
				}
			} else {
				run.State, run.FinishedAt, run.Reason = domain.ScheduleSkipped, &at, "上一轮尚未结束，本次已跳过"
			}
		}
		if err := tx.InsertScheduleRun(run, slot); err != nil {
			return err
		}
		return tx.UpdateSchedule(p)
	})
}

func awaitingScheduleDispatch(run domain.ScheduleRun) bool {
	return run.State == domain.ScheduleRunning && run.TurnID == "" && run.ChannelResult == nil && run.InspectionID == ""
}

func unsentSchedule(tx domain.Transaction, id domain.ID) (domain.ScheduleRun, domain.Schedule, error) {
	x, err := tx.ScheduleRun(id)
	if err != nil {
		return x, domain.Schedule{}, err
	}
	if !awaitingScheduleDispatch(x) {
		return x, domain.Schedule{}, domain.Conflict
	}
	p, err := tx.Schedule(x.ScheduleID)
	if err != nil {
		return x, p, err
	}
	if p.Version != x.Version || p.State == domain.ScheduleDisabled || p.ActiveRunID != id {
		return x, p, scheduleChanged
	}
	return x, p, nil
}

func (s *Service) dispatchSchedule(ctx context.Context, run domain.ScheduleRun) error {
	p, err := s.Schedule(ctx, run.ScheduleID)
	if err != nil {
		return err
	}
	if p.ActiveRunID != run.ID {
		return nil
	}
	if p.NextAt != nil && !p.NextAt.After(now()) {
		return s.claimSchedule(ctx, p.ID)
	}
	if p.Target.Kind == "inspection" {
		err = s.startScheduledInspection(ctx, run.ID)
		if err == nil {
			return nil
		}
	} else if p.Target.Kind == "memory" {
		err = s.organizeScheduledMemory(ctx, p, run)
	} else {
		err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			x, current, err := unsentSchedule(tx, run.ID)
			if err != nil {
				return err
			}
			if channelScheduleKind(current.Target.Kind) {
				result, err := s.enqueueScheduledChannel(tx, events, current, x)
				if err != nil {
					return err
				}
				return tx.BindScheduledDelivery(x.ID, result)
			}
			chat, err := s.resolveScheduleTarget(tx, &current.ScheduleInput)
			if err != nil {
				return err
			}
			if chat.ProjectID != p.Target.ProjectID {
				return domain.Forbidden
			}
			turn := newID()
			admission, err := s.admitDirectMessage(ctx, tx, chat, turn, false)
			if err != nil {
				return err
			}
			if current.Target.Kind == "new_direct_chat" {
				if err := tx.InsertDirectChat(chat); err != nil {
					return err
				}
			}
			in := domain.DirectMessageInput{Content: current.Target.Content}
			result, err := s.enqueueDirectMessage(ctx, tx, events, chat, in, turn, admission, domain.DirectScheduledInput)
			if err != nil {
				return err
			}
			x.DirectChatID, x.TurnID, x.MessageID = chat.ID, turn, result.Message.ID
			return tx.UpdateScheduleRun(x)
		})
		if err == nil {
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		x, current, check := unsentSchedule(tx, run.ID)
		switch {
		case errors.Is(check, domain.Conflict):
			return nil
		case errors.Is(check, scheduleChanged):
			if current.Target.Kind == "inspection" {
				g, lookup := tx.InspectionGrant(current.Target.GrantID)
				if errors.Is(lookup, domain.NotFound) || g.RevokedAt != nil {
					return settleSchedule(tx, x, domain.ScheduleSkipped, "原巡检授权已失效，未发起巡检")
				}
				if lookup != nil {
					return lookup
				}
			}
			return settleSchedule(tx, x, domain.ScheduleSkipped, "计划已更改，未执行旧请求")
		case check != nil:
			return check
		case current.Target.Kind == "inspection":
			if errors.Is(err, inspectionBusy) {
				return settleSchedule(tx, x, domain.ScheduleSkipped, "已有巡检正在进行，本次已跳过")
			}
			return settleSchedule(tx, x, domain.ScheduleFailed, inspectionReason(err))
		case err == nil:
			return settleSchedule(tx, x, domain.ScheduleSucceeded, "没有需要移出的完全重复记忆")
		case current.Target.Kind == "memory":
			return settleSchedule(tx, x, domain.ScheduleFailed, "无法核对记忆版本或来源，请先检查记忆和文档冲突")
		case channelScheduleKind(current.Target.Kind):
			return settleSchedule(tx, x, domain.ScheduleFailed, "未能投递到频道或任务子区，请核对目标、负责人、执行资格和预算")
		case errors.Is(err, domain.NotFound) || errors.Is(err, domain.Forbidden):
			return settleSchedule(tx, x, domain.ScheduleFailed, "私聊、Bot 或关联项目已不可用")
		default:
			return settleSchedule(tx, x, domain.ScheduleFailed, "私聊未能入队，请检查执行资格、额度、预算和上一轮状态")
		}
	})
}

func settleSchedule(tx domain.Transaction, run domain.ScheduleRun, state domain.ScheduleRunState, reason string) error {
	if run.FinishedAt != nil {
		return nil
	}
	run.State, run.Reason = state, reason
	if state == domain.ScheduleUnknown {
		return tx.UpdateScheduleRun(run)
	}
	at := now()
	run.FinishedAt = &at
	if run.Trigger == "scheduled" && state != domain.ScheduleSkipped {
		p, err := tx.Schedule(run.ScheduleID)
		if err != nil {
			return err
		}
		if p.Version == run.Version {
			p.UpdatedAt = at
			if state == domain.ScheduleSucceeded {
				p.ConsecutiveFailures = 0
			} else {
				p.ConsecutiveFailures++
				if p.ConsecutiveFailures >= 3 || p.Rule.Kind == "once" {
					p.State, p.NextAt = domain.ScheduleAutoPaused, nil
					p.Version++
					run.DeadLetter = true
				}
			}
			if err := tx.UpdateSchedule(p); err != nil {
				return err
			}
		}
	}
	return tx.UpdateScheduleRun(run)
}

func finishScheduledDirect(tx domain.Transaction, t domain.DirectTurn) error {
	run, err := tx.ScheduledDirectTurn(t.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if run.DirectChatID != t.ChatID || run.MessageID != t.MessageID {
		return domain.PreconditionFailed
	}
	if t.ReplyMessageID != "" {
		run.MessageID = t.ReplyMessageID
	}
	switch t.State {
	case domain.RunSucceeded:
		return settleSchedule(tx, run, domain.ScheduleSucceeded, "")
	case domain.RunFailed, domain.RunNotStarted, domain.RunAborted:
		return settleSchedule(tx, run, domain.ScheduleFailed, "私聊未完成，请查看原对话中的执行结果")
	case domain.RunUnknown:
		return settleSchedule(tx, run, domain.ScheduleUnknown, "执行结果待核对，请打开原私聊处理，未重发")
	default:
		return domain.PreconditionFailed
	}
}
