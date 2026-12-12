package platform_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func teamChat(t *testing.T, f collaborationFixture, question string) taskRun {
	t.Helper()
	f.message(t, domain.MessageInput{Content: question, RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key(question))
	chat := f.next(t)
	if chat.identity.MemberID != f.coordinator.ID || chat.identity.TaskID != "" {
		t.Fatal("管理员没有在聊天中接话")
	}
	return chat
}

func teamTool(t *testing.T, f collaborationFixture, run taskRun, in domain.ToolCreateMemberInput, want error) domain.Member {
	t.Helper()
	out, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolCreateMember, Input: in, PayloadSHA256: key(fmt.Sprint(in)).PayloadSHA256})
	if !errors.Is(err, want) {
		t.Fatalf("增员错误 = %v，期望 %v", err, want)
	}
	if err != nil {
		return domain.Member{}
	}
	return out.(domain.Member)
}

func TestTeamCoordinatorRecruitsForAnotherOwner(t *testing.T) {
	f := collaborationSetup(t, false)
	work := f.next(t)
	defer close(work.release)
	if work.identity.TaskID != f.task.ID || work.identity.MemberID != f.owner.ID {
		t.Fatal("负责人没有收到分派")
	}
	input := domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "recruit"}, TaskID: f.task.ID, Name: "兼容测试", Role: "核对旧版本"}
	teamTool(t, f, work, input, domain.Forbidden)
	chat := teamChat(t, f, "请安排旧版本复核")
	args := fmt.Sprintf(`{"idempotency_key":"recruit","task_id":%q,"name":"兼容测试","role":"核对旧版本"}`, f.task.ID)
	first := toolResponse[domain.Member](t, f.tool(chat, domain.MemberMCPPath, "create_member", args))
	if first.ID == "" || first.TaskID != f.task.ID || first.CreatorID != f.coordinator.ID || first.Lifecycle != domain.Temporary || first.ProviderID != f.coordinator.ProviderID {
		t.Fatalf("临时队友归属错误 %+v", first)
	}
	input.IdempotencyKey = "renamed"
	input.Name = "兼容核验"
	retry := teamTool(t, f, chat, input, nil)
	if retry.ID != first.ID {
		t.Fatal("重试重复增员")
	}
	input.IdempotencyKey, input.Role = "another role", "验收证据"
	second := teamTool(t, f, chat, input, nil)
	if second.ID == first.ID {
		t.Fatal("合并了独立分工")
	}
	input.IdempotencyKey, input.InviteMemberID = "existing", f.child.ID
	if got := teamTool(t, f, chat, input, nil); got.ID != f.child.ID {
		t.Fatal("没有复用已获准成员")
	}
	input.IdempotencyKey, input.InviteMemberID = "not a member", "other-channel"
	teamTool(t, f, chat, input, domain.Forbidden)
	input.IdempotencyKey, input.InviteMemberID, input.Role = "suitable", "", "协作"
	if got := teamTool(t, f, chat, input, nil); got.ID != f.child.ID {
		t.Fatal("没有优先复用同职责成员")
	}
	input.IdempotencyKey, input.TaskID = "bad task", "another-task"
	teamTool(t, f, chat, input, domain.NotFound)
	_, err := f.s.CallMemberTool(f.ctx, chat.identity, domain.MemberCall{Name: domain.ToolDelegateWork, Input: domain.ToolDelegateInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "assign"}, TaskID: f.task.ID, DelegationInput: domain.DelegationInput{DelegateMemberID: first.ID, Question: "核对表头"}}, PayloadSHA256: key("assign").PayloadSHA256})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("管理员绕过任务负责人 %v", err)
	}
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Assignment.MemberID != f.owner.ID || task.ActiveAttemptID != work.identity.AttemptID {
		t.Fatalf("增员更改分派 %v", err)
	}
	close(chat.release)
	again := teamChat(t, f, "继续确认原分工")
	defer close(again.release)
	input.IdempotencyKey, input.TaskID, input.Role = "next attempt", f.task.ID, "核对旧版本"
	if m := teamTool(t, f, again, input, nil); m.ID != first.ID {
		t.Fatal("跨轮重试重复加入")
	}
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 5 {
		t.Fatalf("成员数 %d, %v", len(members.Items), err)
	}
}

func TestTeamRespectsProfilesCapacityAndRequestRoots(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	profile := func(name string, forbidden bool) domain.AgentProfile {
		in := domain.ProfileInput{Name: name, Role: name, Model: "approved", ProviderID: "test"}
		if forbidden {
			in.PermissionRequirements = []domain.GrantScope{domain.ReadOnly}
		}
		p, err := f.s.SaveProfile(f.ctx, "", in, key(name))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	approved := profile("格式复审", false)
	blocked := profile("受限预设", true)
	p := domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, CoordinatorMemberID: f.coordinator.ID, DiscussionBudget: 4, MaxMembers: 5}
	_, err := f.s.SavePolicy(f.ctx, f.scope, p, key("cap"))
	if err != nil {
		t.Fatal(err)
	}
	chat := teamChat(t, f, "请找格式复审")
	in := domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "blocked"}, ProfileID: blocked.ID}
	teamTool(t, f, chat, in, domain.Forbidden)
	in.IdempotencyKey, in.ProfileID, in.Role = "approved", "", approved.Role
	first := teamTool(t, f, chat, in, nil)
	if first.ProfileID != approved.ID || first.Model != approved.Model || first.TaskID != "" {
		t.Fatalf("未采用获准预设 %+v", first)
	}
	in.IdempotencyKey = "replay"
	if retry := teamTool(t, f, chat, in, nil); retry.ID != first.ID {
		t.Fatal("同一请求新增了成员")
	}
	close(chat.release)
	another := teamChat(t, f, "另一份文档需要独立复审")
	defer close(another.release)
	other := teamTool(t, f, another, in, nil)
	if other.ID == first.ID {
		t.Fatal("两个根请求被合并")
	}
	in.IdempotencyKey, in.Role = "over cap", "额外职责"
	teamTool(t, f, another, in, domain.Conflict)
	in.IdempotencyKey, in.InviteMemberID = "reuse at capacity", f.child.ID
	if got := teamTool(t, f, another, in, nil); got.ID != f.child.ID {
		t.Fatal("满员时应允许复用")
	}
	p.Enabled = false
	_, err = f.s.SavePolicy(f.ctx, f.scope, p, key("disable"))
	if err != nil {
		t.Fatal(err)
	}
	in.IdempotencyKey = "disabled"
	teamTool(t, f, another, in, domain.Forbidden)
	if strings.Contains(another.request.Prompt, "受限预设") {
		t.Fatal("泄漏了不可用预设")
	}
}

func TestTeamBatchFailureLateReportAndRestart(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	chat := teamChat(t, f, "请为这个任务安排校验")
	recruit := func(role string) domain.Member {
		return teamTool(t, f, chat, domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: role}, Name: role, Role: role, TaskID: f.task.ID}, nil)
	}
	first, second := recruit("格式检查"), recruit("版本检查")
	close(chat.release)
	delegate := func(member domain.Member) domain.WorkDelegation {
		args := fmt.Sprintf(`{"idempotency_key":%q,"task_id":%q,"delegate_member_id":%q,"question":%q}`, member.Name, f.task.ID, member.ID, "请完成"+member.Role)
		return toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", args))
	}
	delegate(first)
	early := f.next(t)
	lateJob := delegate(second)
	close(owner.release)
	late := f.next(t)
	if early.identity.MemberID != first.ID || late.identity.MemberID != second.ID || !late.request.SingleUse ||
		!strings.Contains(late.request.Prompt, f.task.Acceptance) || strings.Contains(late.request.Prompt, first.Name) {
		t.Fatal("委派材料没有按受托者隔离")
	}
	early.outcome <- domain.RunFailed
	summary := f.next(t)
	if summary.identity.MemberID != f.owner.ID || summary.identity.TaskID != f.task.ID || !strings.Contains(summary.request.Prompt, "至少一项执行失败") {
		t.Fatal("没有向直接负责人汇总失败")
	}
	close(summary.release)
	status := teamChat(t, f, "另一位还在核对吗？")
	info := toolResponse[domain.ToolReadTaskProgressResult](t, f.tool(status, domain.MemberMCPPath, "read_task_progress", fmt.Sprintf(`{"task_id":%q}`, f.task.ID)))
	if info.AssigneeMemberID != f.owner.ID || info.Status != domain.TaskOpen {
		t.Fatal("进度查询改变负责人或状态")
	}
	close(status.release)
	artifact := toolResponse[domain.ArtifactVersion](t, f.tool(late, domain.MemberMCPPath, "publish_artifact", `{"idempotency_key":"publish","name":"check.csv","content":"header"}`))
	body := "版本已核对" + strings.Repeat("验", 220) + "原报告尾部"
	args := fmt.Sprintf(`{"idempotency_key":"late","task_id":%q,"delegation_id":%q,"report":%q,"artifacts":[{"artifact_id":%q,"version_id":%q}]}`, f.task.ID, lateJob.ID, body, artifact.ArtifactID, artifact.ID)
	one := toolResponse[domain.WorkReport](t, f.tool(late, domain.MemberMCPPath, "handback_work", args))
	retry := toolResponse[domain.WorkReport](t, f.tool(late, domain.MemberMCPPath, "handback_work", args))
	if one.ID == "" || one.ID != retry.ID || one.MemberID != second.ID {
		t.Fatal("迟到的交回未持久去重")
	}
	close(late.release)
	waitFor(t, func() bool {
		for _, run := range []taskRun{late, summary, status} {
			current, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
			if err != nil || current.State != domain.RunSucceeded {
				return false
			}
		}
		return true
	})
	f.message(t, domain.MessageInput{TaskID: f.task.ID, Content: "请接手修复", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("handover"))
	var handover domain.Decision
	waitFor(t, func() bool {
		pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range pending.Items {
			if d.Kind == domain.HandoverDecision && d.TaskID == f.task.ID {
				handover = d
				return true
			}
		}
		return false
	})
	accept := 0
	if _, err := f.s.AnswerDecision(f.ctx, handover.ID, domain.AnswerInput{Version: handover.Version, OptionIndex: &accept}, key("accept")); err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	if next.identity.MemberID != f.child.ID || next.identity.TaskID != f.task.ID || !strings.Contains(next.request.Prompt, string(one.ID)) ||
		!strings.Contains(next.request.Prompt, string(artifact.ID)) || strings.Contains(next.request.Prompt, "原报告尾部") {
		t.Fatal("接手后缺少同修订报告短摘或固定版本")
	}
	full := toolResponse[domain.ToolReadTaskProgressResult](t, f.tool(next, domain.MemberMCPPath, "read_task_progress", fmt.Sprintf(`{"task_id":%q,"report_id":%q}`, f.task.ID, one.ID)))
	if full.LatestReport != body || len(full.Artifacts) != 1 || full.Artifacts[0].VersionID != artifact.ID {
		t.Fatal("接手人不能回查完整交回")
	}
	close(next.release)
	waitFor(t, func() bool {
		a, err := f.s.AgentRun(f.ctx, next.identity.TurnID)
		return err == nil && a.State == domain.RunSucceeded
	})
	reopenFixture(t, &f.fixture)
	f.p.run = nil
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CancelTask(f.ctx, f.scope, f.task.ID, "停止后续修复", key("stop")); err != nil {
		t.Fatal(err)
	}
	directory, err := f.s.MemberDirectory(f.ctx, f.scope, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	exited := 0
	for _, m := range directory.Items {
		if (m.ID == first.ID || m.ID == second.ID) && m.Status == domain.MemberLeft {
			exited++
		}
	}
	if exited != 2 {
		t.Fatalf("临时成员已退出人数 %d", exited)
	}
	reports, err := f.s.WorkReports(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(reports.Items) != 1 || reports.Items[0].ID != one.ID || reports.Items[0].Report != body {
		t.Fatalf("重启后报告异常 %v", err)
	}
	content, err := f.s.ArtifactContent(f.ctx, f.scope, one.Artifacts[0])
	if err != nil || content.Content != "header" || content.Version.AuthorID != second.ID {
		t.Fatalf("退出后成果异常 %v", err)
	}
	for _, check := range []struct {
		member domain.ID
		total  int
	}{{f.owner.ID, 3}, {f.coordinator.ID, 2}, {f.child.ID, 1}} {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, check.member, domain.PageQuery{})
		if err != nil || len(runs.Items) != check.total {
			t.Fatalf("重复或错误唤醒，期望 %d，实际 %d，错误 %v", check.total, len(runs.Items), err)
		}
	}
}

func TestTeamExitHoldsCapacityUntilFinishing(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	_, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, CoordinatorMemberID: f.coordinator.ID, DiscussionBudget: 4, MaxMembers: 4}, key("capacity"))
	if err != nil {
		t.Fatal(err)
	}
	chat := teamChat(t, f, "需要一个检查员")
	member := teamTool(t, f, chat, domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "member"}, Role: "空表测试"}, nil)
	close(chat.release)
	f.message(t, domain.MessageInput{Content: "检查发布情况", RecipientMemberIDs: []domain.ID{member.ID}}, key("active member"))
	current := f.next(t)
	if current.identity.MemberID != member.ID {
		t.Fatal("未投递给临时成员")
	}
	left, err := f.s.LeaveMember(f.ctx, f.scope, member.ID, key("leave"))
	if err != nil || left.Status != domain.MemberLeft {
		t.Fatalf("未停止新分配 %v", err)
	}
	_, err = f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: member.ID, Question: "继续执行"}, key("reject leaving"))
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("退出后仍可委派 %v", err)
	}
	close(owner.release)
	replacement := teamChat(t, f, "补充缺少的队友")
	defer close(replacement.release)
	in := domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "replacement"}, Role: "兼容复查"}
	teamTool(t, f, replacement, in, domain.Conflict)
	close(current.release)
	waitFor(t, func() bool {
		r, err := f.s.AgentRun(f.ctx, current.identity.TurnID)
		return err == nil && r.State == domain.RunSucceeded
	})
	if add := teamTool(t, f, replacement, in, nil); add.ID == member.ID || add.ID == "" {
		t.Fatal("没有在执行结束后释放名额")
	}
}

func TestTeamBatchWaitsForBothReports(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	other := f.member(t, "交叉复核", domain.Permanent)
	delegate := func(member domain.Member) domain.WorkDelegation {
		args := fmt.Sprintf(`{"idempotency_key":%q,"task_id":%q,"delegate_member_id":%q,"question":"复核结果"}`, member.Name, f.task.ID, member.ID)
		return toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", args))
	}
	a := delegate(f.child)
	first := f.next(t)
	b := delegate(other)
	close(owner.release)
	second := f.next(t)
	if first.identity.MemberID != f.child.ID || second.identity.MemberID != other.ID {
		t.Fatal("受托者不符")
	}
	report := func(worker taskRun, job domain.WorkDelegation, text string) {
		args := fmt.Sprintf(`{"idempotency_key":"done","task_id":%q,"delegation_id":%q,"report":%q}`, f.task.ID, job.ID, text)
		toolResponse[domain.WorkReport](t, f.tool(worker, domain.MemberMCPPath, "handback_work", args))
		close(worker.release)
		waitFor(t, func() bool {
			run, err := f.s.AgentRun(f.ctx, worker.identity.TurnID)
			return err == nil && run.State == domain.RunSucceeded
		})
	}
	report(first, a, "格式正确")
	progress := teamChat(t, f, "核对到哪了？")
	check := toolResponse[domain.ToolReadTaskProgressResult](t, f.tool(progress, domain.MemberMCPPath, "read_task_progress", fmt.Sprintf(`{"task_id":%q}`, f.task.ID)))
	if check.LatestReport != "" || strings.Contains(progress.request.Prompt, "格式正确") {
		t.Fatal("管理员收到受托人仅交给负责人的报告")
	}
	close(progress.release)
	report(second, b, "内容符合预期")
	merged := f.next(t)
	defer close(merged.release)
	if merged.identity.MemberID != f.owner.ID || merged.identity.TaskID != f.task.ID ||
		!strings.Contains(merged.request.Prompt, "格式正确") || !strings.Contains(merged.request.Prompt, "内容符合预期") || !strings.Contains(merged.request.Prompt, "已交回 2 项，共 2 项") {
		t.Fatal("同一批委派没有汇总到直接负责人")
	}
}

func TestTeamSuppressedDelegationReturnsToOwner(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	held := teamChat(t, f, "先讨论后续方案")
	defer close(held.release)
	_, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "准备样例"}, key("delegate"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, f.child.ID, key("leave queued")); err != nil {
		t.Fatal(err)
	}
	close(owner.release)
	summary := f.next(t)
	defer close(summary.release)
	if summary.identity.MemberID != f.owner.ID || !strings.Contains(summary.request.Prompt, "至少一项执行失败") {
		t.Fatal("受托人退出后负责人未获知失败")
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, f.child.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Fatalf("退出人被重新派工 %v", err)
	}
}

func TestTeamExplicitWriteCanDelegateWithoutSharingDirectory(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "代码维护", domain.Permanent)
	tester := f.member(t, "功能复核", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, t.TempDir())
	initial := startDelegationPromptOwner(t, f)
	waitProviderRun(t, f, owner.ID, domain.RunRunning)
	in := domain.DelegationInput{DelegateMemberID: tester.ID, Question: "复核列顺序"}
	for _, write := range []bool{false, true} {
		attempt := in
		dir := &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "."}
		if write {
			attempt.DirectoryWrite = dir
		} else {
			attempt.DirectoryRead = dir
		}
		if _, err := f.s.DelegateWork(f.ctx, f.scope, task.ID, attempt, key(fmt.Sprintf("share %v", write))); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("未授权的目录下放 %v", err)
		}
	}
	dispatch, err := policyMCP[domain.WorkDelegation](t, libraryAPI(t, f), initial.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "independent"}, TaskID: task.ID, DelegationInput: in})
	if err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	readDelegationPrompt(t, req, dispatch)
	if strings.Contains(req.Prompt, string(grant.ID)) || strings.Contains(req.Prompt, grant.ResolvedRoot) || strings.Contains(req.Prompt, "directory_read") || strings.Contains(req.Prompt, "directory_write") {
		t.Fatal("受托人收到负责人目录权限")
	}
}

func TestTeamRestartRetainsMembersUntilUnknownReconciled(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	chat := teamChat(t, f, "临时协作准备")
	member := teamTool(t, f, chat, domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "helper"}, Role: "对照核验", TaskID: f.task.ID}, nil)
	close(chat.release)
	owner.outcome <- domain.RunUnknown
	waitFor(t, func() bool {
		current, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
		return err == nil && current.State == domain.RunUnknown
	})
	if _, err := f.s.CancelTask(f.ctx, f.scope, f.task.ID, "中止待核实执行", key("cancel")); err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f.fixture)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	status := func(want domain.MemberStatus) {
		t.Helper()
		roster, err := f.s.MemberDirectory(f.ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range roster.Items {
			if item.ID == member.ID && item.Status == want {
				return
			}
		}
		t.Fatalf("重启后临时成员状态未保持为 %s", want)
	}
	status(domain.MemberActive)
	input := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, owner.identity.AttemptID, input, key("reject active")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("在途进程提前对账 %v", err)
	}
	status(domain.MemberActive)
	f.p.inspect.Store(domain.ProcessAbsent)
	if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, owner.identity.AttemptID, input, key("confirm stopped")); err != nil {
		t.Fatal(err)
	}
	status(domain.MemberLeft)
}

func TestTeamCoordinatorReportRechecksCurrentRole(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	report, err := f.s.HandbackWork(f.ctx, f.scope, f.task.ID, domain.HandbackInput{Report: "交给管理员的复核说明"}, key("owner report"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.next(t)
	defer close(chat.release)
	read := func() (domain.ToolReadTaskProgressResult, error) {
		return policyMCP[domain.ToolReadTaskProgressResult](t, f.server, chat.request.MCPToken, domain.ToolReadTaskProgress, domain.ToolReadTaskProgressInput{TaskID: f.task.ID, ReportID: report.ID})
	}
	if out, err := read(); err != nil || out.LatestReport != report.Report {
		t.Fatalf("管理员未收到明确交回的原报告 %v", err)
	}
	request := domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "before replacement"}, TaskID: f.task.ID, Role: "数据比对"}
	teamTool(t, f, chat, request, nil)
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &f.child.ID}, key("replace default")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, CoordinatorMemberID: f.child.ID, DiscussionBudget: 4}, key("replace")); err != nil {
		t.Fatal(err)
	}
	teamTool(t, f, chat, request, domain.Forbidden)
	if _, err := read(); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("失权后仍能查阅报告 %v", err)
	}
}

func TestTeamAcceptanceWaitsForLiveVerifier(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	chat := teamChat(t, f, "安排独立验证")
	member := teamTool(t, f, chat, domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "reviewer"}, Role: "验证提交", TaskID: f.task.ID}, nil)
	close(chat.release)
	submission := f.submitForVerification(t, owner, []domain.ArtifactRef{})
	response[domain.Verification](t, f.requestVerifier(submission, member.ID), 201)
	verifier := f.next(t)
	if !strings.HasSuffix(verifier.request.MCPURL, verifierMCP) {
		t.Fatal("未启动指定的独立验证轮")
	}
	verdict := toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification", `{"idempotency_key":"verify","outcome":"passed","evidence":"已核对本版本的验收条件"}`))
	if verdict.VerifierID != member.ID || verdict.SubmissionID != submission.ID {
		t.Fatal("验证结果未绑定临时验证成员")
	}
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	review, err := f.s.Review(f.ctx, f.scope, f.task.ID, domain.ReviewInput{SubmissionID: submission.ID, Outcome: domain.ReviewAccepted}, key("accept verified"))
	if err != nil || review.ReviewedBy != domain.LocalUser {
		t.Fatalf("用户验收 %v", err)
	}
	status := func() domain.MemberStatus {
		t.Helper()
		roster, err := f.s.MemberDirectory(f.ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range roster.Items {
			if item.ID == member.ID {
				return item.Status
			}
		}
		t.Fatal("原成员消失")
		return ""
	}
	if status() != domain.MemberActive {
		t.Fatal("验证轮尚未结束时提前退出")
	}
	close(verifier.release)
	waitFor(t, func() bool { return status() == domain.MemberLeft })
	checks := response[domain.Page[domain.Verification]](t, f.request("GET", f.path()+"/verifications", "", "", ""), 200)
	if len(checks.Items) != 2 || checks.Items[0].ID != verdict.ID || checks.Items[0].VerifierID != member.ID {
		t.Fatal("验收后无法回查原验证身份")
	}
}

func TestTeamPresetKeepsSeparateChannelSessions(t *testing.T) {
	f := newFixture(t)
	other := runtimeFixtureChannel(t, f, "私人草稿")
	profile, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "校对", Role: "文本检查", ProviderID: "test"}, key("same profile"))
	if err != nil {
		t.Fatal(err)
	}
	join := func(scope domain.Scope) domain.Member {
		member, err := f.s.SaveMember(f.ctx, scope, "", domain.MemberInput{ProfileID: profile.ID}, key("join "+string(scope.ChannelID)))
		if err != nil {
			t.Fatal(err)
		}
		return member
	}
	a, b := join(f.scope), join(other)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(m domain.Member, body string) domain.RunRequest {
		scope := domain.Scope{ProjectID: m.ProjectID, ChannelID: m.ChannelID}
		message := runtimeFixtureSend(t, f, scope, domain.MessageInput{Content: body, RecipientMemberIDs: []domain.ID{m.ID}}, key(body))
		req := nextRun(t, f.p)
		waitForContextRun(t, f, scope, m.ID, message.ID)
		if !strings.Contains(req.Prompt, body) {
			t.Fatal("原消息未到达指定频道会话")
		}
		return req
	}
	first := send(a, "主频道原话")
	private := send(b, "私有频道原话")
	again := send(a, "主频道追问")
	if first.SessionID == private.SessionID || private.NativeSessionID != "" || again.SessionID != first.SessionID || strings.Contains(private.Prompt, "主频道原话") || strings.Contains(again.Prompt, "私有频道原话") {
		t.Fatal("同一预设跨频道复用了会话或正文")
	}
}
