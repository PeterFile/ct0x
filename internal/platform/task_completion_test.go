package platform_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestCompletionPersistsOwnerAndArchivesOnlyWork(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	close(owner.release)
	awaitWorkspaceMCPWriteState(t, f.fixture, owner.identity.TurnID, domain.RunSucceeded)
	var completed time.Time
	read := func() {
		t.Helper()
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status != domain.TaskCompleted || task.CompletedAttemptID != owner.identity.AttemptID || task.CompletedAt == nil ||
			task.ActiveAttemptID != "" || task.Assignment != nil || task.Mandate == nil {
			t.Fatalf("负责人已成功，任务状态 %q，仍有分派 %t", task.Status, task.Assignment != nil)
		}
		if !completed.IsZero() && !completed.Equal(*task.CompletedAt) {
			t.Fatal("重启改变了完成时间")
		}
		completed = *task.CompletedAt
		pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
		if err != nil || len(pending.Items) != 0 {
			t.Fatalf("完成后仍有待办 %d, %v", len(pending.Items), err)
		}
		sessions, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		var work, chat bool
		for _, session := range sessions.Items {
			if session.MemberID != f.owner.ID {
				continue
			}
			switch session.TaskID {
			case f.task.ID:
				work = session.ArchivedAt != nil && session.ArchivedAt.Equal(*task.CompletedAt)
			case "":
				chat = session.ArchivedAt == nil
			}
		}
		if !work || !chat {
			t.Fatalf("任务会话归档 %t，原频道可继续 %t", work, chat)
		}
	}
	read()
	reopenFixture(t, &f.fixture)
	read()
	if _, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("again")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("已完成任务不能再次启动 %v", err)
	}
	if _, err := f.s.CancelTask(f.ctx, f.scope, f.task.ID, "稍后再做", key("late-stop")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("已完成任务不能停止 %v", err)
	}
}

func expectCompletion(t *testing.T, f collaborationFixture, attempt domain.ID) {
	t.Helper()
	task := response[domain.TaskDetails](t, f.request("GET", f.path(), "", "", ""), 200)
	if attempt == "" {
		if task.Status == domain.TaskCompleted || task.CompletedAttemptID != "" || task.CompletedAt != nil {
			t.Fatal("仍有工作或未收到成功回执时提前完成")
		}
		return
	}
	if task.Status != domain.TaskCompleted || task.CompletedAt == nil || task.CompletedAttemptID != attempt || task.Assignment != nil {
		t.Fatalf("完成记录未绑定当前负责人尝试，任务状态 %q", task.Status)
	}
}

func TestCompletionAfterAnswer(t *testing.T) {
	for _, when := range []string{"early", "late"} {
		t.Run(when, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			q := consoleQuestion(t, f.fixture, owner.identity, f.task.ID, "使用哪种格式", "format")
			answer := func() {
				t.Helper()
				input := domain.AnswerInput{Version: q.Version, Text: "CSV"}
				a, err := f.s.AnswerDecision(f.ctx, q.ID, input, key("from-chat"))
				if err != nil {
					t.Fatal(err)
				}
				b, err := f.s.AnswerDecision(f.ctx, q.ID, input, key("from-inbox"))
				if err != nil || a.AnswerID == "" || a.AnswerID != b.AnswerID {
					t.Fatalf("重复回答未复用同一回执 %v", err)
				}
			}
			if when == "early" {
				answer()
			}
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			expectCompletion(t, f, "")
			if when == "late" {
				answer()
			}
			next := f.next(t)
			if next.identity.MemberID != f.owner.ID || next.identity.TaskID != f.task.ID || next.identity.AttemptID == owner.identity.AttemptID {
				t.Fatal("答复交给了其他工作")
			}
			close(next.release)
			f.waitForSettled(t, next.identity.TurnID)
			expectCompletion(t, f, next.identity.AttemptID)
		})
	}
}

func TestCompletionRequiresNativeResumption(t *testing.T) {
	for _, progress := range []string{"claimed", "received", "resumed"} {
		t.Run(progress, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			p, d := nativePrompt(t, f, owner, nativeInput(t, f, owner))
			defer p.Close()
			answer, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, Text: "CSV"}, key("answer"))
			if err != nil {
				t.Fatal(err)
			}
			awaitNative(t, p)
			if _, err := p.Claim(f.ctx); err != nil {
				t.Fatal(err)
			}
			if progress != "claimed" {
				if err := p.Record(f.ctx, domain.NativeReceived); err != nil {
					t.Fatal(err)
				}
			}
			var completed domain.ID
			if progress == "resumed" {
				if err := p.Record(f.ctx, domain.NativeResumed); err != nil {
					t.Fatal(err)
				}
				completed = owner.identity.AttemptID
			}
			p.Close()
			noNativeWake(t, f, answer)
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			expectCompletion(t, f, completed)
		})
	}
}

func TestCompletionRechecksOwnerAfterDelegate(t *testing.T) {
	for _, state := range []domain.RunState{domain.RunSucceeded, domain.RunFailed} {
		t.Run(string(state), func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			body := fmt.Sprintf(`{"delegate_member_id":%q,"question":"检查导出字段"}`, f.child.ID)
			d := response[domain.WorkDelegation](t, f.request("POST", f.path()+"/delegations", body, "delegate", ""), 201)
			child := f.next(t)
			args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"字段无误"}`, f.task.ID, d.ID)
			toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
			close(owner.release)
			summary := f.next(t)
			if summary.identity.MemberID != f.owner.ID || summary.identity.AttemptID == owner.identity.AttemptID {
				t.Fatal("负责人未收到独立汇总轮")
			}
			summary.outcome <- state
			awaitWorkspaceMCPWriteState(t, f.fixture, summary.identity.TurnID, state)
			expectCompletion(t, f, "")
			close(child.release)
			f.waitForSettled(t, child.identity.TurnID)
			var completed domain.ID
			if state == domain.RunSucceeded {
				completed = summary.identity.AttemptID
			}
			expectCompletion(t, f, completed)
		})
	}
}

func TestCompletionRequiresCurrentInput(t *testing.T) {
	for _, revision := range []string{"unchanged", "updated"} {
		t.Run(revision, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			input := domain.WorkInput{Content: "加日期列"}
			if revision == "updated" {
				input.Constraint = "保留原日期字段"
			}
			w, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, input, key("extra"))
			if err != nil {
				t.Fatal(err)
			}
			close(owner.release)
			next := f.next(t)
			expectCompletion(t, f, "")
			var completed domain.ID
			if revision == "updated" {
				body := fmt.Sprintf(`{"idempotency_key":"confirm","work_input_id":%q}`, w.ID)
				toolResponse[domain.TaskWorkInput](t, f.tool(next, domain.MemberMCPPath, "confirm_work_input", body))
				completed = next.identity.AttemptID
			}
			close(next.release)
			f.waitForSettled(t, next.identity.TurnID)
			expectCompletion(t, f, completed)
		})
	}
}

func TestCompletionRejectsUnknownAndReconciledFailure(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	owner.outcome <- domain.RunUnknown
	awaitWorkspaceMCPWriteState(t, f.fixture, owner.identity.TurnID, domain.RunUnknown)
	expectCompletion(t, f, "")
	f.p.inspect.Store(domain.ProcessAbsent)
	input := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	result, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, owner.identity.AttemptID, input, key("reconcile"))
	if err != nil || result.Attempt.State != domain.RunFailedReconciled {
		t.Fatalf("未知任务未按失败对账 %v", err)
	}
	expectCompletion(t, f, "")
}

func TestCompletionRejectsRevokedAuthority(t *testing.T) {
	f := collaborationSetup(t, true)
	owner := f.next(t)
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Mandate == nil || len(task.Mandate.GrantIDs) != 1 {
		t.Fatalf("缺少目录授权 %v", err)
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, task.Mandate.GrantIDs[0], key("revoke")); err != nil {
		t.Fatal(err)
	}
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	expectCompletion(t, f, "")
}

func TestCompletionAfterDismissedHandover(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	f.message(t, domain.MessageInput{TaskID: f.task.ID, Content: "请接手修改", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("transfer"))
	var decision domain.Decision
	waitFor(t, func() bool {
		page, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 {
			return false
		}
		decision = page.Items[0]
		return decision.Kind == domain.HandoverDecision && decision.TaskID == f.task.ID
	})
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	expectCompletion(t, f, "")
	for i, option := range decision.Question.Options {
		if option.Effect == "dismiss" {
			_, err := f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, OptionIndex: &i}, key("keep"))
			if err != nil {
				t.Fatal(err)
			}
			expectCompletion(t, f, owner.identity.AttemptID)
			return
		}
	}
	t.Fatal("不能保留当前负责人")
}

func TestCompletionWaitsForMessageRoute(t *testing.T) {
	entered, resume, finish := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		if _, ok := ctx.Value(fixtureRouteKey{}).(fixtureRouteSpec); !ok {
			entered <- struct{}{}
			select {
			case <-resume:
			case <-ctx.Done():
				return routeproposal.Proposal{}, ctx.Err()
			}
		}
		return fixtureDiscussion(ctx, req)
	}), "")
	scope, task, _ := ordinaryChatWriteTask(t, f, libraryAPI(t, f))
	other, err := f.s.CreateTask(f.ctx, scope, domain.TaskInput{Title: "另一个子区", AssigneeMemberID: task.Assignment.MemberID}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case <-finish:
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := waitProviderRun(t, f, task.Assignment.MemberID, domain.RunRunning)
	msg := f.message(t, domain.MessageInput{TaskID: task.ID, Content: "这项工作的进展如何？"}, key("progress"))
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("未收到任务进度查询")
	}
	cross := f.message(t, domain.MessageInput{TaskID: task.ID, SubareaID: other.ID, Content: "仅讨论上次导出结果", RecipientMemberIDs: []domain.ID{task.Assignment.MemberID}}, key("cross"))
	close(finish)
	awaitWorkspaceMCPWriteState(t, f, run.ID, domain.RunSucceeded)
	current, err := f.s.Task(f.ctx, scope, task.ID)
	if err != nil || current.Status == domain.TaskCompleted {
		t.Fatalf("路由未结束时提前完成 %v", err)
	}
	close(resume)
	routeMessage(t, f, msg.Message.ID, domain.MessageRouteResolved)
	discussion := routeMessage(t, f, cross.Message.ID, domain.MessageRouteResolved)
	if discussion.SubareaID != other.ID || discussion.TaskID != task.ID || discussion.Route.WorkInputState != "" {
		t.Fatalf("跨区讨论变更了发言位置或触发了追加 %+v", discussion)
	}
	current, err = f.s.Task(f.ctx, scope, task.ID)
	if err != nil || current.Status != domain.TaskCompleted || current.CompletedAttemptID != run.Attempt.ID {
		t.Fatalf("普通进度讨论不应使任务停留在 %q，%v", current.Status, err)
	}
}

func TestCompletionRequiresWorktreeSeal(t *testing.T) {
	f := newAnswerWorkspace(t, false)
	owner := f.next(t)
	if owner.request.CWD == "" || owner.request.CWD == f.root {
		t.Fatal("未获得独立工作树")
	}
	if err := os.WriteFile(filepath.Join(owner.request.CWD, ".gitattributes"), []byte("*.bin filter=lfs\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(owner.request.CWD, "sample.bin"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	f.complete(t, owner)
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status == domain.TaskCompleted || task.ActiveAttemptID != owner.identity.AttemptID {
		t.Fatalf("缺少封存的工作树导致错误完成 %v", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		revision, err := r.WorktreeRevision(f.scope.ProjectID, owner.identity.AttemptID)
		if revision != "" {
			t.Fatal("不支持的文件未阻止封存")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCompletionRetiredOwnerWorktree(t *testing.T) {
	f := newAnswerWorkspace(t, false)
	first := f.next(t)
	member := domain.Member{ID: "replacement", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
		MemberInput: domain.MemberInput{TaskID: f.task.ID, Name: "临时成员", Role: "修改", ProviderID: "test", Lifecycle: domain.Temporary},
		JoinKind:    domain.CreatedJoin, CreatorID: f.owner.ID, OwnerID: domain.LocalUser, Status: domain.MemberActive, CreatedAt: time.Now().UTC()}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveMember(member) }); err != nil {
		t.Fatal(err)
	}
	grant, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: member.ID, Root: f.root, Scope: domain.ReadWrite}, key("replacement"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowWorkspaceChanges: true, AllowedWorkerIDs: []domain.ID{member.ID}}, key("permit replacement")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, f.owner.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	f.complete(t, first)
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("缺少交接 %v", err)
	}
	q := pending.Items[0]
	if _, err := f.s.AnswerDecision(f.ctx, q.ID, domain.AnswerInput{Version: q.Version, MemberID: member.ID}, key("handover")); err != nil {
		t.Fatal(err)
	}
	last := f.next(t)
	if last.identity.MemberID != member.ID || last.request.CWD == "" || last.request.CWD == f.root {
		t.Fatal("临时负责人未在独立工作树执行")
	}
	if err := os.WriteFile(filepath.Join(last.request.CWD, "handover.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	f.complete(t, last)
	reopenFixture(t, &f.fixture)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		retired, err := r.Member(f.scope, member.ID)
		if err != nil || retired.Status != domain.MemberLeft {
			t.Fatal("完成后临时成员仍在场")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	preview, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, last.identity.AttemptID, domain.WorktreeReviewQuery{})
	if err != nil || !preview.ApplyAllowed || len(preview.Files) != 1 || preview.Files[0].Path != "handover.txt" {
		t.Fatalf("自动退场不应阻止用户核对后合回 %v, %s", err, preview.ApplyReason)
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke")); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, last.identity.AttemptID, domain.WorktreeApplyInput{Revision: preview.Revision}, key("apply"))
	if !errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.Forbidden) {
		t.Fatalf("临时负责人退场后未重新核验授权 %v", err)
	}
	if f.git(t, "status", "--porcelain") != "" {
		t.Fatal("撤权后合回写入了原目录")
	}
}

func TestCompletionAfterReconciledWrite(t *testing.T) {
	for _, tc := range []struct {
		name       string
		state      domain.RunState
		writeError string
	}{
		{"failed", domain.RunFailedReconciled, ""},
		{"cancelled", domain.RunAbortedAfterCrash, ""},
		{"wrong_preimage", domain.RunFailedReconciled, "exchange_displaced_preimage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collaborationSetupWithWait(t, true, "", time.Minute)
			owner := f.next(t)
			id := owner.identity
			chat := teamChat(t, f, "请安排临时协作")
			helper := teamTool(t, f, chat, domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "helper"}, Role: "核对格式", TaskID: id.TaskID}, nil)
			close(chat.release)
			grants, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(grants.Items) != 1 {
				t.Fatalf("授权数量 %d，%v", len(grants.Items), err)
			}
			grant := grants.Items[0]
			const before, after, observed = "old", "new", "other"
			op := domain.WorkspaceOperation{ID: "lost", ProjectID: id.ProjectID, ChannelID: id.ChannelID, TaskID: id.TaskID,
				TaskRevision: f.task.Revision, AssignmentID: id.AssignmentID, AttemptID: id.AttemptID, TurnID: id.TurnID,
				MemberID: id.MemberID, ResourceKey: grant.ResourceKey, IdempotencyKey: "lost", Path: "note.txt", Kind: "replace",
				ExpectedHash: key(before).PayloadSHA256, AfterHash: key(after).PayloadSHA256, AfterSize: int64(len(after)),
				PreimageExists: true, PreimageHash: key(before).PayloadSHA256, PreimageSize: int64(len(before)),
				Outcome: domain.OperationUnknown, ErrorCode: tc.writeError, CreatedAt: time.Now().UTC()}
			if err := os.WriteFile(filepath.Join(grant.ResolvedRoot, op.Path), []byte(observed), 0600); err != nil {
				t.Fatal(err)
			}
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { _, err := tx.SaveOperation(op); return err }); err != nil {
				t.Fatal(err)
			}
			if tc.state == domain.RunAbortedAfterCrash {
				if _, err := f.s.CancelAttempt(f.ctx, id.ProjectID, id.AttemptID, key("cancel")); err != nil {
					t.Fatal(err)
				}
			}
			close(owner.release)
			awaitWorkspaceMCPWriteState(t, f.fixture, id.TurnID, domain.RunUnknown)
			f.p.inspect.Store(domain.ProcessAbsent)
			input := domain.ReconcileInput{Process: process, Mode: domain.ReconcileConfirmedWrite, Confirmations: []domain.ReconcileHash{{
				OperationID: op.ID, PreimageExists: true, PreimageHash: op.PreimageHash, ObservedExists: true, ObservedHash: op.AfterHash}}}
			if _, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, input, key("stale")); !errors.Is(err, domain.PreconditionRequired) || len(nodeBehaviorClaims(t, f.fixture, id.TurnID)) == 0 {
				t.Fatalf("过期文件证据未保留执行锁 %v", err)
			}
			expectCompletion(t, f, "")
			input.Confirmations[0].ObservedHash = key(observed).PayloadSHA256
			result, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, input, key("confirm"))
			if err != nil || result.AuditID == "" || result.Attempt.State != tc.state {
				t.Fatalf("对账状态 %s，%v", result.Attempt.State, err)
			}
			expectCompletion(t, f, "")
			current, err := f.s.Task(f.ctx, f.scope, id.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.writeError == "" {
				if current.Status != domain.TaskFailed || !current.Startable {
					t.Fatalf("已对账的失败无法重试，任务状态 %s", current.Status)
				}
			} else if current.Status != domain.TaskBlocked || current.Startable {
				t.Fatalf("错误换出前像未显示受阻，任务状态 %s", current.Status)
			}
			retry, err := f.s.StartAttempt(f.ctx, f.scope, id.TaskID, domain.AttemptInput{}, key("retry"))
			if err != nil {
				t.Fatal(err)
			}
			next := f.next(t)
			if next.identity.MemberID != id.MemberID || next.identity.AttemptID != retry.ID {
				t.Fatal("重试未交给原负责人")
			}
			close(next.release)
			awaitWorkspaceMCPWriteState(t, f.fixture, next.identity.TurnID, domain.RunSucceeded)
			want, status, code := retry.ID, domain.MemberLeft, "changed_confirmed"
			if tc.writeError != "" {
				want, status, code = "", domain.MemberActive, tc.writeError
			}
			expectCompletion(t, f, want)
			roster, err := f.s.MemberDirectory(f.ctx, f.scope, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			var got domain.MemberStatus
			for _, member := range roster.Items {
				if member.ID == helper.ID {
					got = member.Status
				}
			}
			if got != status {
				t.Fatalf("临时成员状态 %s，期望 %s", got, status)
			}
			run, err := f.s.AgentRun(f.ctx, id.TurnID)
			if err != nil || run.Reconciliation == nil || run.Reconciliation.AuditID != result.AuditID ||
				len(run.Operations) != 1 || run.Operations[0].Outcome != domain.OperationUnknown ||
				run.Operations[0].ErrorCode != code || run.Operations[0].FinishedAt == nil || run.Operations[0].ObservedHash != key(observed).PayloadSHA256 {
				t.Fatalf("对账写入缺失原始证据 %v", err)
			}
		})
	}
}
