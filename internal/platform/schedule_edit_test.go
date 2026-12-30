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

func TestBotRoutinePausedIntervalPreview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
		time.Sleep(time.Until(first.Add(-time.Minute)))
		f := newDirectFixture(t, false, nil)
		bot := f.documentBot(t, "整点提醒")
		target := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "汇总进度"}
		p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", At: &first, IntervalMinutes: 60})
		paused, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "pause", Version: p.Version}, key("pause"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(first.Add(80 * time.Minute)))
		f = restartDirectFixture(t, f)
		api := libraryAPI(t, f)
		url := schedulesPath + "/preview"
		input := map[string]any{"kind": "interval", "interval_minutes": 60}
		preview := func() time.Time {
			reply := libraryResponse[domain.SchedulePreview](t, libraryRequest(t, api, "POST", url, "preview", "", input), 200)
			if len(reply.Times) != 3 {
				t.Fatal(reply)
			}
			return reply.Times[0]
		}
		if got := preview(); !got.Equal(time.Now().Add(time.Hour)) {
			t.Fatal("新建计划没有从当前时间计时", got)
		}
		input["schedule_id"], input["version"] = p.ID, paused.Version
		want := preview()
		if !want.Equal(first.Add(2 * time.Hour)) {
			t.Fatal("暂停时预览丢失原执行节奏", want)
		}
		input["interval_minutes"] = 90
		if got := preview(); !got.Equal(time.Now().Add(90 * time.Minute)) {
			t.Fatal("改变间隔后没有重新计时", got)
		}
		override := first.Add(170 * time.Minute)
		input["interval_minutes"], input["at"] = 60, override
		if got := preview(); !got.Equal(override) {
			t.Fatal("没有采用指定的下次执行时间", got)
		}
		input["at"] = first.Add(time.Minute)
		if code := libraryRequest(t, api, "POST", url, "past", "", input).Code; code != 400 {
			t.Fatal("接受了另一个过期起点", code)
		}
		edit := domain.ScheduleEdit{Version: paused.Version, Title: "整点汇总", Content: target.Content,
			Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}}
		saved, err := f.s.EditSchedule(f.ctx, p.ID, edit, key("retitle"))
		if err != nil || saved.NextAt != nil || saved.Rule.At == nil || !saved.Rule.At.Equal(first) {
			t.Fatal(saved, err)
		}
		if code := libraryRequest(t, api, "POST", url, "stale", "", input).Code; code != 412 {
			t.Fatal("接受了过期的预览版本", code)
		}
		resumed, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "resume", Version: saved.Version}, key("resume"))
		if err != nil || resumed.NextAt == nil || !resumed.NextAt.Equal(want) || len(f.p.runs) != 0 {
			t.Fatal("恢复后与预览不一致", resumed, err)
		}
	})
}

func TestBotRoutineUnknownBeyondHistoryWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newDirectFixture(t, true, nil)
		f.executor.(*directTestDriver).finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error {
			r.State, r.Reason = domain.RunUnknown, "private-receipt"
			return nil
		}
		bot := f.documentBot(t, "原回执")
		target := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "核对未完成的任务"}
		due := time.Now().UTC().Add(time.Second)
		p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", At: &due, IntervalMinutes: 5})
		time.Sleep(time.Second)
		synctest.Wait()
		first := f.waitSchedule(t, p.ID, 1, domain.ScheduleUnknown)
		nextRun(t, f.p)
		if first.TurnID == "" || first.DirectChatID == "" || first.MessageID == "" {
			t.Fatal("首轮没有原始凭据", first)
		}
		for range 19 {
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(5 * time.Minute)
			f = restartDirectFixture(t, f)
			synctest.Wait()
		}
		before, err := f.s.ScheduleRuns(f.ctx, p.ID, domain.PageQuery{Limit: 20})
		if err != nil || len(before.Items) != 20 || before.Items[19].ID != first.ID || before.ActiveRun != nil {
			t.Fatal("未结回执在窗口内重复或缺失", before, err)
		}
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		f = restartDirectFixture(t, f)
		synctest.Wait()
		api := libraryAPI(t, f)
		url := schedulesPath + "/" + string(p.ID) + "/runs?limit=20"
		if code := libraryRequest(t, api, "GET", url, "", "member", nil).Code; code != 403 {
			t.Fatal("成员读取了未结回执", code)
		}
		history := libraryResponse[domain.ScheduleRunPage](t, libraryRequest(t, api, "GET", url, "", "", nil), 200)
		if len(history.Items) != 20 || history.NextCursor != "" {
			t.Fatal("历史窗口不符", len(history.Items), history.NextCursor)
		}
		for _, item := range history.Items {
			if item.State != domain.ScheduleSkipped {
				t.Fatal("首轮未核对时未跳过", item)
			}
		}
		active := history.ActiveRun
		if active == nil || active.ID != first.ID || active.State != domain.ScheduleUnknown || active.TurnID != first.TurnID ||
			active.DirectChatID != first.DirectChatID || active.MessageID != first.MessageID {
			t.Fatal("历史窗口外的原始回执丢失", active)
		}
		edit := domain.ScheduleEdit{Version: p.Version, Title: "新标题", Content: target.Content, Rule: p.Rule}
		if _, err := f.s.EditSchedule(f.ctx, p.ID, edit, key("edit")); !errors.Is(err, domain.Conflict) {
			t.Fatal("原执行待核对时仍可编辑", err)
		}
		if again := f.runSchedule(t, p, "manual"); again.ID != first.ID || again.TurnID != first.TurnID {
			t.Fatal("没有返回原始执行", again)
		}
		if _, err := f.s.ReconcileDirectChat(f.ctx, active.DirectChatID, domain.DirectReconcileInput{TurnID: active.TurnID}, key("reconcile")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		after, err := f.s.ScheduleRuns(f.ctx, p.ID, domain.PageQuery{Limit: 20})
		if err != nil || after.ActiveRun != nil || len(after.Items) != 20 || len(f.p.runs) != 0 {
			t.Fatal("核对后残留未结回执或重发了请求", after.ActiveRun, err)
		}
	})
}
