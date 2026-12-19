package platform_test

import (
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTaskProgressReportsAcrossCompletion(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	report, err := policyMCP[domain.WorkReport](t, f.server, owner.request.MCPToken, domain.ToolHandbackWork,
		domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report"}, TaskID: f.task.ID,
			HandbackInput: domain.HandbackInput{Outcome: domain.TaskCompleted, Report: "已核查固定版本并验证全部字段"}})
	if err != nil {
		t.Fatal(err)
	}
	coordinator := f.next(t)
	if coordinator.identity.MemberID != f.coordinator.ID || coordinator.identity.TaskID != "" {
		t.Fatal("报告没有送到当前协调员的独立聊天")
	}

	read := func(run taskRun, id domain.ID) map[string]any {
		t.Helper()
		out, err := policyMCP[map[string]any](t, f.server, run.request.MCPToken, domain.ToolReadTaskProgress,
			domain.ToolReadTaskProgressInput{TaskID: f.task.ID, ReportID: id})
		if err != nil {
			t.Fatal(err)
		}
		if out["task_id"] != string(f.task.ID) || out["assignee_member_id"] != string(f.owner.ID) {
			t.Fatalf("读取任务进展丢失任务或负责人：%v", out)
		}
		if _, found := out["current_submission_id"]; found {
			t.Error("查询任务进度返回了提交编号")
		}
		return out
	}
	for _, run := range []taskRun{owner, coordinator} {
		want := domain.TaskRunning
		if run.identity.MemberID == f.coordinator.ID {
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			want = domain.TaskCompleted
		}
		for _, id := range []domain.ID{"", report.ID} {
			out := read(run, id)
			if out["status"] != string(want) {
				t.Fatalf("报告查询得到任务状态 %v，期望 %s", out["status"], want)
			}
			if out["report_member_id"] != string(report.MemberID) || out["report_turn_id"] != string(report.AuthorTurnID) ||
				out["report_delegation_id"] != nil || out["artifacts"] != nil {
				t.Fatalf("负责人交回报告的来源不完整或包含多余字段 %v", out)
			}
			if out["report_id"] != string(report.ID) || out["latest_report"] != report.Report {
				t.Errorf("未收到实际交回的工作报告，查询报告编号 %q，返回 %q", id, out["latest_report"])
			}
		}
	}
	close(coordinator.release)
	f.waitForSettled(t, coordinator.identity.TurnID)
	f.message(t, domain.MessageInput{Content: "请查询任务进展", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("ask colleague"))
	chat := f.next(t)
	defer close(chat.release)
	if chat.identity.MemberID != f.child.ID || chat.identity.TaskID != "" {
		t.Fatal("需要普通成员的聊天轮次")
	}
	if out := read(chat, ""); out["latest_report"] != nil || out["report_id"] != nil ||
		out["report_member_id"] != nil || out["report_turn_id"] != nil || out["report_delegation_id"] != nil {
		t.Errorf("普通成员收到了报告内容 %q", out["latest_report"])
	}
	_, err = policyMCP[domain.ToolReadTaskProgressResult](t, f.server, chat.request.MCPToken, domain.ToolReadTaskProgress,
		domain.ToolReadTaskProgressInput{TaskID: f.task.ID, ReportID: report.ID})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("普通成员按编号读取报告，得到 %v", err)
	}
}

func TestTaskProgressScope(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	report, err := f.s.HandbackWork(f.ctx, f.scope, f.task.ID, domain.HandbackInput{Report: "旧字段已核对"}, key("report"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.next(t)
	defer close(chat.release)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "另一项目"}, key("another project"))
	if err != nil {
		t.Fatal(err)
	}
	other := f.fixture
	other.scope.ProjectID = project.ID
	cases := []struct {
		scope domain.Scope
		run   taskRun
		want  error
	}{
		{f.scope, owner, domain.Forbidden},
		{f.fixtureChannel(t, "另一频道", "other channel"), chat, domain.NotFound},
		{other.fixtureChannel(t, "另一项目的频道", "other project channel"), chat, domain.NotFound},
	}
	for _, tc := range cases {
		task, err := f.s.CreateTask(f.ctx, tc.scope, domain.TaskInput{Title: "其他工作"}, key("other task"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = policyMCP[domain.ToolReadTaskProgressResult](t, f.server, tc.run.request.MCPToken, domain.ToolReadTaskProgress,
			domain.ToolReadTaskProgressInput{TaskID: task.ID})
		if !errors.Is(err, tc.want) {
			t.Errorf("读取其他任务 %s，得到 %v，想要 %v", task.ID, err, tc.want)
		}
	}

	read := func(id domain.ID) (domain.ToolReadTaskProgressResult, error) {
		return policyMCP[domain.ToolReadTaskProgressResult](t, f.server, chat.request.MCPToken, domain.ToolReadTaskProgress,
			domain.ToolReadTaskProgressInput{TaskID: f.task.ID, ReportID: id})
	}
	if out, err := read(report.ID); err != nil || out.LatestReport != report.Report {
		t.Fatalf("修订前未读到原报告，错误 %v", err)
	}
	_, err = f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "改用新字段", Constraint: "改用新字段"}, key("revise"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := read(""); err != nil || out.ReportID != "" || out.LatestReport != "" ||
		out.ReportMemberID != "" || out.ReportTurnID != "" || out.ReportDelegationID != "" {
		t.Fatalf("任务修订后仍显示旧报告 %q，错误 %v", out.LatestReport, err)
	}
	if _, err := read(report.ID); !errors.Is(err, domain.NotFound) {
		t.Fatalf("按编号读取过期报告，得到 %v", err)
	}
}

func TestOwnerOutcomeKeepsIncompleteWorkOpen(t *testing.T) {
	for _, outcome := range []domain.TaskStatus{"", domain.TaskPartial, domain.TaskBlocked, domain.TaskReview} {
		t.Run(string(outcome), func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			report, err := policyMCP[domain.WorkReport](t, f.server, owner.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "partial"}, TaskID: f.task.ID, HandbackInput: domain.HandbackInput{Outcome: outcome, Report: "前端完成，账号和共享接口仍未实现"}})
			if err != nil {
				t.Fatal(err)
			}
			want := outcome
			if want == "" || want == domain.TaskReview {
				want = domain.TaskPartial
			}
			if report.Outcome != want {
				t.Fatal(report)
			}
			admin := f.next(t)
			close(admin.release)
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			expectCompletion(t, f, "")
			task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || (want != domain.TaskPartial && task.Status != want) || task.Assignment == nil {
				t.Fatalf("%v %v", task, err)
			}
			if want != domain.TaskPartial {
				return
			}
			next := f.next(t)
			if next.identity.MemberID != f.owner.ID || next.identity.AttemptID == owner.identity.AttemptID {
				t.Fatal("部分交付没有由负责人继续处理")
			}
			_, err = policyMCP[domain.WorkReport](t, f.server, next.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "done"}, TaskID: f.task.ID, HandbackInput: domain.HandbackInput{Outcome: domain.TaskCompleted, Report: "已完成双账号共享联调"}})
			if err != nil {
				t.Fatal(err)
			}
			close(f.next(t).release)
			close(next.release)
			f.waitForSettled(t, next.identity.TurnID)
			expectCompletion(t, f, next.identity.AttemptID)
		})
	}
}

func delegationSummary(t *testing.T) (collaborationFixture, taskRun) {
	t.Helper()
	f := collaborationSetup(t, false)
	owner := f.next(t)
	d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "检查页面"}, key("check"))
	if err != nil {
		t.Fatal(err)
	}
	child := f.next(t)
	_, err = policyMCP[domain.WorkReport](t, f.server, child.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "child"}, TaskID: f.task.ID, DelegationID: d.ID, HandbackInput: domain.HandbackInput{Report: "页面可用"}})
	if err != nil {
		t.Fatal(err)
	}
	close(child.release)
	f.waitForSettled(t, child.identity.TurnID)
	_, err = policyMCP[domain.WorkReport](t, f.server, owner.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "owner"}, TaskID: f.task.ID, HandbackInput: domain.HandbackInput{Outcome: domain.TaskCompleted, Report: "已集成并验证页面"}})
	if err != nil {
		t.Fatal(err)
	}
	close(f.next(t).release)
	close(owner.release)
	next := f.next(t)
	expectCompletion(t, f, "")
	return f, next
}

func TestCompletionSurvivesDelegationSummary(t *testing.T) {
	f, next := delegationSummary(t)
	close(next.release)
	f.waitForSettled(t, next.identity.TurnID)
	expectCompletion(t, f, next.identity.AttemptID)
}

func TestRecoverDelegationSummaryOnStart(t *testing.T) {
	f, next := delegationSummary(t)
	record := func(event string) {
		t.Helper()
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.InsertAudit(domain.AuditEvent{ID: domain.ID(event), Scope: f.scope, ActorID: domain.LocalUser, Type: event, EntityType: "task_pause", EntityID: f.task.ID, Payload: []byte("{}"), CreatedAt: time.Now().UTC()})
		}); err != nil {
			t.Fatal(err)
		}
	}
	restart := func() domain.TaskDetails {
		t.Helper()
		reopenFixture(t, &f.fixture)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	record("pause_requested")
	close(next.release)
	f.waitForSettled(t, next.identity.TurnID)
	if task := restart(); task.Status == domain.TaskCompleted || task.PauseState == "" {
		t.Fatal("暂停期间不应自动完成")
	}
	record("resumed")
	got := restart()
	if got.Status != domain.TaskCompleted || got.CompletedAttemptID != next.identity.AttemptID || got.CompletedAt == nil {
		t.Fatal("重启没有结清协作汇总", got.Status)
	}
	if task := restart(); task.CompletedAt == nil || !task.CompletedAt.Equal(*got.CompletedAt) {
		t.Fatal("重复启动改变了完成记录")
	}
}
