package platform_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestHoldWorkStructuredMentionDeliversWithoutAdmittingWork(t *testing.T) {
	var selections atomic.Int32
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		selections.Add(1)
		return fixtureDiscussion(ctx, req)
	}), "")
	owner, other := f.member(t, "负责人", domain.Permanent), f.member(t, "旁听者", domain.Permanent)
	goal := f.message(t, domain.MessageInput{Content: "目标：校验导出表头", RecipientMemberIDs: []domain.ID{"unavailable-history-recipient"}}, key("hold goal")).Message
	content := "先不要执行。@旁听者 只是正文里的名字。"
	in := domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{owner.ID, owner.ID}}
	spec := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "错误建议开工"}
	held := f.routedMessage(t, in, key("held with mention"), spec)
	retry := f.routedMessage(t, in, key("held with mention"), spec)
	if len(held.Deliveries) != 1 || len(retry.Deliveries) != 1 {
		t.Fatalf("explicit and retried mention produced %d and %d deliveries, want one durable delivery", len(held.Deliveries), len(retry.Deliveries))
	}
	delivery := held.Deliveries[0]
	if held.Message.ID != retry.Message.ID || delivery.ID != retry.Deliveries[0].ID || delivery.MessageID != held.Message.ID || delivery.RecipientMemberID != owner.ID {
		t.Error("the stable recipient, message or delivery was lost on retry")
	}
	if held.Task != nil || held.Decision != nil || !held.Message.WorkHold {
		t.Error("a request to hold did not persist its restriction or opened work")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		persisted, err := r.Delivery(goal.Scope, delivery.ID)
		if err == nil && (persisted.State != domain.DeliveryQueued || persisted.AckedAt != nil || persisted.RecipientMemberID != owner.ID) {
			t.Error("the persisted delivery did not retain the selected member and queued state")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, content) {
		t.Error("the selected recipient did not receive the hold message")
	}
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, goal.Scope, owner.ID, domain.PageQuery{})
		return err == nil && len(runs.Items) == 1 && runs.Items[0].DeliveryID == delivery.ID && runs.Items[0].State == domain.RunSucceeded
	})
	runs, err := f.s.AgentRuns(f.ctx, goal.Scope, other.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Errorf("the member named in the body received %d runs, error=%v", len(runs.Items), err)
	}
	if got := selections.Load(); got != 0 {
		t.Errorf("structured mention used %d member selection calls, want zero", got)
	}
	tasks, err := f.s.Tasks(f.ctx, goal.Scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Errorf("hold persisted %d tasks, error=%v", len(tasks.Items), err)
	}
	decisions, err := f.s.PendingDecisions(f.ctx, goal.Scope, domain.PageQuery{})
	if err != nil || len(decisions.Items) != 0 {
		t.Errorf("hold persisted %d decisions, error=%v", len(decisions.Items), err)
	}
}

func TestHeldDiscussionRepliesDoNotAdmitInvestigation(t *testing.T) {
	for _, tc := range []struct {
		mode, hold   string
		pause        bool
		modelSpeaker bool
	}{
		{"member tool", "先不要执行。我们先讨论只有表头的现象。", true, false},
		{"provider receipt", "先不要执行。我们先讨论只有表头的现象。", true, false},
		{"discussion relay", "先不要执行。我们先讨论只有表头的现象。", true, false},
		{"member tool", "只讨论导出只有表头，先不要执行。", true, false},
		{"provider receipt", "请只讨论导出只有表头。", false, false},
		{"provider receipt", "先讨论导出只有表头的问题。", false, true},
		{"provider receipt", "只讨论旧故障记录：“先不要执行。”", false, true},
		{"provider receipt", "请修改文件，可以吗？", false, true},
		{"provider receipt", "要先等确认再修改文件吗？", false, true},
		{"discussion relay", "只讨论导出只有表头，先不要执行。", true, false},
		{"provider receipt", "请核对只有表头的描述，只引用群消息。", false, false},
		{"provider receipt", "大家讨论下为什么只有表头，先别执行。", true, true},
	} {
		t.Run(tc.mode+"/"+tc.hold, func(t *testing.T) {
			mode, hold := tc.mode, tc.hold
			f := newFixture(t)
			reporter, worker := f.member(t, "讨论成员", domain.Permanent), f.member(t, "调查负责人", domain.Permanent)
			responder := reporter
			if mode == "discussion relay" {
				responder = f.member(t, "受邀讨论成员", domain.Permanent)
			}
			background := f.message(t, domain.MessageInput{Content: "已有记录：导出表头", RecipientMemberIDs: []domain.ID{"unavailable-history-recipient"}}, key("hold history")).Message
			if _, err := f.s.SavePolicy(f.ctx, background.Scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, MaxInviteHops: 1, DiscussionBudget: 1}, key("discussion policy")); err != nil {
				t.Fatal(err)
			}
			const reply = "收到，先不调查‘只有表头’。"
			result := make(chan error, 1)
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return receipt, err
				}
				if id.Scope != background.Scope || id.TaskID != "" {
					return receipt, errors.New("unexpected actor on held discussion")
				}
				if mode == "discussion relay" && id.MemberID == reporter.ID {
					_, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("invite peer").PayloadSHA256,
						Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "invite peer"}, Content: "可以先交换已知情况吗？",
							RecipientMemberIDs: []domain.ID{responder.ID}}})
					if err != nil {
						result <- err
					}
					return receipt, err
				}
				if id.MemberID != responder.ID {
					return receipt, errors.New("unexpected respondent on held discussion")
				}
				if mode == "member tool" {
					_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("hold reply").PayloadSHA256,
						Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "hold reply"}, Content: reply}})
				} else {
					receipt.Text = reply
				}
				result <- err
				return receipt, err
			}
			in := domain.MessageInput{Content: hold, RecipientMemberIDs: []domain.ID{reporter.ID}}
			spec := fixtureRouteSpec{Intent: routeproposal.Discuss}
			if tc.modelSpeaker {
				if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
					t.Fatal(err)
				}
				in.RecipientMemberIDs = nil
				spec.Intent, spec.Goal = routeproposal.NewWork, "错误建议立即调查"
				spec.SpeakerNames = []string{reporter.Name}
			}
			held := f.routedMessage(t, in, key("hold with discussion"), spec)
			if held.Task != nil || held.Decision != nil || len(held.Deliveries) != 1 || held.Deliveries[0].RecipientMemberID != reporter.ID {
				t.Fatalf("hold did not deliver a discussion to the selected member: route=%+v, result=%+v", held.Message.Route, held)
			}
			if held.Message.WorkHold != tc.pause {
				t.Fatalf("current source hold = %t, want %t", held.Message.WorkHold, tc.pause)
			}
			if tc.modelSpeaker {
				reopenFixture(t, &f)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			if got := runInput(t, nextRun(t, f.p)); got != hold {
				t.Fatalf("selected reporter received %q, want the hold message", got)
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("reporter did not reply from its bound turn")
			}
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, background.Scope, reporter.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].DeliveryID == held.Deliveries[0].ID && runs.Items[0].State == domain.RunSucceeded
			})
			if mode == "discussion relay" {
				waitFor(t, func() bool {
					runs, err := f.s.AgentRuns(f.ctx, background.Scope, responder.ID, domain.PageQuery{})
					return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
				})
			}
			history, err := f.s.History(f.ctx, background.Scope, domain.HistoryQuery{Text: reply})
			if err != nil || len(history.Items) != 1 || history.Items[0].SenderID != responder.ID {
				t.Errorf("held discussion lost the reporter's reply: %v", err)
			}
			tasks, err := f.s.Tasks(f.ctx, background.Scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 0 {
				t.Errorf("reply to a hold admitted %d investigations: %v", len(tasks.Items), err)
			}
			runs, err := f.s.AgentRuns(f.ctx, background.Scope, worker.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 0 {
				t.Errorf("reply to a hold launched %d investigation runs: %v", len(runs.Items), err)
			}
		})
	}
}

func TestWorkHeldInQuotedSourceRequiresCurrentWorkDirective(t *testing.T) {
	f := newFixture(t)
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "导出讨论成员", ProviderID: "test",
		Tools: []domain.ToolName{domain.ToolCreateTask}}, key("discussion member with task tool"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true,
		AllowPreparation: true}, key("allow planned tasks")); err != nil {
		t.Fatal(err)
	}
	hold := f.routedMessage(t, domain.MessageInput{Content: "先不要执行，先记录导出只有表头的情况。",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("hold source"), fixtureRouteSpec{})
	spec := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "检查导出表头", SpeakerNames: []string{member.Name}}
	follow := f.routedMessage(t, domain.MessageInput{Content: "还有哪些导出样本需要核对。", ReplyToMessageID: hold.Message.ID},
		key("quote hold"), spec)
	if follow.Task != nil || follow.Decision != nil || len(follow.Deliveries) != 1 || follow.Deliveries[0].RecipientMemberID != member.ID {
		t.Fatalf("quoted hold did not stay in chat: %+v", follow)
	}
	blockedTool := make(chan error, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		if strings.Contains(req.Prompt, follow.Message.Content) && strings.Contains(req.Prompt, string(follow.Message.ID)) {
			identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err == nil {
				_, err = f.s.CallMemberTool(ctx, identity, domain.MemberCall{Name: domain.ToolCreateTask,
					PayloadSHA256: key("try held work").PayloadSHA256,
					Input: domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "try held work"}, SourceMessageID: follow.Message.ID,
						Title: spec.Goal}})
			}
			blockedTool <- err
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-blockedTool:
		if !errors.Is(err, domain.Forbidden) {
			t.Fatalf("MCP admission from quoted hold returned %v, want forbidden", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the quoted discussion did not reach the member")
	}
	start := f.routedMessage(t, domain.MessageInput{Content: "请开始执行导出表头检查。", ReplyToMessageID: follow.Message.ID},
		key("explicit new start"), spec)
	if start.Task == nil || start.Task.AssigneeMemberID != member.ID || start.Decision != nil {
		t.Fatalf("current authorized work could not proceed after quoting a hold: %+v", start)
	}
}

func TestDiscussionFirstRejectsTaskProposalInMentionedChat(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "配置负责人", domain.Permanent)
	api := libraryAPI(t, f)
	sent := f.routedMessage(t, domain.MessageInput{Content: "@配置负责人 我们先讨论配置修改方案", RecipientMemberIDs: []domain.ID{member.ID}}, key("discuss first"), fixtureRouteSpec{})
	run := startOfflineTask(t, f, "")
	if run.identity.MemberID != member.ID || !strings.Contains(run.request.Prompt, sent.Message.Content) {
		t.Fatal("指定成员没有收到讨论原话")
	}
	_, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolCreateTask, domain.ToolCreateTaskInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "premature-work"}, SourceMessageID: sent.Message.ID,
		Title: "修改配置",
	})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("讨论期间创建任务应被拒绝，得到 %v", err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatalf("讨论导致任务落库 %v, %v", tasks.Items, err)
	}
}

func TestPlanDiscussionNeedsCurrentStartBeforeWork(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "导出开发", domain.Permanent)
	reviewer := f.member(t, "队友", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true,
		AllowPreparation: true}, key("text policy")); err != nil {
		t.Fatal(err)
	}
	spec := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "整理导出说明", SpeakerNames: []string{owner.Name}}
	plan := f.routedMessage(t, domain.MessageInput{Content: "先讨论怎么整理导出说明。"}, key("plan"), spec)
	if plan.Task != nil || plan.Decision != nil || len(plan.Deliveries) != 1 {
		t.Fatalf("错误路由建议中断了讨论 %+v", plan)
	}
	spec.ObjectiveText = plan.Message.Content
	for _, text := range []string{"现在开工？", "开工日期还没定。", "“现在开工”是原话。", "还要考虑哪些风险？"} {
		got := f.routedMessage(t, domain.MessageInput{Content: text, ReplyToMessageID: plan.Message.ID}, key(text), spec)
		if got.Task != nil || got.Decision != nil || len(got.Deliveries) != 1 {
			t.Fatalf("引用中的讨论被提前执行 %q, %+v", text, got)
		}
	}
	start := f.routedMessage(t, domain.MessageInput{Content: "现在开工。", ReplyToMessageID: plan.Message.ID}, key("start"), spec)
	if start.Task == nil || start.Task.AssigneeMemberID != owner.ID || start.Decision != nil || !strings.Contains(start.Task.Description, plan.Message.Content) {
		t.Fatalf("已获授权的工作未带原始目标开工 %+v", start)
	}
	review := f.routedMessage(t, domain.MessageInput{Content: "@队友 请 Review 上面的方案", RecipientMemberIDs: []domain.ID{reviewer.ID}}, key("peer review"), spec)
	if review.Task != nil || review.Decision != nil || len(review.Deliveries) != 1 || review.Deliveries[0].RecipientMemberID != reviewer.ID {
		t.Fatalf("普通检查请求没有投递给指定队友 %+v", review)
	}
}

func TestWorkHoldKeepsQuotedFollowupsInChat(t *testing.T) {
	for _, location := range []string{"main", "subarea"} {
		t.Run(location, func(t *testing.T) {
			f := newFixture(t)
			owner := f.member(t, "李", domain.Permanent)
			admin := f.member(t, "陈", domain.Permanent)
			setChatDefault(t, f, admin.ID, "default")
			task := openSubarea(t, f, "导出日期", owner.ID)
			if _, err := f.s.SetTaskPause(f.ctx, f.scope, task.ID, true, key("pause")); err != nil {
				t.Fatal(err)
			}
			page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &task.ID})
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("找不到子区原话 %v", err)
			}
			in := domain.MessageInput{ReplyToMessageID: page.Items[0].ID}
			recipient := admin.ID
			if location == "subarea" {
				in.SubareaID, recipient = task.ID, owner.ID
			}
			send := func(text string) domain.Message {
				t.Helper()
				in.Content = text
				msg := f.routedMessage(t, in, key(text), fixtureRouteSpec{})
				if len(msg.Deliveries) != 1 || msg.Deliveries[0].RecipientMemberID != recipient {
					t.Fatalf("%q 未留在原处聊天", text)
				}
				return msg.Message
			}
			background := send("如果明天有时间，继续修改日期")
			held := []domain.Message{
				background, send("上次你继续修改导出字段的原因"), send("上次说继续修改日期，那只是示例"),
				send("只引用背景，不用开工"), send("先记待办，暂不开工"), send("只记待办，修改导出日期"),
				send("先别继续修改导出"), send("请勿继续修改导出"), send("不需要继续修改这个字段"),
				send("讨论一下，日期改成 UTC 的影响"),
			}
			in.ReplyToMessageID = background.ID
			update := send("日期统一采用 UTC")
			run := startOfflineTask(t, f, "")
			if strings.Contains(readTurn(t, run.request).Instructions, "Do not modify files or assign work this turn") {
				t.Fatal("同一批次中的背景信息或暂缓要求不应阻止另一条要求追加执行")
			}
			api := libraryAPI(t, f)
			appendMessage := func(msg domain.Message) error {
				if !strings.Contains(run.request.Prompt, string(msg.ID)) {
					t.Fatalf("本轮未收到 %q", msg.Content)
				}
				_, err := policyMCP[domain.Task](t, api, run.request.MCPToken, domain.ToolCoordinateTask, domain.ToolCoordinateTaskInput{
					ToolWrite: domain.ToolWrite{IdempotencyKey: string(msg.ID)}, Action: "append", TaskID: task.ID, SourceMessageID: msg.ID,
				})
				return err
			}
			for _, msg := range held {
				if err := appendMessage(msg); !errors.Is(err, domain.Forbidden) {
					t.Errorf("不应把 %q 追加为执行输入，得到 %v", msg.Content, err)
				}
			}
			if err := appendMessage(update); err != nil {
				t.Fatalf("同轮的真实补充未送达 %v", err)
			}
			inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
			if err != nil || len(inputs.Items) != 1 || inputs.Items[0].Content != update.Content || inputs.Items[0].WorkerMemberID != owner.ID {
				t.Fatalf("应只有一项发给负责人的补充，得到 %d 项 %v", len(inputs.Items), err)
			}
		})
	}
}
