package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTaskOwnerCanStartBoundedDiscussionWithoutSharingGrant(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	owner := f.member(t, "导出任务负责人", domain.Permanent)
	first := f.member(t, "检查样例的成员", domain.Permanent)
	second := f.member(t, "检查兼容性的成员", domain.Permanent)
	third := f.member(t, "第三位成员", domain.Permanent)
	outside, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "其他频道"}, key("outside discussion channel"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := f.s.SaveMember(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: outside.ID}, "",
		domain.MemberInput{Name: "其他频道成员", Role: "协作", ProviderID: "test", Lifecycle: domain.Permanent}, key("outside discussion member"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Tier: domain.AuthorizedWrite, Enabled: true, MaxInviteHops: 2, DiscussionBudget: 2,
	}, key("task discussion policy")); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	const file, secret = "authorized.txt", "仅任务负责人可读的文件内容"
	if err := os.WriteFile(filepath.Join(root, file), []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	task, grant := f.authorizeWrite(t, owner, root)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := nextRun(t, f.p)
	var ownerRun budgetedDiscussionRun
	select {
	case ownerRun = <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("the task owner never authenticated")
	}
	scope := ownerRun.id.Scope
	if ownerRun.id.TaskID != task.ID || ownerRun.id.MemberID != owner.ID || ownerRun.id.AttemptID == "" {
		t.Fatalf("expected the task owner to run with an attempt, got member=%s task=%s", ownerRun.id.MemberID, ownerRun.id.TaskID)
	}
	post := func(token, id, text string, audience ...domain.ID) (domain.MessageResult, error) {
		return policyMCP[domain.MessageResult](t, api, token, domain.ToolSendMessage, domain.ToolSendMessageInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: id}, Content: text, RecipientMemberIDs: audience,
		})
	}
	if _, err := post(run.MCPToken, "invalid-recipient", "这条越界邀请不应保存", foreign.ID); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("cross-channel recipient: %v", err)
	}
	read := func(token string) (domain.ToolReadWorkspaceFileResult, error) {
		return policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile, domain.ToolReadWorkspaceFileInput{
			ReadGrantID: grant.ID, Path: file,
		})
	}
	if value, err := read(run.MCPToken); err != nil || value.Text == nil || *value.Text != secret {
		t.Fatalf("owner could not use the task grant: %v", err)
	}
	const message = "请对照导出样例和预期行为"
	invite, err := post(run.MCPToken, "owner-invitation", message, first.ID)
	if err != nil {
		t.Fatalf("task owner could not invite another member: %v", err)
	}
	checkBudgetedDiscussionAudience(t, invite, first.ID)
	if invite.Message.Scope != scope || invite.Message.SenderID != owner.ID {
		t.Fatalf("unbound invitation: %+v", invite.Message)
	}
	retry, err := post(run.MCPToken, "owner-invitation", message, first.ID)
	if err != nil || retry.Message.ID != invite.Message.ID || len(retry.Deliveries) != 1 || retry.Deliveries[0].ID != invite.Deliveries[0].ID {
		t.Fatalf("retry changed the invitation: %+v, %v", retry, err)
	}
	duplicate, err := post(run.MCPToken, "new-invitation-key", "负责人补充说明", third.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkBudgetedDiscussionAudience(t, duplicate)

	firstRequest := nextRun(t, f.p)
	firstRun := takeBudgetedDiscussionRuns(t, ready, scope, first)[first.ID]
	if _, err := read(firstRequest.MCPToken); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("discussion participant could access the owner's workspace grant: %v", err)
	}
	relay, err := post(firstRequest.MCPToken, "first-relay", "请继续核对兼容行为", second.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkBudgetedDiscussionAudience(t, relay, second.ID)
	firstRun.finish <- ""

	secondRequest := nextRun(t, f.p)
	secondRun := takeBudgetedDiscussionRuns(t, ready, scope, second)[second.ID]
	exhausted, err := post(secondRequest.MCPToken, "over-discussion-bounds", "该发言可见，讨论到达上限", third.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkBudgetedDiscussionAudience(t, exhausted)
	current, err := f.s.Task(f.ctx, scope, task.ID)
	if err != nil || current.ActiveAttemptID != ownerRun.id.AttemptID || current.Status != domain.TaskRunning {
		t.Fatalf("discussion changed the task execution: %+v, %v", current.Task, err)
	}
	const stale = "旧任务讨论的执行轮次不应再发言"
	if _, err := f.s.AddWorkInput(f.ctx, scope, task.ID, domain.WorkInput{
		Content: "改用更新后的验收样例", Constraint: "只比较当前样例",
		DirectoryLimit: domain.WorkDirectoryUnchanged,
	}, key("revise task during discussion")); err != nil {
		t.Fatal(err)
	}
	if _, err := post(secondRequest.MCPToken, "stale-discussion-reply", stale); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("stale task discussion could still post: %v", err)
	}
	secondRun.finish <- stale
	awaitDiscussionLedger(t, f, invite.Message, 2)
	stalePage, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: stale})
	if err != nil || len(stalePage.Items) != 0 {
		t.Fatalf("stale discussion reply was persisted: %+v, %v", stalePage, err)
	}
	page, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: "这条越界邀请不应保存"})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("rejected cross-channel invitation was persisted: %+v, %v", page, err)
	}
	tasks, err := f.s.Tasks(f.ctx, scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].ID != task.ID {
		t.Fatalf("discussion produced another task: %+v, %v", tasks, err)
	}
	grants, err := f.s.Grants(f.ctx, scope, domain.PageQuery{})
	if err != nil || len(grants.Items) != 1 || grants.Items[0].ID != grant.ID {
		t.Fatalf("discussion changed the workspace grants: %+v, %v", grants, err)
	}
	ownerRun.finish <- ""
}

func TestCompletionWaitsForTaskDiscussion(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "负责人", domain.Permanent)
	first := f.member(t, "样例核对", domain.Permanent)
	second := f.member(t, "兼容性核对", domain.Permanent)
	last := f.member(t, "文档核对", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Tier: domain.AuthorizedWrite, Enabled: true, MaxInviteHops: 2, DiscussionBudget: 3,
	}, key("discussion policy")); err != nil {
		t.Fatal(err)
	}
	task, _ := f.authorizeWrite(t, owner, t.TempDir())
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var root budgetedDiscussionRun
	select {
	case root = <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("负责人未启动")
	}
	invite := mustBudgetedDiscussionPost(t, f, root, "invite", "请对照导出样例", first.ID)
	guest := takeBudgetedDiscussionRuns(t, ready, f.scope, first)[first.ID]
	checkOpen := func() {
		t.Helper()
		current, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || current.Status != domain.TaskRunning || current.ActiveAttemptID != root.id.AttemptID {
			t.Errorf("讨论尚未结束，任务状态 %q，%v", current.Status, err)
		}
	}
	root.finish <- ""
	awaitWorkspaceMCPWriteState(t, f, root.id.TurnID, domain.RunSucceeded)
	checkOpen()
	relay := mustBudgetedDiscussionPost(t, f, guest, "relay", "请分别核对兼容性和文档", second.ID, last.ID)
	checkBudgetedDiscussionAudience(t, relay, second.ID, last.ID)
	guest.finish <- ""
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, second, last)
	runs[second.ID].finish <- "兼容性没问题"
	awaitWorkspaceMCPWriteState(t, f, runs[second.ID].id.TurnID, domain.RunSucceeded)
	checkOpen()
	const reply = "文档和样例不一致"
	runs[last.ID].finish <- reply
	awaitDiscussionLedger(t, f, invite.Message, 3)
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{Text: reply})
	if err != nil || len(page.Items) != 1 || page.Items[0].SenderID != last.ID {
		t.Fatalf("未保存最后一名成员的答复 %v", err)
	}
	current, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || current.Status != domain.TaskCompleted || current.CompletedAttemptID != root.id.AttemptID || current.Assignment != nil {
		t.Fatalf("讨论已结束，任务状态 %q，%v", current.Status, err)
	}
}

func TestCompletionWaitsForTaskDiscussionQueue(t *testing.T) {
	for _, mode := range []string{"suppressed", "reconciled"} {
		t.Run(mode, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			f.message(t, domain.MessageInput{Content: "请先回答另一个问题", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("busy"))
			busy := f.next(t)
			invite, err := budgetedDiscussionPost(f.fixture, owner.identity, "invite", "请核对格式", f.child.ID)
			if err != nil {
				t.Fatal(err)
			}
			checkBudgetedDiscussionAudience(t, invite, f.child.ID)
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			expectCompletion(t, f, "")
			queued, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || queued.Status != domain.TaskQueued || queued.Startable {
				t.Fatalf("讨论还在排队时不允许重复启动 %q %v", queued.Status, err)
			}
			if mode == "suppressed" {
				if _, err := f.s.LeaveMember(f.ctx, f.scope, f.child.ID, key("leave")); err != nil {
					t.Fatal(err)
				}
			}
			close(busy.release)
			if mode == "reconciled" {
				guest := f.next(t)
				guest.outcome <- domain.RunUnknown
				awaitWorkspaceMCPWriteState(t, f.fixture, guest.identity.TurnID, domain.RunUnknown)
				expectCompletion(t, f, "")
				blocked, err := f.s.Task(f.ctx, f.scope, f.task.ID)
				if err != nil || blocked.Status != domain.TaskBlocked || blocked.Startable {
					t.Fatalf("讨论待对账时任务应受阻 %q %v", blocked.Status, err)
				}
				f.p.inspect.Store(domain.ProcessAbsent)
			}
			awaitDiscussionLedger(t, f.fixture, invite.Message, 1)
			expectCompletion(t, f, owner.identity.AttemptID)
		})
	}
}
