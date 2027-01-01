package platform_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
)

const schedulesPath = "/api/v1/schedules"

func (f fixture) schedule(t *testing.T, target domain.ScheduleTarget, rule domain.ScheduleRule) domain.Schedule {
	t.Helper()
	p, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: "工作计划", Target: target, Rule: rule}, key("plan-"+target.Kind+rule.Kind+string(target.BotID)))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f fixture) runSchedule(t *testing.T, p domain.Schedule, k string) domain.ScheduleRun {
	t.Helper()
	run, err := f.s.RunSchedule(f.ctx, p.ID, p.Version, key(k))
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (f fixture) waitSchedule(t *testing.T, id domain.ID, n int, state domain.ScheduleRunState) domain.ScheduleRun {
	t.Helper()
	var page domain.ScheduleRunPage
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var err error
		page, err = f.s.ScheduleRuns(f.ctx, id, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == n && page.Items[0].State == state {
			return page.Items[0]
		}
	}
	t.Fatalf("计划 %s 期望 %d 条记录，最新状态 %s，得到 %+v", id, n, state, page.Items)
	return domain.ScheduleRun{}
}

func TestScheduleDirectREST(t *testing.T) {
	block := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return "核对完成"
	})
	bot := f.documentBot(t, "周报助手")
	chat := f.directChat(t, bot, "", "工作周报")
	server := libraryAPI(t, f)
	in := domain.ScheduleInput{Title: "同步进度", Rule: domain.ScheduleRule{Kind: "weekly", Time: "09:00", Timezone: "Asia/Shanghai", Weekdays: []int{1, 3}},
		Target: domain.ScheduleTarget{Kind: "direct_chat", BotID: bot, DirectChatID: chat.ID, Content: "总结近期进度"}}
	for _, path := range []string{schedulesPath, "/api/v1/schedule-failures"} {
		if code := libraryRequest(t, server, "GET", path, "", "member", nil).Code; code != 403 {
			t.Fatalf("成员读 %s 返回 %d", path, code)
		}
	}
	if code := libraryRequest(t, server, "POST", schedulesPath+"/preview", "member", "member", in.Rule).Code; code != 403 {
		t.Fatal(code)
	}
	if code := libraryRequest(t, server, "POST", schedulesPath, "member", "member", in).Code; code != 403 {
		t.Fatal(code)
	}
	if code := libraryRequest(t, server, "POST", schedulesPath, "", "", in).Code; code != 400 {
		t.Fatal(code)
	}
	preview := libraryResponse[domain.SchedulePreview](t, libraryRequest(t, server, "POST", schedulesPath+"/preview", "preview", "", in.Rule), 200)
	if len(preview.Times) != 3 || preview.Times[0].Hour() != 1 {
		t.Fatal(preview)
	}
	create := func() domain.Schedule {
		return libraryResponse[domain.Schedule](t, libraryRequest(t, server, "POST", schedulesPath, "create", "", in), 201)
	}
	p := create()
	if p.ID == "" || p.ID != create().ID || p.State != domain.ScheduleActive || p.NextAt == nil || !p.NextAt.Equal(preview.Times[0]) {
		t.Fatal(p)
	}
	plans := libraryResponse[domain.Page[domain.Schedule]](t, libraryRequest(t, server, "GET", schedulesPath, "", "", nil), 200)
	if len(plans.Items) != 1 || plans.Items[0].ID != p.ID || plans.Items[0].LastRunState != "" {
		t.Fatal(plans)
	}
	changed := in
	changed.Title = "更改计划"
	if code := libraryRequest(t, server, "POST", schedulesPath, "create", "", changed).Code; code != 409 {
		t.Fatal(code)
	}
	path := schedulesPath + "/" + string(p.ID)
	for _, route := range []string{path, path + "/runs"} {
		if code := libraryRequest(t, server, "GET", route, "", "member", nil).Code; code != 403 {
			t.Fatal(route, code)
		}
	}
	pause := domain.ScheduleAction{Version: p.Version, Action: "pause"}
	p = libraryResponse[domain.Schedule](t, libraryRequest(t, server, "POST", path+"/actions", "pause", "", pause), 200)
	if p.NextAt != nil || p.State != domain.SchedulePaused {
		t.Fatal(p)
	}
	if code := libraryRequest(t, server, "POST", path+"/actions", "stale", "", pause).Code; code != 412 {
		t.Fatal(code)
	}
	request := func() domain.ScheduleRun {
		return libraryResponse[domain.ScheduleRun](t, libraryRequest(t, server, "POST", path+"/runs", "manual", "", map[string]int64{"version": p.Version}), 200)
	}
	run := request()
	if run.Trigger != "manual" || run.State != domain.ScheduleRunning {
		t.Fatal(run)
	}
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, in.Target.Content) {
		t.Fatal("未收到计划输入")
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			x, err := f.s.RunSchedule(f.ctx, p.ID, p.Version, key(fmt.Sprintf("racing-%d", i)))
			if err != nil || x.ID != run.ID {
				t.Errorf("重复入队 %+v %v", x, err)
			}
		})
	}
	wg.Wait()
	close(block)
	done := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
	plans = libraryResponse[domain.Page[domain.Schedule]](t, libraryRequest(t, server, "GET", schedulesPath, "", "", nil), 200)
	if len(plans.Items) != 1 || plans.Items[0].ID != p.ID || plans.Items[0].LastRunState != done.State {
		t.Fatal("工作区计划最近结果与执行记录不符", plans)
	}
	if done.ID != run.ID || done.DirectChatID != chat.ID || done.TurnID == "" || done.MessageID == "" || done.FinishedAt == nil || request().ID != run.ID {
		t.Fatal(done)
	}
	h, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{MessageID: done.MessageID})
	if err != nil || len(h.Items) != 1 || h.Items[0].ID != done.MessageID || h.Items[0].Content != "核对完成" {
		t.Fatal(h, err)
	}
	paused := libraryResponse[domain.Schedule](t, libraryRequest(t, server, "GET", path, "", "", nil), 200)
	if paused.State != domain.SchedulePaused || paused.ActiveRunID != "" {
		t.Fatal(paused)
	}
	p = libraryResponse[domain.Schedule](t, libraryRequest(t, server, "POST", path+"/actions", "resume", "", domain.ScheduleAction{Action: "resume", Version: p.Version}), 200)
	if p.State != domain.ScheduleActive || p.NextAt == nil || !p.NextAt.Equal(preview.Times[0]) {
		t.Fatal(p)
	}
	f.runSchedule(t, p, "manual-again")
	done2 := f.waitSchedule(t, p.ID, 2, domain.ScheduleSucceeded)
	if done2.DirectChatID != chat.ID || done2.MessageID == done.MessageID {
		t.Fatal(done2)
	}
	page := libraryResponse[domain.Page[domain.ScheduleRun]](t, libraryRequest(t, server, "GET", path+"/runs?limit=1", "", "", nil), 200)
	if len(page.Items) != 1 || page.NextCursor == "" || page.Items[0].ID != done2.ID {
		t.Fatal(page)
	}
	page = libraryResponse[domain.Page[domain.ScheduleRun]](t, libraryRequest(t, server, "GET", path+"/runs?before="+page.NextCursor, "", "", nil), 200)
	if len(page.Items) != 1 || page.Items[0].ID != run.ID {
		t.Fatal(page)
	}
	p = libraryResponse[domain.Schedule](t, libraryRequest(t, server, "POST", path+"/actions", "disable", "", domain.ScheduleAction{Action: "disable", Version: p.Version}), 200)
	if _, err := f.s.RunSchedule(f.ctx, p.ID, p.Version, key("disabled")); !errors.Is(err, domain.Conflict) {
		t.Fatal(err)
	}
}

func TestScheduleNewChatAndScope(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "项目助手")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "项目"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	target := domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, ProjectID: project.ID, Content: "查看项目进展"}
	rule := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}
	p := f.schedule(t, target, rule)
	f.runSchedule(t, p, "one")
	a := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
	f.runSchedule(t, p, "two")
	b := f.waitSchedule(t, p.ID, 2, domain.ScheduleSucceeded)
	if a.DirectChatID == "" || b.DirectChatID == "" || a.DirectChatID == b.DirectChatID {
		t.Fatal(a, b)
	}
	if list, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(list.Items) != 2 {
		t.Fatal(list, err)
	}
	wrong := domain.ScheduleTarget{Kind: "direct_chat", DirectChatID: a.DirectChatID, BotID: f.documentBot(t, "另一个"), Content: "尝试错配"}
	if _, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: "错误", Target: wrong, Rule: rule}, key("mismatch")); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
	cfg := budgetConfig()
	cfg.Limits[0].LimitUSD = 0.01
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("reduced")); err != nil {
		t.Fatal(err)
	}
	if replay := f.schedule(t, target, rule); replay.ID != p.ID {
		t.Fatal("预算变化后丢失原创建回执", replay)
	}
	if _, err := f.s.CreateSchedule(f.ctx, p.ScheduleInput, key("new-after-cut")); !errors.Is(err, domain.Conflict) {
		t.Fatal("新计划绕过预算", err)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, project.ID, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	current, err := f.s.Schedule(f.ctx, p.ID)
	if err != nil || current.State != domain.SchedulePaused || current.NextAt != nil {
		t.Fatal(current, err)
	}
	if _, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Version: current.Version, Action: "resume"}, key("premature")); err == nil {
		t.Fatal("恢复了归档项目")
	}
	if list, err := f.s.ScheduleRuns(f.ctx, p.ID, domain.PageQuery{}); err != nil || len(list.Items) != 2 || list.Items[0].DirectChatID != "" {
		t.Fatal(list, err)
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: project.ID}, domain.ScopeDeleteInput{ConfirmName: project.Name}, key("purge")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Schedule(f.ctx, p.ID); !errors.Is(err, domain.NotFound) {
		t.Fatal(err)
	}
	if _, err := f.s.RunSchedule(f.ctx, p.ID, p.Version, key("one")); !errors.Is(err, domain.NotFound) {
		t.Fatal(err)
	}
	if _, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: p.Title, Rule: rule, Target: target}, key("plan-"+target.Kind+rule.Kind+string(bot))); !errors.Is(err, domain.NotFound) {
		t.Fatal("删除后仍可重放创建回执", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		m := key("plan-" + target.Kind + rule.Kind + string(bot))
		_, err := r.Idempotency(domain.IdempotencyRecord{Operation: "create_schedule", ActorID: domain.LocalUser, ScopeID: "workspace", Key: m.Key, PayloadSHA256: m.PayloadSHA256})
		return err
	}); !errors.Is(err, domain.NotFound) {
		t.Fatal("残留的计划回执", err)
	}
}

func TestScheduleUnknownBlocksResendAndKeepsEvidence(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	f.executor.(*directTestDriver).finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error {
		r.State, r.Reason = domain.RunUnknown, "private-receipt"
		return nil
	}
	bot := f.documentBot(t, "待核对")
	p := f.schedule(t, domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "等候原回执"}, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	f.runSchedule(t, p, "run")
	original := f.waitSchedule(t, p.ID, 1, domain.ScheduleUnknown)
	nextRun(t, f.p)
	f = restartDirectFixture(t, f)
	if again := f.runSchedule(t, p, "another"); again.ID != original.ID || again.State != domain.ScheduleUnknown || strings.Contains(again.Reason, "private-receipt") {
		t.Fatal(again)
	}
	if _, err := f.s.ReconcileDirectChat(f.ctx, original.DirectChatID, domain.DirectReconcileInput{TurnID: original.TurnID}, key("reconcile")); err != nil {
		t.Fatal(err)
	}
	after := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed)
	if after.ID != original.ID || after.TurnID != original.TurnID || after.MessageID == original.MessageID {
		t.Fatal(after)
	}
	if current, err := f.s.Schedule(f.ctx, p.ID); err != nil || current.ConsecutiveFailures != 0 || current.ActiveRunID != "" {
		t.Fatal(current, err)
	}
	if len(f.p.runs) != 0 {
		t.Fatal("重复运行了未核实的请求")
	}
}

func TestScheduleMemoryDuplicatesOnlyAndUndo(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "整理助手")
	base := f.readBotMemory(t, bot)
	expired := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, content := range []string{"相同内容", "相同内容", "相同内容。", "已过期", "已过期"} {
		in := domain.MemoryAction{Action: "save", Content: content}
		if i >= 3 {
			in.ExpiresAt = &expired
		}
		base = f.applyBotMemory(t, base, in, fmt.Sprintf("entry-%d", i))
	}
	source := f.readDocument(t, bot, domain.MemoryDocument)
	rule := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}
	target := domain.ScheduleTarget{Kind: "memory", BotID: bot}
	if _, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: "未授权", Target: target, Rule: rule}, key("forbidden")); !errors.Is(err, domain.Invalid) {
		t.Fatal(err)
	}
	target.AllowDuplicateRemoval = true
	p := f.schedule(t, target, rule)
	f.runSchedule(t, p, "organize")
	run := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
	current := f.readBotMemory(t, bot)
	if run.RemovedCount != 1 || len(current.Items) != 4 || !current.CanUndo || current.Items[2].Issue != "expired" || current.Items[3].Issue != "expired" {
		t.Fatal(run, current)
	}
	f.runSchedule(t, p, "no-op")
	if noOp := f.waitSchedule(t, p.ID, 2, domain.ScheduleSucceeded); noOp.RemovedCount != 0 || f.readBotMemory(t, bot).Revision != current.Revision {
		t.Fatal(noOp)
	}
	f = restartDirectFixture(t, f)
	current = f.readBotMemory(t, bot)
	reverted := f.applyBotMemory(t, current, domain.MemoryAction{Action: "undo"}, "undo")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	if len(reverted.Items) != 5 || doc.Content != source.Content || reverted.CanUndo {
		t.Fatal(reverted)
	}
	if err := os.WriteFile(doc.Path, []byte(doc.Content+"\n未核对的外部内容"), 0600); err != nil {
		t.Fatal(err)
	}
	f.runSchedule(t, p, "conflict")
	f.waitSchedule(t, p.ID, 3, domain.ScheduleFailed)
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != doc.Content+"\n未核对的外部内容" {
		t.Fatal("未授权覆盖外部修改", err)
	}
}

func TestScheduleCatchupAndAutomaticFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newDirectFixture(t, true, nil)
		bot := f.documentBot(t, "周期检查")
		target := domain.ScheduleTarget{Kind: "memory", BotID: bot, AllowDuplicateRemoval: true}
		p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5})
		synctest.Wait()
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(25*time.Minute + time.Second)
		f = restartDirectFixture(t, f)
		synctest.Wait()
		run := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
		if run.Missed != 4 || !run.ScheduledAt.Equal(p.NextAt.Add(20*time.Minute)) {
			t.Fatal(run)
		}
		f = restartDirectFixture(t, f)
		synctest.Wait()
		doc := f.readDocument(t, bot, domain.MemoryDocument)
		advance := func(edit int) {
			t.Helper()
			const lead = 10 * time.Second
			before, err := f.s.ScheduleRuns(f.ctx, p.ID, domain.PageQuery{})
			if err != nil || len(before.Items) == 0 {
				t.Fatal(before, err)
			}
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(5*time.Minute - lead)
			f = restartDirectFixture(t, f)
			synctest.Wait()
			page, err := f.s.ScheduleRuns(f.ctx, p.ID, domain.PageQuery{})
			if err != nil || len(page.Items) != len(before.Items) || page.Items[0].ID != before.Items[0].ID {
				t.Fatal("计划提前运行或丢失历史", before, page, err)
			}
			if edit != 0 {
				line := fmt.Sprintf("未登记 %d", edit)
				if err := os.WriteFile(doc.Path, []byte(line+"\n\n"+line), 0600); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(lead)
			synctest.Wait()
		}
		for i := 1; i <= 3; i++ {
			advance(i)
			state, err := f.s.Schedule(f.ctx, p.ID)
			if err != nil || state.ConsecutiveFailures != i {
				t.Fatal(state, err)
			}
			if i == 1 {
				f.runSchedule(t, state, "manual-failure")
				synctest.Wait()
			}
		}
		p, err := f.s.Schedule(f.ctx, p.ID)
		if err != nil || p.State != domain.ScheduleAutoPaused || p.NextAt != nil {
			t.Fatal(p, err)
		}
		if _, err := f.s.RunSchedule(f.ctx, p.ID, p.Version, key("before-resume")); !errors.Is(err, domain.Conflict) {
			t.Fatal(err)
		}
		advance(4)
		advance(5)
		f.waitSchedule(t, p.ID, 5, domain.ScheduleFailed)
		server := libraryAPI(t, f)
		const failed = "/api/v1/schedule-failures"
		page := libraryResponse[domain.Page[domain.ScheduleFailure]](t, libraryRequest(t, server, "GET", failed+"?state=open", "", "", nil), 200)
		if len(page.Items) != 1 || page.Items[0].Schedule.ID != p.ID || page.Items[0].Run.Trigger != "scheduled" {
			t.Fatal(page)
		}
		entry := page.Items[0].Run
		for range 2 {
			result := libraryResponse[domain.ScheduleFailure](t, libraryRequest(t, server, "POST", failed+"/"+string(entry.ID)+"/archive", "archived", "", struct{}{}), 200)
			if result.ArchivedAt == nil || result.Schedule.State != domain.ScheduleAutoPaused {
				t.Fatal(result)
			}
		}
		if page, err := f.s.ScheduleFailures(f.ctx, "archived", domain.PageQuery{}); err != nil || len(page.Items) != 1 {
			t.Fatal(page, err)
		}
		if list, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(list.Items) != 0 {
			t.Fatal(list, err)
		}
		f.readBotMemory(t, bot)
		resumed, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "resume", Version: p.Version}, key("resume"))
		if err != nil || resumed.ConsecutiveFailures != 0 || resumed.NextAt == nil || !resumed.NextAt.After(time.Now()) {
			t.Fatal(resumed, err)
		}
		advance(0)
		if done := f.waitSchedule(t, p.ID, 6, domain.ScheduleSucceeded); done.RemovedCount != 1 {
			t.Fatal(done)
		}
	})
}
