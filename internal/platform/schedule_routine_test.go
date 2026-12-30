package platform_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotRoutineLimitsAndScope(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	bot := f.documentBot(t, "周报助手")
	chat := f.directChat(t, bot, "", "工作周报")
	other := f.documentBot(t, "月报助手")
	server := libraryAPI(t, f)
	path := "/api/v1/bots/" + string(bot) + "/schedules"
	if code := libraryRequest(t, server, "GET", path, "", "member", nil).Code; code != 403 {
		t.Fatalf("成员读 Bot 计划返回 %d", code)
	}
	if code := libraryRequest(t, server, "GET", "/api/v1/bots/missing/schedules", "", "", nil).Code; code != 404 {
		t.Fatalf("不存在的 Bot 返回 %d", code)
	}
	existing := domain.ScheduleTarget{Kind: "direct_chat", BotID: bot, DirectChatID: chat.ID, Content: "总结本周"}
	fresh := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "总结本月"}
	memory := domain.ScheduleTarget{Kind: "memory", BotID: bot, AllowDuplicateRemoval: true}
	for i, target := range []domain.ScheduleTarget{existing, fresh, memory} {
		bad := domain.ScheduleInput{Title: "过于频繁", Target: target, Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 4}}
		if _, err := f.s.CreateSchedule(f.ctx, bad, key(fmt.Sprintf("short-%d", i))); !errors.Is(err, domain.Invalid) {
			t.Fatalf("接受了过短的间隔 %s，错误 %v", target.Kind, err)
		}
	}
	add := func(target domain.ScheduleTarget, i int) (domain.Schedule, error) {
		in := domain.ScheduleInput{Title: fmt.Sprintf("计划 %d", i), Target: target, Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5}}
		return f.s.CreateSchedule(f.ctx, in, key(fmt.Sprintf("create-%d", i)))
	}
	first, err := add(existing, 0)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := f.s.ChangeSchedule(f.ctx, first.ID, domain.ScheduleAction{Action: "pause", Version: first.Version}, key("pause"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 49; i++ {
		if _, err := add(memory, i); err != nil {
			t.Fatal(i, err)
		}
	}
	results := make(chan error, 2)
	for _, i := range []int{49, 50} {
		go func() {
			_, err := add(fresh, i)
			results <- err
		}()
	}
	var added, rejected int
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			added++
		case errors.Is(err, domain.Conflict):
			rejected++
		default:
			t.Fatal(err)
		}
	}
	if added != 1 || rejected != 1 {
		t.Fatalf("并发占用最后一个名额，成功 %d，拒绝 %d", added, rejected)
	}
	if replay, err := add(existing, 0); err != nil || replay.ID != first.ID {
		t.Fatal("到达上限后丢失原创建回执", replay, err)
	}
	fresh.BotID = other
	if _, err := add(fresh, 51); err != nil {
		t.Fatal("影响了其他 Bot", err)
	}
	plans := libraryResponse[domain.Page[domain.Schedule]](t, libraryRequest(t, server, "GET", path+"?limit=50", "", "", nil), 200)
	if len(plans.Items) != 50 || plans.NextCursor != "" || plans.Items[49].ID != first.ID || plans.Items[49].State != domain.SchedulePaused {
		t.Fatalf("计划列表不完整，数量 %d，下一页 %q", len(plans.Items), plans.NextCursor)
	}
	for _, plan := range plans.Items {
		if plan.Target.BotID != bot {
			t.Fatal("读到了其他 Bot 的计划", plan)
		}
	}
	if _, err := f.s.ChangeSchedule(f.ctx, first.ID, domain.ScheduleAction{Action: "disable", Version: paused.Version}, key("disable")); err != nil {
		t.Fatal(err)
	}
	if _, err := add(existing, 52); err != nil {
		t.Fatal("停用后没有释放名额", err)
	}
	page := libraryResponse[domain.Page[domain.Schedule]](t, libraryRequest(t, server, "GET", path+"?limit=100", "", "", nil), 200)
	if len(page.Items) != 50 || page.Items[0].Title != "计划 52" {
		t.Fatalf("停用后 Bot 计划数量 %d", len(page.Items))
	}
}

func TestBotRoutineHistoryWindow(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	bot := f.documentBot(t, "历史检查")
	target := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "摘要"}
	plan := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5})
	at := time.Now().UTC()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for i := range 24 {
			when := at.Add(time.Duration(i) * time.Second)
			run := domain.ScheduleRun{
				ID: domain.ID(fmt.Sprintf("run-%02d", i)), ScheduleID: plan.ID, Version: plan.Version,
				Trigger: "scheduled", State: domain.ScheduleFailed, Reason: fmt.Sprintf("失败 %d", i),
				StartedAt: when, ScheduledAt: when, FinishedAt: &when, DeadLetter: i == 0,
			}
			if err := tx.InsertScheduleRun(run, string(run.ID)); err != nil {
				return err
			}
			if run.DeadLetter {
				if err := tx.UpdateScheduleRun(run); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	runs, err := f.s.ScheduleRuns(f.ctx, plan.ID, domain.PageQuery{Limit: 100})
	if err != nil || len(runs.Items) != 20 || runs.NextCursor != "" || runs.Items[0].ID != "run-23" || runs.Items[19].Reason != "失败 4" {
		t.Fatalf("历史窗口不符，数量 %d，错误 %v", len(runs.Items), err)
	}
	first, err := f.s.ScheduleRuns(f.ctx, plan.ID, domain.PageQuery{Limit: 15})
	if err != nil || len(first.Items) != 15 || first.NextCursor == "" {
		t.Fatal(first, err)
	}
	last, err := f.s.ScheduleRuns(f.ctx, plan.ID, domain.PageQuery{Limit: 15, Before: first.NextCursor})
	if err != nil || len(last.Items) != 5 || last.NextCursor != "" || last.Items[0].ID != "run-08" || last.Items[4].ID != "run-04" {
		t.Fatal(last, err)
	}
	failures, err := f.s.ScheduleFailures(f.ctx, "open", domain.PageQuery{})
	if err != nil || len(failures.Items) != 1 || failures.Items[0].Run.ID != "run-00" {
		t.Fatal("旧死信丢失", failures, err)
	}
}

func TestBotRoutineEditREST(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return "完成"
	})
	bot := f.documentBot(t, "月报助手")
	chat := f.directChat(t, bot, "", "已有讨论")
	target := domain.ScheduleTarget{Kind: "direct_chat", BotID: bot, DirectChatID: chat.ID, Content: "汇总"}
	p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5})
	path := schedulesPath + "/" + string(p.ID)
	server := libraryAPI(t, f)
	edit := map[string]any{"title": "  月报  ", "version": p.Version, "content": "复核月报", "rule": domain.ScheduleRule{Kind: "daily", Time: "08:30", Timezone: "Asia/Shanghai"}}
	if code := libraryRequest(t, server, "PUT", path, "member", "member", edit).Code; code != 403 {
		t.Fatal("成员可以修改计划", code)
	}
	edit["bot_id"] = "another"
	if code := libraryRequest(t, server, "PUT", path, "retarget", "", edit).Code; code != 400 {
		t.Fatal("可改派计划", code)
	}
	delete(edit, "bot_id")
	save := func() domain.Schedule {
		return libraryResponse[domain.Schedule](t, libraryRequest(t, server, "PUT", path, "save", "", edit), 200)
	}
	updated := save()
	if updated.ID != p.ID || updated.Version != p.Version+1 || updated.Title != "月报" || updated.Target.BotID != bot ||
		updated.Target.DirectChatID != chat.ID || updated.Target.Content != "复核月报" || updated.NextAt == nil || updated.NextAt.UTC().Hour() != 0 ||
		updated.NextAt.Minute() != 30 || save().Version != updated.Version {
		t.Fatal(updated)
	}
	if code := libraryRequest(t, server, "PUT", path, "stale", "", edit).Code; code != 412 {
		t.Fatal("接受旧版本", code)
	}
	paused, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Version: updated.Version, Action: "pause"}, key("pause"))
	if err != nil {
		t.Fatal(err)
	}
	edit["version"] = paused.Version
	edit["rule"] = domain.ScheduleRule{Kind: "interval", IntervalMinutes: 4}
	if code := libraryRequest(t, server, "PUT", path, "too-short", "", edit).Code; code != 400 {
		t.Fatal("接受了过短的间隔", code)
	}
	edit["rule"] = domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5}
	saved := libraryResponse[domain.Schedule](t, libraryRequest(t, server, "PUT", path, "paused", "", edit), 200)
	if saved.State != domain.SchedulePaused || saved.NextAt != nil || saved.Rule.IntervalMinutes != 5 {
		t.Fatal("修改时恢复了计划", saved)
	}
	f.runSchedule(t, saved, "manual")
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, "复核月报") {
		t.Fatal("试跑没有使用修改后的消息")
	}
	edit["version"] = saved.Version
	if code := libraryRequest(t, server, "PUT", path, "running", "", edit).Code; code != 409 {
		t.Fatal("修改了待执行计划", code)
	}
}

func TestBotRoutineBoundChannelMember(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "频道校对员")
	member := f.joinReferenceBot(t, bot)
	owner := f.member(t, "频道负责人", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	input := domain.ScheduleInput{Title: "定时提醒", Target: scheduledDeliveryTarget(f, member.ID), Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 1}}
	if _, err := f.s.CreateSchedule(f.ctx, input, key("short-member")); !errors.Is(err, domain.Invalid) {
		t.Fatal("绑定 Bot 的频道成员绕过了间隔限制", err)
	}
	input.Target.MemberID = owner.ID
	if _, err := f.s.CreateSchedule(f.ctx, input, key("unbound")); err != nil {
		t.Fatal("不应改变普通频道成员的计划", err)
	}
	input.Target.MemberID = member.ID
	input.Rule.IntervalMinutes = 5
	p, err := f.s.CreateSchedule(f.ctx, input, key("bound"))
	if err != nil || p.Target.BotID != "" || p.ExecutorBotID != bot || p.Target.MemberID != member.ID {
		t.Fatal("原频道收件人已改变", p, err)
	}
	edit := domain.ScheduleEdit{Version: p.Version, Title: "每五分钟复核", Rule: input.Rule, Content: "复核已汇总的数据"}
	updated, err := f.s.EditSchedule(f.ctx, p.ID, edit, key("save"))
	if err != nil || updated.NextAt == nil || !updated.NextAt.Equal(*p.NextAt) || updated.Target.MemberID != member.ID || updated.Target.Content != edit.Content {
		t.Fatal("编辑改变了既有执行节奏或收件人", updated, err)
	}
	list, err := f.s.BotSchedules(f.ctx, bot, domain.PageQuery{})
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != p.ID || list.Items[0].Version != updated.Version {
		t.Fatal("绑定计划没有归属指定 Bot", list, err)
	}
}

func TestBotRoutineEditRequiresMemoryConsent(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	bot := f.documentBot(t, "整理助手")
	target := domain.ScheduleTarget{Kind: "memory", BotID: bot, AllowDuplicateRemoval: true}
	p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30})
	in := domain.ScheduleEdit{Version: p.Version, Title: "每日整理", Rule: domain.ScheduleRule{Kind: "daily", Timezone: "UTC", Time: "11:00"}}
	if _, err := f.s.EditSchedule(f.ctx, p.ID, in, key("without-consent")); !errors.Is(err, domain.Invalid) {
		t.Fatal("擅自变更整理计划", err)
	}
	in.AllowDuplicateRemoval = true
	in.Content = "绕过记忆授权"
	if _, err := f.s.EditSchedule(f.ctx, p.ID, in, key("mixed")); !errors.Is(err, domain.Invalid) {
		t.Fatal("记忆整理允许夹带消息", err)
	}
	in.Content = ""
	updated, err := f.s.EditSchedule(f.ctx, p.ID, in, key("approved"))
	if err != nil || updated.Target != p.Target || updated.Rule.Kind != "daily" || updated.NextAt == nil || updated.NextAt.Hour() != 11 {
		t.Fatal(updated, err)
	}
}
