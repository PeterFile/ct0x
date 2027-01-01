package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
)

func plannedInspection(t *testing.T, f fixture, target domain.InspectionTarget, token string) domain.ScheduleTarget {
	t.Helper()
	g, err := f.s.GrantInspection(f.ctx, target, key(token))
	if err != nil {
		t.Fatal(err)
	}
	return domain.ScheduleTarget{Kind: "inspection", GrantID: g.ID, ProjectID: target.ProjectID, BotID: target.BotID}
}

func TestScheduledInspectionSleepRestartAndAccept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := directProjectRoot(t)
		file := filepath.Join(root, "inventory.go")
		const content = "package inventory\n// TODO 核对库存下限\n"
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		original, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		f, driver, target := inspectionFixture(t, root)
		before, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		choice := plannedInspection(t, f, target, "grant")
		p := f.schedule(t, choice, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5})
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		nextDue := p.NextAt.Add(25 * time.Minute)
		time.Sleep(time.Until(nextDue.Add(-10 * time.Second)))
		start := func() {
			t.Helper()
			reopenFixture(t, &f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		start()
		first := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
		if first.Trigger != "scheduled" || first.Missed != 4 || !first.ScheduledAt.Equal(p.NextAt.Add(20*time.Minute)) ||
			first.InspectionID != first.ID || driver.calls.Load() != 1 {
			t.Fatal(first, driver.calls.Load())
		}
		start()
		if same := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded); same.ID != first.ID || driver.calls.Load() != 1 {
			t.Fatal(same)
		}
		time.Sleep(time.Until(nextDue))
		synctest.Wait()
		next := f.waitSchedule(t, p.ID, 2, domain.ScheduleSucceeded)
		if !next.ScheduledAt.Equal(nextDue) || next.InspectionID == "" || next.InspectionID == first.InspectionID || next.Missed != 0 || driver.calls.Load() != 2 {
			t.Fatal(next, driver.calls.Load())
		}
		item := inspectionSuggestions(t, f, domain.SuggestionPending, 1)[0]
		if item.SeenCount != 2 || item.BotID != target.BotID || item.GrantID != choice.GrantID || item.FirstInspectionID != first.ID {
			t.Fatal(item)
		}
		for id, added := range map[domain.ID]int{first.InspectionID: 1, next.InspectionID: 0} {
			report, err := f.s.InspectionReport(f.ctx, id)
			if err != nil || report.Inspection.ID != id || report.Inspection.Added != added || report.Inspection.Found != 1 ||
				report.Inspection.ActualUSD == nil || *report.Inspection.ActualUSD != .01 || len(report.Suggestions) != 1 || report.Suggestions[0].ID != item.ID {
				t.Fatal(report, err)
			}
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != content {
			t.Fatal("采纳前改动源码", err)
		}
		if current, err := os.Stat(file); err != nil || !os.SameFile(original, current) || !original.ModTime().Equal(current.ModTime()) {
			t.Fatal("采纳前重写源码", err)
		}
		if history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{}); err != nil || len(history.Items) != len(before.Items) {
			t.Fatal(history, err)
		}
		if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 0 || len(f.p.runs) != 0 {
			t.Fatal(tasks, err)
		}
		action := domain.SuggestionAction{Action: "accept", Version: item.Version}
		firstTask, err := f.s.ReviewSuggestion(f.ctx, item.ID, action, key("accept"))
		if err != nil || firstTask.TaskID == "" {
			t.Fatal(firstTask, err)
		}
		synctest.Wait()
		again, err := f.s.ReviewSuggestion(f.ctx, item.ID, action, key("accept-again"))
		if err != nil || again.TaskID != firstTask.TaskID || len(again.History) != 1 {
			t.Fatal(again, err)
		}
		synctest.Wait()
		if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 1 ||
			tasks.Items[0].ID != firstTask.TaskID || tasks.Items[0].AssigneeMemberID != target.MemberID {
			t.Fatal(tasks, err)
		}
		if runs, err := f.s.AgentRuns(f.ctx, f.scope, target.MemberID, domain.PageQuery{}); err != nil || len(runs.Items) != 1 ||
			runs.Items[0].TaskID != firstTask.TaskID || runs.Items[0].AcceptedAt == nil || len(f.p.runs) != 1 {
			t.Fatal(runs, err)
		}
	})
}

func TestScheduledInspectionRequiresOriginalGrant(t *testing.T) {
	f, driver, target := inspectionFixture(t, "")
	inspectionTask(t, f, "核对库存")
	choice := plannedInspection(t, f, target, "grant")
	rule := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30}
	for name, change := range map[string]func(*domain.ScheduleTarget){
		"missing":    func(t *domain.ScheduleTarget) { t.GrantID = "" },
		"unknown":    func(t *domain.ScheduleTarget) { t.GrantID = "missing" },
		"bot":        func(t *domain.ScheduleTarget) { t.BotID = "another" },
		"project":    func(t *domain.ScheduleTarget) { t.ProjectID = "another" },
		"message":    func(t *domain.ScheduleTarget) { t.Content = "直接执行" },
		"memory":     func(t *domain.ScheduleTarget) { t.AllowDuplicateRemoval = true },
		"chat":       func(t *domain.ScheduleTarget) { t.DirectChatID = "chat" },
		"channel":    func(t *domain.ScheduleTarget) { t.ChannelID = target.ChannelID },
		"subarea":    func(t *domain.ScheduleTarget) { t.TaskID = "task" },
		"member":     func(t *domain.ScheduleTarget) { t.MemberID = target.MemberID },
		"assignment": func(t *domain.ScheduleTarget) { t.AssignmentID = "assignment" },
		"send-with-grant": func(t *domain.ScheduleTarget) {
			t.Kind, t.BotID, t.ChannelID, t.MemberID, t.Content = "channel", "", target.ChannelID, target.MemberID, "执行"
		},
		"other": func(t *domain.ScheduleTarget) { t.Kind, t.Content = "new_direct_chat", "直接执行" },
	} {
		bad := choice
		change(&bad)
		if _, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: "越权", Target: bad, Rule: rule}, key(name)); err == nil {
			t.Fatalf("错误目标被接受 %s", name)
		}
	}
	p := f.schedule(t, choice, rule)
	pending := f.runSchedule(t, p, "before-revoke")
	if _, err := f.s.RevokeInspection(f.ctx, choice.GrantID, key("revoke")); err != nil {
		t.Fatal(err)
	}
	renewed := plannedInspection(t, f, target, "renew")
	if renewed.GrantID == choice.GrantID {
		t.Fatal("撤销后复用了原授权")
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := f.waitSchedule(t, p.ID, 1, domain.ScheduleSkipped)
	if run.ID != pending.ID || run.InspectionID != "" || driver.calls.Load() != 0 || !strings.Contains(run.Reason, "授权") {
		t.Fatal(run, driver.calls.Load())
	}
	paused, err := f.s.Schedule(f.ctx, p.ID)
	if err != nil || paused.State != domain.SchedulePaused || paused.NextAt != nil || paused.ActiveRunID != "" || paused.Version == p.Version {
		t.Fatal(paused, err)
	}
	if _, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "resume", Version: paused.Version}, key("resume")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("原巡检计划借用新授权恢复", err)
	}
	if _, err := f.s.RunSchedule(f.ctx, p.ID, paused.Version, key("run-revoked")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("原巡检计划借用新授权运行", err)
	}
	updated := p.ScheduleInput
	updated.Target = renewed
	current, err := f.s.CreateSchedule(f.ctx, updated, key("new-plan"))
	if err != nil || current.ID == p.ID {
		t.Fatal(current, err)
	}
	f.runSchedule(t, current, "renewed")
	if got := f.waitSchedule(t, current.ID, 1, domain.ScheduleSucceeded); got.InspectionID == "" || driver.calls.Load() != 1 {
		t.Fatal(got, driver.calls.Load())
	}
}

func TestScheduledInspectionBudgetBeforeClaimAndDispatch(t *testing.T) {
	f, driver, target := inspectionFixture(t, "")
	inspectionTask(t, f, "待检查")
	choice := plannedInspection(t, f, target, "grant")
	rule := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}
	p := f.schedule(t, choice, rule)
	f.runSchedule(t, p, "manual")
	cfg := budgetConfig()
	cfg.Revision = 1
	cfg.Rates[0].Model = target.Model
	cfg.Limits[0].LimitUSD = .01
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("restrict")); err != nil {
		t.Fatal(err)
	}
	if again := f.schedule(t, choice, rule); again.ID != p.ID {
		t.Fatal("预算变化后相同请求丢失了已创建的计划")
	}
	if _, err := f.s.CreateSchedule(f.ctx, p.ScheduleInput, key("other")); !errors.Is(err, domain.Conflict) {
		t.Fatal("预算不足仍创建巡检计划", err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	got := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed)
	if got.InspectionID != "" || got.Reason == "" || driver.calls.Load() != 0 {
		t.Fatal(got)
	}
	if page, err := f.s.Inspections(f.ctx, target.ProjectID, domain.PageQuery{}); err != nil || len(page.Items) != 0 {
		t.Fatal(page, err)
	}
	paused, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "pause", Version: p.Version}, key("pause"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "resume", Version: paused.Version}, key("resume")); !errors.Is(err, domain.Conflict) {
		t.Fatal("预算不足仍恢复巡检计划", err)
	}
}

func (f fixture) legacyInspectionSchedule(t *testing.T, target domain.ScheduleTarget, first time.Time) domain.Schedule {
	t.Helper()
	plan := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5, At: &first})
	plan.Rule.IntervalMinutes = 1
	plan.Version++
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.EditSchedule(plan) }); err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestScheduledInspectionOverlapAndAutomaticFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, driver, target := inspectionFixture(t, "")
		inspectionTask(t, f, "待检查")
		choice := plannedInspection(t, f, target, "grant")
		blocked := make(chan struct{})
		driver.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
			if err := req.Bind(domain.ProviderEvent{}); err != nil {
				return domain.InspectionModelReply{}, err
			}
			select {
			case <-blocked:
			case <-ctx.Done():
				return domain.InspectionModelReply{}, ctx.Err()
			}
			return inspectionReply(req), errors.New("private-driver-error")
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		start := time.Now().UTC().Add(time.Second)
		p := f.legacyInspectionSchedule(t, choice, start)
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		first := f.waitSchedule(t, p.ID, 1, domain.ScheduleRunning)
		if first.InspectionID != first.ID || driver.calls.Load() != 1 {
			t.Fatal(first)
		}
		if manual := f.runSchedule(t, p, "overlap"); manual.ID != first.ID {
			t.Fatal(manual)
		}
		if _, err := f.s.InspectProject(f.ctx, choice.GrantID, key("direct")); !errors.Is(err, domain.Conflict) {
			t.Fatal("同一授权重复开始巡检", err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if overlap := f.waitSchedule(t, p.ID, 2, domain.ScheduleSkipped); overlap.InspectionID != "" || driver.calls.Load() != 1 {
			t.Fatal(overlap, driver.calls.Load())
		}
		close(blocked)
		synctest.Wait()
		for failures := 1; failures < 3; failures++ {
			current, err := f.s.Schedule(f.ctx, p.ID)
			if err != nil || current.ConsecutiveFailures != failures || current.State != domain.ScheduleActive {
				t.Fatal(current, err)
			}
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			f = restartDirectFixture(t, f)
			synctest.Wait()
		}
		dead := f.waitSchedule(t, p.ID, 4, domain.ScheduleFailed)
		if dead.InspectionID == "" || strings.Contains(dead.Reason, "private-driver-error") || driver.calls.Load() != 3 {
			t.Fatal(dead, driver.calls.Load())
		}
		page, err := f.s.ScheduleFailures(f.ctx, "open", domain.PageQuery{})
		if err != nil || len(page.Items) != 1 || page.Items[0].Schedule.State != domain.ScheduleAutoPaused ||
			page.Items[0].Schedule.ConsecutiveFailures != 3 || page.Items[0].Run.ID != dead.ID || page.Items[0].Run.InspectionID != dead.InspectionID {
			t.Fatal(page, err)
		}
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		f = restartDirectFixture(t, f)
		synctest.Wait()
		after, err := f.s.ScheduleFailures(f.ctx, "open", domain.PageQuery{})
		if err != nil || len(after.Items) != 1 || after.Items[0].Run.ID != dead.ID || after.Items[0].Schedule.NextAt != nil ||
			driver.calls.Load() != 3 {
			t.Fatal("暂停后重启没有保留原死信或重复执行了巡检", after, err)
		}
	})
}
