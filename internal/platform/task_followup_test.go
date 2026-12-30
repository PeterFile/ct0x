package platform_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func checkTaskDelivery(t *testing.T, f fixture, message, member domain.ID, steer domain.SteerState) domain.ID {
	t.Helper()
	route := routeMessage(t, f, message, domain.MessageRouteResolved).Route
	if route.SteerState != steer {
		t.Fatalf("重新读取后插话状态改变 %+v", route)
	}
	for _, item := range route.DeliveryOutcomes {
		if item.RecipientMemberID == member {
			if item.Status != domain.DeliveryOutcomeDelivered || item.DeliveryID == "" || item.Reason != "" {
				t.Fatalf("成员已接收，投递回执仍不匹配 %+v", item)
			}
			return item.DeliveryID
		}
	}
	t.Fatalf("缺少成员 %s 的投递回执 %+v", member, route)
	return ""
}

func TestDelegateFollowupWaitsForHandback(t *testing.T) {
	for _, mode := range []string{"queue", "queue_project", "subarea", "peer", "unsupported", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			f := collaborationSetup(t, mode == "queue_project")
			owner := f.next(t)
			d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{
				DelegateMemberID: f.child.ID, Question: "核对报表字段",
			}, key("delegate"))
			if err != nil {
				t.Fatal(err)
			}
			child := f.next(t)
			original := child.request.TaskArtifacts
			if original == nil || original.WriteDir == "" || original.ReadDir == "" || owner.request.TaskArtifacts == nil {
				t.Fatal("原委派或负责人缺少产物目录")
			}
			if err := os.WriteFile(filepath.Join(original.WriteDir, "fields.md"), []byte("日期和金额"), 0600); err != nil {
				t.Fatal(err)
			}
			const note = "哪些字段需要保留？"
			var sent domain.MessageResult
			switch mode {
			case "queue", "queue_project":
				body := fmt.Sprintf(`{"content":%q,"queue_turn_id":%q}`, note, child.identity.TurnID)
				send := func() domain.MessageResult {
					return response[domain.MessageResult](t, f.request("POST", channelAPI(f.scope)+"/messages", body, "queue", ""), 201)
				}
				sent = send()
				if send().Message.ID != sent.Message.ID {
					t.Fatal("重试创建了重复的排队消息")
				}
			case "subarea":
				sent = f.message(t, domain.MessageInput{Content: note, SubareaID: f.task.ID, RecipientMemberIDs: []domain.ID{f.child.ID}}, key("subarea"))
			case "mixed":
				sent = f.message(t, domain.MessageInput{Content: note, SubareaID: f.task.ID, RecipientMemberIDs: []domain.ID{f.child.ID, f.coordinator.ID}}, key("mixed"))
			case "peer":
				sent, err = budgetedDiscussionPost(f.fixture, owner.identity, "from-owner", note, f.child.ID)
				if err != nil || len(sent.Deliveries) != 1 {
					t.Fatalf("未投递任务成员消息 %+v, %v", sent, err)
				}
			case "unsupported":
				sent = f.message(t, domain.MessageInput{Content: note, SteerTurnID: child.identity.TurnID, SubareaID: f.task.ID}, key("steer"))
			}
			if mode != "peer" {
				route := routeMessage(t, f.fixture, sent.Message.ID, domain.MessageRouteResolved).Route
				if !slices.ContainsFunc(route.DeliveryOutcomes, func(result domain.RecipientDeliveryOutcome) bool {
					return result.RecipientMemberID == f.child.ID && result.Status == domain.DeliveryOutcomeQueued
				}) {
					t.Fatalf("委派尚未结束，应返回排队回执 %+v", route)
				}
				if route.QueueState != "queued" || mode == "unsupported" && route.SteerState != domain.SteerStateRejected {
					t.Fatalf("排队回执不符 %+v", route)
				}
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				pending, err := r.PendingChatWakeups(f.scope, f.child.ID, 10)
				if mode == "peer" && (len(sent.DeliveryOutcomes) != 1 || sent.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeQueued) {
					t.Fatal("成员发送消息未收到准确排队回执")
				}
				if len(pending) != 0 {
					t.Errorf("委派期间出现无任务上下文的并行聊天 %+v", pending)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"保留日期和金额"}`, f.task.ID, d.ID)
			toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
			close(child.release)
			follow := f.next(t)
			if mode == "mixed" && follow.identity.MemberID == f.coordinator.ID {
				close(follow.release)
				follow = f.next(t)
			}
			if follow.identity.TaskID != f.task.ID || follow.identity.AttemptID != "" || follow.identity.MemberID != f.child.ID ||
				!follow.request.SingleUse || !strings.Contains(follow.request.Prompt, note) ||
				!strings.Contains(follow.request.Prompt, d.Question) || !strings.Contains(follow.request.Prompt, "保留日期和金额") {
				t.Fatalf("续答未继承原始委派和交回内容，任务 %q，成员 %q", follow.identity.TaskID, follow.identity.MemberID)
			}
			boundary := follow.request.Boundary
			if boundary == nil || follow.request.CWD == child.request.CWD || !slices.Contains(boundary.ReadOnlyRoots, child.request.CWD) || slices.Contains(boundary.WritableRoots, child.request.CWD) {
				t.Fatal("续答没有保留原工作区的只读权限")
			}
			artifacts := follow.request.TaskArtifacts
			if follow.identity.AssignmentID != d.AssignmentID || artifacts == nil || artifacts.ReadDir != original.ReadDir || artifacts.WriteDir != "" ||
				!slices.Contains(boundary.ReadOnlyRoots, original.ReadDir) || slices.Contains(boundary.WritableRoots, original.ReadDir) ||
				slices.Contains(boundary.WritableRoots, original.WriteDir) || slices.Contains(boundary.WritableRoots, owner.request.TaskArtifacts.WriteDir) {
				t.Fatal("续答应沿用原分工，只读访问任务产物")
			}
			if !strings.Contains(follow.request.Prompt, filepath.Base(original.WriteDir)+"/fields.md") || strings.Contains(follow.request.Prompt, "write_dir") {
				t.Fatal("续答上下文缺少原委派产物或误授写入目录")
			}
			tools, err := f.s.ListMemberTools(f.ctx, follow.identity)
			if err != nil || !slices.Contains(tools, domain.ToolReadHistory) || slices.Contains(tools, domain.ToolHandbackWork) || slices.Contains(tools, domain.ToolDelegateWork) {
				t.Fatalf("续答权限不符 %v, %v", tools, err)
			}
			var steer domain.SteerState
			if mode == "unsupported" {
				steer = domain.SteerStateRejected
			}
			var accepted domain.ID
			if mode != "peer" {
				accepted = checkTaskDelivery(t, f.fixture, sent.Message.ID, f.child.ID, steer)
				if mode == "mixed" {
					other := checkTaskDelivery(t, f.fixture, sent.Message.ID, f.coordinator.ID, "")
					if accepted == other {
						t.Fatal("两名收件人共用了同一投递")
					}
				}
			}
			close(follow.release)
			f.waitForSettled(t, follow.identity.TurnID)
			if mode != "peer" && checkTaskDelivery(t, f.fixture, sent.Message.ID, f.child.ID, steer) != accepted {
				t.Fatal("执行结束后投递身份改变")
			}
			runs, err := f.s.AgentRuns(f.ctx, f.scope, f.child.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 2 {
				t.Fatalf("消息未恰好消费一次 %d %v", len(runs.Items), err)
			}
			close(owner.release)
		})
	}
}

func TestTaskRunTargetsIncludeDelegates(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	f.requestDelegation(t)
	child := f.next(t)
	type target struct {
		TurnID    domain.ID `json:"turn_id"`
		TaskID    domain.ID `json:"task_id"`
		MemberID  domain.ID `json:"member_id"`
		Delegated bool      `json:"delegated"`
		Steerable bool      `json:"steerable"`
	}
	path := fmt.Sprintf("/api/v1/me/run-targets?project_id=%s&channel_id=%s", f.scope.ProjectID, f.scope.ChannelID)
	page := response[domain.Page[target]](t, f.request("GET", path, "", "", ""), 200)
	if len(page.Items) != 2 || !slices.Contains(page.Items, target{TurnID: child.identity.TurnID, TaskID: f.task.ID, MemberID: f.child.ID, Delegated: true}) {
		t.Fatalf("活跃委派缺少准确运行目标 %+v", page.Items)
	}
	frames := f.s.Events().(domain.LiveActivityBus).LiveActivityFrames(f.scope, nil)
	if !slices.ContainsFunc(frames, func(frame domain.LiveActivityFrame) bool {
		return frame.TurnID == child.identity.TurnID && frame.Delegated && !frame.Closed
	}) {
		t.Fatal("活跃委派未标识为委派")
	}
	for _, input := range []domain.MessageInput{
		{Content: "错误的收件人", QueueTurnID: child.identity.TurnID, RecipientMemberIDs: []domain.ID{owner.identity.MemberID}},
		{Content: "同时指定两种投递", QueueTurnID: child.identity.TurnID, SteerTurnID: child.identity.TurnID},
		{Content: "错误的子区", SteerTurnID: child.identity.TurnID, SubareaID: "other"},
	} {
		if _, err := f.s.SendMessage(f.ctx, f.scope, input, key(input.Content)); err == nil {
			t.Fatalf("接受了错误绑定 %s", input.Content)
		}
	}
	close(child.release)
	close(owner.release)
}

func TestDelegateFollowupOwnerInput(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	input := domain.MessageInput{Content: "导出时追加日期", QueueTurnID: owner.identity.TurnID, SubareaID: f.task.ID}
	sent := f.message(t, input, key("queued-input"))
	route := routeMessage(t, f.fixture, sent.Message.ID, domain.MessageRouteResolved).Route
	if route.WorkInputState != "queued" || route.QueueState != "queued" {
		t.Fatalf("没有排队原工作输入 %+v", route)
	}
	close(owner.release)
	next := f.next(t)
	if next.identity.TaskID != f.task.ID || next.identity.MemberID != owner.identity.MemberID || !strings.Contains(next.request.Prompt, input.Content) {
		t.Fatal("负责人续答不在原任务中")
	}
	checkTaskDelivery(t, f.fixture, sent.Message.ID, owner.identity.MemberID, "")
	close(next.release)
}

func TestDelegateQueueRestartsWithoutReplay(t *testing.T) {
	f := collaborationSetup(t, false)
	f.child = f.joinReferenceBot(t, f.documentBot(t, "日期校对员"))
	owner := f.next(t)
	f.requestDelegation(t)
	child := f.next(t)
	delegations, err := f.s.Delegations(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(delegations.Items) != 1 {
		t.Fatalf("委派记录不符 %v", err)
	}
	input := domain.MessageInput{QueueTurnID: child.identity.TurnID, Content: "请解释日期保留规则"}
	results := make(chan domain.MessageResult, 2)
	failures := make(chan error, 2)
	for range 2 {
		go func() {
			sent, err := f.s.SendMessage(f.ctx, f.scope, input, key("send-once"))
			results <- sent
			failures <- err
		}()
	}
	one, two := <-results, <-results
	if err, other := <-failures, <-failures; err != nil || other != nil || one.Message.ID == "" || one.Message.ID != two.Message.ID {
		t.Fatalf("并发投递没有复用同一条消息 %v %v", err, other)
	}
	args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"保留日期"}`, f.task.ID, delegations.Items[0].ID)
	toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
	reopenFixture(t, &f.fixture)
	ready := budgetedDiscussionProvider(f.fixture)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	again := f.message(t, input, key("send-once"))
	if again.Message.ID != one.Message.ID {
		t.Fatal("重启后重复保存了排队消息")
	}
	var follow domain.ID
	for follow == "" {
		select {
		case run := <-ready:
			if run.id.MemberID == owner.identity.MemberID {
				run.finish <- "已汇总"
				continue
			}
			if run.id.TaskID != f.task.ID || run.id.MemberID != f.child.ID || !strings.Contains(run.request.Prompt, input.Content) || !strings.Contains(run.request.Prompt, "保留日期") {
				t.Fatalf("重启后误执行了其他工作 %s", run.id.TurnID)
			}
			follow = run.id.TurnID
			run.finish <- "按月份保留日期"
		case <-time.After(4 * time.Second):
			t.Fatal("未恢复排队的任务续答")
		}
	}
	f.waitForSettled(t, follow)
	if len(one.Deliveries) != 1 || checkTaskDelivery(t, f.fixture, one.Message.ID, f.child.ID, "") != one.Deliveries[0].ID {
		t.Fatal("重启后的投递回执未关联最初的消息")
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	replies := 0
	for _, m := range history.Items {
		if m.ReplyToMessageID == one.Message.ID && m.SenderID == f.child.ID {
			if m.Content != "按月份保留日期" || m.SubareaID != "" || m.TaskID != f.task.ID {
				t.Fatal("续答没有回到原始消息位置")
			}
			log, err := f.s.BotWorkLog(f.ctx, f.child.BotID, domain.BotWorkQuery{})
			want := domain.BranchSource{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, MessageID: m.ID}
			if err != nil || !slices.ContainsFunc(log.Items, func(item domain.BotWorkEntry) bool {
				return item.ID == follow && item.Source == want
			}) {
				t.Fatalf("排队委派的工作日志应定位到主频道的公开续答，得到 %+v %v", log, err)
			}
			replies++
		}
	}
	if replies != 1 {
		t.Fatalf("原消息收到 %d 条答复", replies)
	}
}

type delayedTaskSteer struct {
	*steerFixtureProvider
	reply chan domain.SteerReceipt
}

func (p *delayedTaskSteer) Steer(ctx context.Context, request domain.SteerRequest) domain.SteerReceipt {
	p.inbox <- request
	select {
	case result := <-p.reply:
		return result
	case <-ctx.Done():
		return domain.SteerReceipt{Outcome: domain.SteerUnknown}
	}
}

func TestDelegateSteerRace(t *testing.T) {
	for _, tc := range []struct {
		outcome domain.SteerOutcome
		state   domain.SteerState
	}{
		{domain.SteerAccepted, domain.SteerStateAccepted},
		{domain.SteerRejected, domain.SteerStateRejected},
		{domain.SteerUnknown, domain.SteerStateUnknown},
	} {
		t.Run(string(tc.outcome), func(t *testing.T) {
			f := newFixture(t)
			driver := &delayedTaskSteer{steerFixtureProvider: &steerFixtureProvider{testProvider: f.p, inbox: make(chan domain.SteerRequest, 2)}, reply: make(chan domain.SteerReceipt, 1)}
			s, err := platform.New(f.serviceConfig, f.db, driver)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			f.s = s
			owner := f.member(t, "研发负责人", domain.Permanent)
			child := f.member(t, "规划", domain.Permanent)
			if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, CoordinatorMemberID: owner.ID, DiscussionBudget: 4}, key("policy")); err != nil {
				t.Fatal(err)
			}
			ready := budgetedDiscussionProvider(f)
			next := func() budgetedDiscussionRun {
				t.Helper()
				select {
				case r := <-ready:
					return r
				case <-time.After(4 * time.Second):
					t.Fatal("预期的任务未启动")
					return budgetedDiscussionRun{}
				}
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "处理工作区导出", AssigneeMemberID: owner.ID}, key("task"))
			if err != nil {
				t.Fatal(err)
			}
			parent := next()
			if _, err := f.s.DelegateWork(f.ctx, f.scope, task.ID, domain.DelegationInput{DelegateMemberID: child.ID, Question: "设计导出格式"}, key("delegate")); err != nil {
				t.Fatal(err)
			}
			current := next()
			driver.active.Store(&current.request)
			targets, err := s.RunTargets(f.ctx, f.scope)
			if err != nil || !slices.ContainsFunc(targets.Items, func(target domain.RunTarget) bool {
				return target.TurnID == current.id.TurnID && target.Steerable && target.Delegated
			}) {
				t.Fatalf("委派没有显示原生插话目标 %+v, %v", targets, err)
			}
			input := domain.MessageInput{Content: "加上标题列", SteerTurnID: current.id.TurnID, SubareaID: task.ID}
			sent := f.message(t, input, key("steer"))
			if repeated := f.message(t, input, key("steer")); repeated.Message.ID != sent.Message.ID {
				t.Fatal("重复创建插话")
			}
			select {
			case req := <-driver.inbox:
				if req.SessionID != current.id.TurnID || req.MessageID != sent.Message.ID || req.ClaimToken != current.request.ClaimToken || req.Target != fixtureSteerTarget || req.Text != input.Content {
					t.Fatal("原生插话绑定了错误的委派会话")
				}
			case <-time.After(4 * time.Second):
				t.Fatal("插话未到达原委派")
			}
			if tc.outcome == domain.SteerRejected {
				driver.active.Store(nil)
				current.finish <- "已结束"
				awaitWorkspaceMCPWriteState(t, f, current.id.TurnID, domain.RunSucceeded)
			}
			driver.reply <- domain.SteerReceipt{Outcome: tc.outcome, NativeTurnID: fixtureSteerTarget.NativeTurnID}
			var route *domain.MessageRouteReceipt
			waitFor(t, func() bool {
				page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: sent.Message.ID})
				if err != nil || len(page.Items) != 1 {
					return false
				}
				route = page.Items[0].Route
				return route != nil && route.SteerState == tc.state
			})
			if tc.outcome == domain.SteerAccepted && (len(route.DeliveryOutcomes) != 1 || route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeSteered || route.DeliveryOutcomes[0].RecipientMemberID != child.ID) {
				t.Fatalf("原生插话没有投影为当前成员的已接收回执 %+v", route)
			}
			if tc.outcome == domain.SteerRejected {
				resumed := next()
				if resumed.id.MemberID != child.ID || resumed.id.TaskID != task.ID || !strings.Contains(resumed.request.Prompt, input.Content) {
					t.Fatal("明确拒绝没有按原委派继续答复")
				}
				resumed.finish <- "补充说明"
			} else {
				if route.QueueState != "" {
					t.Fatalf("插话不应同时入队 %+v", route)
				}
				current.finish <- "已答复"
				awaitWorkspaceMCPWriteState(t, f, current.id.TurnID, domain.RunSucceeded)
			}
			select {
			case <-driver.inbox:
				t.Fatal("重复发送插话")
			default:
			}
			parent.finish <- "完成"
		})
	}
}

func TestDelegateQueueUncertainAndFailedRuns(t *testing.T) {
	for _, tc := range []struct {
		state domain.RunState
		queue string
	}{
		{domain.RunFailed, "suppressed"},
		{domain.RunUnknown, "awaiting_reconciliation"},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			f.requestDelegation(t)
			child := f.next(t)
			in := domain.MessageInput{Content: "请说明验收步骤", QueueTurnID: child.identity.TurnID}
			sent := f.message(t, in, key("before"))
			child.outcome <- tc.state
			waitFor(t, func() bool {
				page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: sent.Message.ID})
				if err != nil || len(page.Items) != 1 || page.Items[0].Route == nil || page.Items[0].Route.QueueState != tc.queue {
					return false
				}
				want := domain.DeliveryOutcomeQueued
				if tc.state == domain.RunFailed {
					want = domain.DeliveryOutcomeSuppressed
				}
				outcomes := page.Items[0].Route.DeliveryOutcomes
				if len(outcomes) != 1 || outcomes[0].RecipientMemberID != f.child.ID || outcomes[0].Status != want {
					t.Fatalf("异常后的收件结果不符 %+v", outcomes)
				}
				return true
			})
			if _, err := f.s.SendMessage(f.ctx, f.scope, in, key("after")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("未拒绝已中断目标，实际 %v", err)
			}
			runs, err := f.s.AgentRuns(f.ctx, f.scope, f.child.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 1 || runs.Items[0].State != tc.state {
				t.Fatalf("异常后错误启动了续答 %d %v", len(runs.Items), err)
			}
			close(owner.release)
		})
	}
}

func TestOwnerSteerFallbackByteLimit(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	const boundary = 8192
	text := strings.Repeat("a", boundary-len("中文🏄")) + "中文🏄"
	tooLong := text + "x"
	body := fmt.Sprintf(`{"content":%q,"steer_turn_id":%q}`, tooLong, owner.identity.TurnID)
	problem := response[struct {
		Error domain.Problem `json:"error"`
	}](t, f.request("POST", channelAPI(f.scope)+"/messages", body, "too-long", ""), 400).Error
	if problem.Code != domain.Invalid || !strings.Contains(problem.Message, "content") || !strings.Contains(problem.Message, "8193") || !strings.Contains(problem.Message, "8192") || !strings.Contains(problem.Message, "UTF-8") {
		t.Fatalf("未指出负责人插话的实际长度与上限 %+v", problem)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || slices.ContainsFunc(history.Items, func(m domain.Message) bool { return m.Content == tooLong }) {
		t.Fatalf("超限插话不应进入消息记录 %v", err)
	}
	sent := f.message(t, domain.MessageInput{Content: text, SteerTurnID: owner.identity.TurnID}, key("at-limit"))
	route := routeMessage(t, f.fixture, sent.Message.ID, domain.MessageRouteResolved).Route
	if route.SteerState != domain.SteerStateRejected || route.QueueState != "queued" || len(route.DeliveryOutcomes) != 1 || route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeQueued {
		t.Fatalf("不支持插话时未将边界长度的输入转入队列 %+v", route)
	}
	close(owner.release)
	follow := f.next(t)
	if follow.identity.MemberID != owner.identity.MemberID || follow.identity.TaskID != f.task.ID || !strings.Contains(follow.request.Prompt, text) {
		t.Fatal("负责人没有收到完整的边界输入")
	}
	checkTaskDelivery(t, f.fixture, sent.Message.ID, owner.identity.MemberID, domain.SteerStateRejected)
	close(follow.release)
}

func TestOwnerSteerRejectedDuringCompletion(t *testing.T) {
	f := newFixture(t)
	driver := &delayedTaskSteer{steerFixtureProvider: &steerFixtureProvider{testProvider: f.p, inbox: make(chan domain.SteerRequest, 2)}, reply: make(chan domain.SteerReceipt, 1)}
	s, err := platform.New(f.serviceConfig, f.db, driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f.s = s
	owner := f.member(t, "导出负责人", domain.Permanent)
	ready := budgetedDiscussionProvider(f)
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "导出验收", AssigneeMemberID: owner.ID}, key("task"))
	if err != nil {
		t.Fatal(err)
	}
	next := func() budgetedDiscussionRun {
		t.Helper()
		select {
		case r := <-ready:
			return r
		case <-time.After(4 * time.Second):
			t.Fatal("负责人未收到输入")
			return budgetedDiscussionRun{}
		}
	}
	current := next()
	driver.active.Store(&current.request)
	input := domain.MessageInput{SteerTurnID: current.id.TurnID, Content: strings.Repeat("🏄", 2048)}
	sent := f.message(t, input, key("late"))
	select {
	case request := <-driver.inbox:
		if request.MessageID != sent.Message.ID || request.Text != input.Content {
			t.Fatal("插话内容与原始输入不符")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("未将边界输入送给原运行")
	}
	driver.active.Store(nil)
	current.finish <- "已经导出"
	awaitWorkspaceMCPWriteState(t, f, current.id.TurnID, domain.RunSucceeded)
	driver.reply <- domain.SteerReceipt{Outcome: domain.SteerRejected}
	follow := next()
	if follow.id.TaskID != task.ID || follow.id.MemberID != owner.ID || !strings.Contains(follow.request.Prompt, input.Content) {
		t.Fatal("原运行结束后未按原任务续答")
	}
	checkTaskDelivery(t, f, sent.Message.ID, owner.ID, domain.SteerStateRejected)
	follow.finish <- "已处理新增要求"
}
