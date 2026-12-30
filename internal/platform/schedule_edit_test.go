package platform_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotRoutineEditCivilClock(t *testing.T) {
	for _, tc := range []struct {
		at, wall, want string
	}{
		{"2026-03-08T05:30:00Z", "02:30", "2026-03-09T06:30:00Z"},
		{"2026-11-01T04:30:00Z", "01:30", "2026-11-01T05:30:00Z"},
	} {
		t.Run(tc.at, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				at, err := time.Parse(time.RFC3339, tc.at)
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Until(at))
				f := newDirectFixture(t, false, nil)
				bot := f.documentBot(t, "纽约日报")
				target := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "整理日报"}
				p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
				edit := domain.ScheduleEdit{Version: p.Version, Title: p.Title, Content: p.Target.Content,
					Rule: domain.ScheduleRule{Kind: "daily", Timezone: "America/New_York", Time: tc.wall}}
				saved, err := f.s.EditSchedule(f.ctx, p.ID, edit, key("new-time"))
				if err != nil || saved.NextAt == nil || saved.NextAt.UTC().Format(time.RFC3339) != tc.want {
					t.Fatal(saved, err)
				}
			})
		})
	}
}

func TestBotRoutineClosedSchedulesCannotResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		blocked := make(chan struct{})
		f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
			select {
			case <-blocked:
			case <-ctx.Done():
			}
			return "完成"
		})
		bot := f.documentBot(t, "日报助手")
		target := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "整理日报"}
		at := time.Now().UTC().Add(time.Second)
		p := f.schedule(t, target, domain.ScheduleRule{Kind: "once", At: &at})
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		current, err := f.s.Schedule(f.ctx, p.ID)
		if err != nil || current.State != domain.ScheduleCompleted || current.ActiveRunID == "" {
			t.Fatal(current, err)
		}
		list, err := f.s.BotSchedules(f.ctx, bot, domain.PageQuery{})
		if err != nil || len(list.Items) != 1 || list.Items[0].ID != p.ID {
			t.Fatal("结果未定前提前释放名额", list, err)
		}
		close(blocked)
		synctest.Wait()
		f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
		list, err = f.s.BotSchedules(f.ctx, bot, domain.PageQuery{})
		if err != nil || len(list.Items) != 0 {
			t.Fatal("已结束计划仍占用名额", list, err)
		}
		for _, state := range []domain.ScheduleState{domain.ScheduleCompleted, domain.ScheduleDisabled} {
			if state == domain.ScheduleDisabled {
				p, err = f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "disable", Version: p.Version}, key("disable"))
				if err != nil || p.State != state {
					t.Fatal(p, err)
				}
			}
			edit := domain.ScheduleEdit{Version: p.Version, Title: p.Title, Content: p.Target.Content,
				Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5}}
			if _, err := f.s.EditSchedule(f.ctx, p.ID, edit, key("edit-"+string(state))); !errors.Is(err, domain.Conflict) {
				t.Fatal("通过编辑重新激活", state, err)
			}
			resume := domain.ScheduleAction{Action: "resume", Version: p.Version}
			if _, err := f.s.ChangeSchedule(f.ctx, p.ID, resume, key("resume-"+string(state))); !errors.Is(err, domain.Conflict) {
				t.Fatal("通过恢复重新激活", state, err)
			}
		}
	})
}

func TestBotRoutineEditChecksBudget(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	bot := f.documentBot(t, "预算检查")
	target := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "汇总进度"}
	p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	budget := budgetConfig()
	budget.Limits[0].LimitUSD = 0.01
	if _, err := f.s.SaveBudgets(f.ctx, budget, key("lower")); err != nil {
		t.Fatal(err)
	}
	edit := domain.ScheduleEdit{Version: p.Version, Title: "新内容", Content: "更改摘要", Rule: p.Rule}
	if _, err := f.s.EditSchedule(f.ctx, p.ID, edit, key("edit-after-cut")); !errors.Is(err, domain.Conflict) {
		t.Fatal("预算不足仍能修改计划", err)
	}
	got, err := f.s.Schedule(f.ctx, p.ID)
	if err != nil || got.Version != p.Version || got.Title != p.Title || got.Target != target {
		t.Fatal("拒绝修改后原计划发生变化", got, err)
	}
}
