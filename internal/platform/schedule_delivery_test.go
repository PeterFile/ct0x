package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
)

func scheduledDeliveryTarget(f fixture, member domain.ID) domain.ScheduleTarget {
	return domain.ScheduleTarget{Kind: "channel", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, MemberID: member, Content: "汇总已核对的数据"}
}

func TestScheduledDeliveryUnknownSurvivesRestart(t *testing.T) {
	f, member := startChatRecovery(t)
	p := f.schedule(t, scheduledDeliveryTarget(f, member.ID), domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	first := f.runSchedule(t, p, "one")
	nextRun(t, f.p)
	before := f.waitSchedule(t, p.ID, 1, domain.ScheduleUnknown)
	if before.ID != first.ID || before.ChannelResult == nil || before.ChannelResult.TurnID == "" || strings.Contains(before.Reason, "private-reason") {
		t.Fatal(before)
	}
	link := *before.ChannelResult
	f.executor = recoveryProvider{f.p}
	reopenFixture(t, &f)
	if err := f.s.Start(context.WithValue(f.ctx, backgroundInspection{}, true)); err != nil {
		t.Fatal(err)
	}
	if again := f.runSchedule(t, p, "overlap"); again.ID != first.ID || again.ChannelResult == nil || *again.ChannelResult != link {
		t.Fatal(again)
	}
	row := openDeadLetter(t, f, link.MessageID)
	if row.CanReplay || row.CanReassign || row.TurnID != link.TurnID || row.DeliveryID != link.DeliveryID {
		t.Fatalf("待核对投递允许重发或不匹配 %+v", row)
	}
	if got := actOnLetters(t, f, "replay", domain.DeadLetterReplay, domain.DeadLetterItem{ID: row.ID})[0]; got.Status != domain.DeadLetterSkipped {
		t.Fatalf("待核对计划被重放 %+v", got)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, link.TurnID, in, key("verify")); err != nil {
		t.Fatal(err)
	}
	end := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed)
	if end.ID != first.ID || end.ChannelResult == nil || end.ChannelResult.TurnID != link.TurnID ||
		end.ChannelResult.MessageID != link.MessageID || len(f.p.runs) != 0 {
		t.Fatal(end)
	}
}

func TestScheduledDeliveryCatchupAndFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		member := f.member(t, "报表检查", domain.Permanent)
		f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			at := time.Now().UTC()
			if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			return domain.ExecutionReceipt{State: domain.RunFailed, Process: process, AcceptedAt: &at, FinishedAt: &at, Reason: "private-error"}, nil
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		p := f.schedule(t, scheduledDeliveryTarget(f, member.ID), domain.ScheduleRule{Kind: "interval", IntervalMinutes: 1})
		synctest.Wait()
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5*time.Minute + time.Second)
		reopenFixture(t, &f)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		first := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed)
		if first.ChannelResult == nil || first.ChannelResult.TurnID == "" || first.Missed != 4 || len(f.p.runs) != 1 {
			t.Fatalf("补跑次数或原始投递不匹配 %+v", first)
		}
		reopenFixture(t, &f)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(f.p.runs) != 1 {
			t.Fatal("重启重复投递")
		}
		for n := 2; n <= 3; n++ {
			time.Sleep(time.Minute)
			synctest.Wait()
			f.waitSchedule(t, p.ID, n, domain.ScheduleFailed)
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		history, err := f.s.ScheduleRuns(f.ctx, p.ID, domain.PageQuery{})
		if err != nil || len(history.Items) != 3 || len(f.p.runs) != 3 {
			t.Fatalf("自动暂停未阻止后续投递 %+v %v", history, err)
		}
		dead, err := f.s.ScheduleFailures(f.ctx, "open", domain.PageQuery{})
		if err != nil || len(dead.Items) != 1 || dead.Items[0].Schedule.State != domain.ScheduleAutoPaused ||
			dead.Items[0].Schedule.ConsecutiveFailures != 3 || dead.Items[0].Run.ID != history.Items[0].ID ||
			dead.Items[0].Run.ChannelResult == nil || strings.Contains(dead.Items[0].Run.Reason, "private-error") {
			t.Fatal(dead, err)
		}
	})
}

func TestScheduledDeliveryScopePurge(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "频道核对", domain.Permanent)
	bot := f.documentBot(t, "单独核对")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	rule := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}
	one := f.schedule(t, scheduledDeliveryTarget(f, member.ID), rule)
	fresh := f.schedule(t, domain.ScheduleTarget{Kind: "new_channel", ProjectID: f.scope.ProjectID, BotID: bot, Content: "本期报表"}, rule)
	f.runSchedule(t, one, "existing")
	f.waitSchedule(t, one.ID, 1, domain.ScheduleSucceeded)
	f.runSchedule(t, fresh, "first-channel")
	run := f.waitSchedule(t, fresh.ID, 1, domain.ScheduleSucceeded)
	if run.ChannelResult == nil {
		t.Fatal(run)
	}
	for _, scope := range []domain.Scope{f.scope, run.ChannelResult.Scope} {
		archived := true
		channel, err := f.s.UpdateChannel(f.ctx, scope, domain.ScopeUpdate{Archived: &archived}, key("archive-"+string(scope.ChannelID)))
		if err != nil {
			t.Fatal(err)
		}
		if scope == f.scope {
			if got, err := f.s.Schedule(f.ctx, one.ID); err != nil || got.State != domain.SchedulePaused || got.NextAt != nil {
				t.Fatal(got, err)
			}
		}
		if _, err := f.s.DeleteScope(f.ctx, scope, domain.ScopeDeleteInput{ConfirmName: channel.Name}, key("delete-"+string(scope.ChannelID))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.Schedule(f.ctx, one.ID); !errors.Is(err, domain.NotFound) {
		t.Fatal(err)
	}
	page, err := f.s.ScheduleRuns(f.ctx, fresh.ID, domain.PageQuery{})
	if err != nil || len(page.Items) != 0 {
		t.Fatal(page, err)
	}
	if _, err := f.s.RunSchedule(f.ctx, fresh.ID, fresh.Version, key("first-channel")); err == nil {
		t.Fatal("已删除的频道被旧请求重新创建")
	}
	f.runSchedule(t, fresh, "second-channel")
	after := f.waitSchedule(t, fresh.ID, 1, domain.ScheduleSucceeded)
	if after.ChannelResult == nil || after.ChannelResult.ChannelID == run.ChannelResult.ChannelID {
		t.Fatal(after)
	}
}

func TestScheduledDeliverySameNameSameTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		bot := f.documentBot(t, "月报")
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Add(2 * time.Second)
		in := domain.ScheduleInput{Title: "汇总", Rule: domain.ScheduleRule{Kind: "once", At: &at},
			Target: domain.ScheduleTarget{Kind: "new_channel", ProjectID: f.scope.ProjectID, BotID: bot, Content: "本周结果"}}
		var plans []domain.Schedule
		for _, keyName := range []string{"orders", "returns"} {
			p, err := f.s.CreateSchedule(f.ctx, in, key(keyName))
			if err != nil {
				t.Fatal(err)
			}
			plans = append(plans, p)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		channels := map[domain.ID]bool{}
		for _, plan := range plans {
			run := f.waitSchedule(t, plan.ID, 1, domain.ScheduleSucceeded)
			if run.ChannelResult == nil || run.ChannelResult.ChannelID == "" || channels[run.ChannelResult.ChannelID] {
				t.Fatal("同一时间的同名计划复用了频道")
			}
			channels[run.ChannelResult.ChannelID] = true
		}
		if len(f.p.runs) != 2 {
			t.Fatalf("期望两个独立频道各执行一次，得到 %d", len(f.p.runs))
		}
	})
}
