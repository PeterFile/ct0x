package platform_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
)

type budgetedDiscussionRun struct {
	request domain.RunRequest
	id      domain.ExecutionIdentity
	finish  chan string
}

func discussionWithClock(run func(*testing.T)) func(*testing.T) {
	return func(t *testing.T) {
		synctest.Test(t, run)
	}
}

func budgetedDiscussionProvider(f fixture) <-chan budgetedDiscussionRun {
	ready := make(chan budgetedDiscussionRun, 10)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		run := budgetedDiscussionRun{request: req, id: id, finish: make(chan string, 1)}
		select {
		case ready <- run:
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
		select {
		case text := <-run.finish:
			finished := time.Now().UTC()
			return domain.ExecutionReceipt{
				State: domain.RunSucceeded, Text: text, Process: process, AcceptedAt: &at, FinishedAt: &finished,
			}, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
	}
	return ready
}

func takeBudgetedDiscussionRuns(t *testing.T, ready <-chan budgetedDiscussionRun, scope domain.Scope, members ...domain.Member) map[domain.ID]budgetedDiscussionRun {
	t.Helper()
	runs := make(map[domain.ID]budgetedDiscussionRun, len(members))
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for len(runs) < len(members) {
		select {
		case run := <-ready:
			if run.id.Scope != scope || run.id.TaskID != "" || !slices.ContainsFunc(members, func(member domain.Member) bool {
				return member.ID == run.id.MemberID
			}) {
				t.Fatalf("讨论执行归属不符，范围 %+v，成员 %s，任务 %s", run.id.Scope, run.id.MemberID, run.id.TaskID)
			}
			if _, exists := runs[run.id.MemberID]; exists {
				t.Fatalf("duplicate discussion run for %s", run.id.MemberID)
			}
			runs[run.id.MemberID] = run
		case <-timer.C:
			t.Fatalf("discussion started %d of %d expected runs", len(runs), len(members))
		}
	}
	return runs
}

func takeDispatchedDiscussionRuns(t *testing.T, f fixture, ready <-chan budgetedDiscussionRun, members ...domain.Member) map[domain.ID]budgetedDiscussionRun {
	t.Helper()
	sessions := make(map[string]domain.ID, len(members))
	for range members {
		request := nextRun(t, f.p)
		if request.SessionID == "" || request.ClaimToken == "" || sessions[request.ClaimToken] != "" {
			t.Fatal("讨论请求缺少会话或执行凭据，或同一执行被重复调度")
		}
		sessions[request.ClaimToken] = request.SessionID
	}
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, members...)
	for _, run := range runs {
		if session, ok := sessions[run.request.ClaimToken]; !ok || session != run.request.SessionID ||
			run.request.ClaimToken != run.id.ClaimToken || run.request.SessionID != run.id.SessionID {
			t.Fatal("讨论成员的执行身份与收到的请求不一致")
		}
		delete(sessions, run.request.ClaimToken)
	}
	return runs
}

func budgetedDiscussionChannel(t *testing.T, f fixture, limit int, recipients ...domain.ID) domain.Scope {
	t.Helper()
	scope := f.scope
	in := domain.PolicyInput{
		Enabled: true, MaxInviteHops: 2, DiscussionBudget: limit, AllowedWorkerIDs: recipients,
	}
	if _, err := f.s.SavePolicy(f.ctx, scope, in, key("discussion policy")); err != nil {
		t.Fatal(err)
	}
	return scope
}

func budgetedDiscussionPost(f fixture, id domain.ExecutionIdentity, operation, content string, targets ...domain.ID) (domain.MessageResult, error) {
	in := domain.ToolSendMessageInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: operation}, Content: content, RecipientMemberIDs: targets,
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return domain.MessageResult{}, err
	}
	out, err := f.s.CallMemberTool(f.ctx, id, domain.MemberCall{
		Name: domain.ToolSendMessage, Input: in, PayloadSHA256: fmt.Sprintf("%x", sha256.Sum256(raw)),
	})
	if err != nil {
		return domain.MessageResult{}, err
	}
	return out.(domain.MessageResult), nil
}

func mustBudgetedDiscussionPost(t *testing.T, f fixture, run budgetedDiscussionRun, operation, content string, targets ...domain.ID) domain.MessageResult {
	t.Helper()
	out, err := budgetedDiscussionPost(f, run.id, operation, content, targets...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func checkBudgetedDiscussionAudience(t *testing.T, out domain.MessageResult, audience ...domain.ID) {
	t.Helper()
	if out.Message.ID == "" || out.Task != nil || out.Decision != nil {
		t.Fatalf("discussion materialized work or lost the message: %+v", out)
	}
	got := make([]domain.ID, 0, len(out.Deliveries))
	for _, d := range out.Deliveries {
		if d.Scope != out.Message.Scope || d.MessageID != out.Message.ID {
			t.Fatalf("delivery is outside its message: %+v", d)
		}
		got = append(got, d.RecipientMemberID)
	}
	if out.Message.Route != nil {
		got = append(got[:0], out.Message.Route.RecipientMemberIDs...)
	}
	if len(got) != len(audience) {
		t.Fatalf("discussion recipients = %v, want %v", got, audience)
	}
	for _, member := range audience {
		if !slices.Contains(got, member) {
			t.Fatalf("discussion recipients = %v, missing %s", got, member)
		}
	}
}

func awaitDiscussionLedger(t *testing.T, f fixture, root domain.Message, expectedBudget int) {
	t.Helper()
	waitFor(t, func() bool {
		var d domain.Discussion
		if err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
			d, err = r.Discussion(root.Scope, root.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !d.Closed {
			return false
		}
		if d.TargetedWakes != expectedBudget {
			t.Fatalf("closed discussion consumed %d wakes, want %d", d.TargetedWakes, expectedBudget)
		}
		return true
	})
}

func awaitBudgetedDiscussionLedger(t *testing.T, f fixture, root domain.Message, expectedBudget int) {
	t.Helper()
	awaitDiscussionLedger(t, f, root, expectedBudget)
	tasks, err := f.s.Tasks(f.ctx, root.Scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatalf("discussion left tasks: %+v, %v", tasks, err)
	}

}

func TestBudgetedDiscussionFanoutUsesCausalBranchDepth(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "发起成员", domain.Permanent)
	b := f.member(t, "分支甲", domain.Permanent)
	c := f.member(t, "分支乙", domain.Permanent)
	d := f.member(t, "接力甲", domain.Permanent)
	e := f.member(t, "接力乙", domain.Permanent)
	tooDeep := f.member(t, "深度上限外的成员", domain.Permanent)
	scope := budgetedDiscussionChannel(t, f, 5)
	ready := budgetedDiscussionProvider(f)
	f.message(t, domain.MessageInput{
		Content: "请聊聊各方案的差异", RecipientMemberIDs: []domain.ID{a.ID},
	}, key("single member kickoff"))
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	rootRun := takeBudgetedDiscussionRuns(t, ready, scope, a)[a.ID]
	root := mustBudgetedDiscussionPost(t, f, rootRun, "fanout", "分别说说你们的思路", b.ID, c.ID, b.ID)
	checkBudgetedDiscussionAudience(t, root, b.ID, c.ID)
	replayed := mustBudgetedDiscussionPost(t, f, rootRun, "fanout", "分别说说你们的思路", b.ID, c.ID, b.ID)
	if !reflect.DeepEqual(replayed, root) {
		t.Fatalf("same-key fanout returned %+v, want %+v", replayed, root)
	}
	secondSpeech := mustBudgetedDiscussionPost(t, f, rootRun, "second speech", "发起成员补充一条观察", tooDeep.ID)
	checkBudgetedDiscussionAudience(t, secondSpeech)
	rootRun.finish <- ""

	branches := takeBudgetedDiscussionRuns(t, ready, scope, b, c)
	branchB := mustBudgetedDiscussionPost(t, f, branches[b.ID], "relay B", "我想听一下回退方案", d.ID)
	checkBudgetedDiscussionAudience(t, branchB, d.ID)
	branchC := mustBudgetedDiscussionPost(t, f, branches[c.ID], "relay C", "我想听一下部署顺序", e.ID)
	checkBudgetedDiscussionAudience(t, branchC, e.ID)
	branches[b.ID].finish <- "我补充一下回退背景"
	branches[c.ID].finish <- ""

	leaves := takeBudgetedDiscussionRuns(t, ready, scope, d, e)
	blocked := mustBudgetedDiscussionPost(t, f, leaves[d.ID], "third hop", "还想继续询问第三层成员", tooDeep.ID)
	checkBudgetedDiscussionAudience(t, blocked)
	leaves[d.ID].finish <- ""
	leaves[e.ID].finish <- "部署顺序已经核对"
	awaitBudgetedDiscussionLedger(t, f, root.Message, 4)

	page, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: root.Message.Content})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != root.Message.ID {
		t.Fatalf("fanout left duplicate visible speech: %+v, %v", page, err)
	}
}

func TestBudgetedDiscussionRepeatedBranchesAndBudgetContention(t *testing.T) {
	for _, test := range []struct {
		name        string
		deduplicate bool
		budget      int
	}{
		{name: "normalized repeat has remaining budget", deduplicate: true, budget: 4},
		{name: "two branches share the last wake", budget: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			b := f.member(t, "分支甲", domain.Permanent)
			c := f.member(t, "分支乙", domain.Permanent)
			d := f.member(t, "接力甲", domain.Permanent)
			e := f.member(t, "接力乙", domain.Permanent)
			scope := budgetedDiscussionChannel(t, f, test.budget)
			ready := budgetedDiscussionProvider(f)
			root := f.routedMessage(t, domain.MessageInput{
				Content: "讨论两个方案的差异", RecipientMemberIDs: []domain.ID{b.ID, c.ID},
			}, key("user fanout"), fixtureRouteSpec{})
			checkBudgetedDiscussionAudience(t, root, b.ID, c.ID)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}

			branches := takeBudgetedDiscussionRuns(t, ready, scope, b, c)
			winner := d
			if test.deduplicate {
				first := mustBudgetedDiscussionPost(t, f, branches[b.ID], "first relay", " 比较  TIMEOUT 参数 ", d.ID)
				checkBudgetedDiscussionAudience(t, first, d.ID)
				repeated := mustBudgetedDiscussionPost(t, f, branches[c.ID], "repeated relay", "比较 timeout 参数", d.ID)
				checkBudgetedDiscussionAudience(t, repeated)
			} else {
				type result struct {
					post domain.MessageResult
					err  error
				}
				results := make(chan result, 2)
				start := make(chan struct{})
				for _, route := range []struct {
					run    budgetedDiscussionRun
					target domain.Member
				}{{branches[b.ID], d}, {branches[c.ID], e}} {
					go func() {
						<-start
						text := "请补充 " + route.target.Name + " 的观察"
						post, err := budgetedDiscussionPost(f, route.run.id, route.target.Name, text, route.target.ID)
						results <- result{post, err}
					}()
				}
				close(start)
				var delivered []domain.Delivery
				for range 2 {
					result := <-results
					if result.err != nil || result.post.Message.ID == "" {
						t.Fatalf("competing reply = %+v, %v", result.post, result.err)
					}
					delivered = append(delivered, result.post.Deliveries...)
				}
				if len(delivered) != 1 {
					t.Fatalf("competing branches consumed %d of one available wake", len(delivered))
				}
				switch delivered[0].RecipientMemberID {
				case d.ID:
				case e.ID:
					winner = e
				default:
					t.Fatalf("unexpected recipient won the last wake: %s", delivered[0].RecipientMemberID)
				}
			}
			branches[b.ID].finish <- ""
			branches[c.ID].finish <- ""
			leaf := takeBudgetedDiscussionRuns(t, ready, scope, winner)[winner.ID]
			leaf.finish <- "我已完成复核"
			awaitBudgetedDiscussionLedger(t, f, root.Message, 3)
		})
	}
}

func TestBudgetedDiscussionExcludesOtherScopesAndRechecksQueuedWakes(t *testing.T) {
	f := newFixture(t)
	b := f.member(t, "稍后退出频道", domain.Permanent)
	c := f.member(t, "稍后失去讨论权限", domain.Permanent)
	excluded := f.member(t, "未列入讨论策略", domain.Permanent)
	otherChannel, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "外部频道"}, key("outside channel"))
	if err != nil {
		t.Fatal(err)
	}
	outside, err := f.s.SaveMember(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: otherChannel.ID}, "",
		domain.MemberInput{Name: "另一频道的成员", Role: "核查", ProviderID: "test", Lifecycle: domain.Permanent}, key("outside member"))
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "外部项目"}, key("outside project"))
	if err != nil {
		t.Fatal(err)
	}
	projectChannel, err := f.s.CreateChannel(f.ctx, otherProject.ID, domain.ChannelInput{Name: "外部项目群"}, key("outside project channel"))
	if err != nil {
		t.Fatal(err)
	}
	otherProjectMember, err := f.s.SaveMember(f.ctx, domain.Scope{ProjectID: otherProject.ID, ChannelID: projectChannel.ID}, "",
		domain.MemberInput{Name: "另一项目的成员", Role: "核查", ProviderID: "test", Lifecycle: domain.Permanent}, key("outside project member"))
	if err != nil {
		t.Fatal(err)
	}
	scope := budgetedDiscussionChannel(t, f, 3, b.ID, c.ID)
	for _, candidate := range []domain.Member{outside, otherProjectMember, excluded} {
		content := "拒绝向 " + candidate.Name + " 发起讨论"
		out := f.routedMessage(t, domain.MessageInput{
			Content: content, RecipientMemberIDs: []domain.ID{candidate.ID},
		}, key(content), fixtureRouteSpec{})
		if out.Message.Route == nil || out.Message.Route.Status != domain.MessageRouteUnavailable || len(out.Deliveries) != 0 {
			t.Fatalf("invalid recipient %s was reassigned or delivered: %+v", candidate.ID, out)
		}
		page, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: content})
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != out.Message.ID {
			t.Fatalf("unavailable route did not retain the visible original: %+v, %v", page, err)
		}
	}

	queued := f.routedMessage(t, domain.MessageInput{
		Content: "请两位核对差异", RecipientMemberIDs: []domain.ID{b.ID, c.ID},
	}, key("fanout before revocation"), fixtureRouteSpec{})
	checkBudgetedDiscussionAudience(t, queued, b.ID, c.ID)
	var oldWakes []domain.Wakeup
	if err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
		oldWakes, err = r.WakeupQueue(10, domain.Wakeup{})
		return err
	}); err != nil || len(oldWakes) != 2 {
		t.Fatalf("only the two admitted recipients may be queued: %+v, %v", oldWakes, err)
	}
	if _, err := f.s.LeaveMember(f.ctx, scope, b.ID, key("leave before claim")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{
		Enabled: true, MaxInviteHops: 2, DiscussionBudget: 3, AllowedWorkerIDs: []domain.ID{excluded.ID},
	}, key("revoke old fanout policy")); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{
		Content: "请说明目前的情况", RecipientMemberIDs: []domain.ID{excluded.ID},
	}, key("eligible next input"))
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runs := takeBudgetedDiscussionRuns(t, ready, scope, excluded)
	runs[excluded.ID].finish <- ""
	awaitBudgetedDiscussionLedger(t, f, queued.Message, 2)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		for _, old := range oldWakes {
			w, err := r.Wakeup(old.ID)
			if err != nil {
				return err
			}
			if w.State != domain.WakeupSuppressed {
				return fmt.Errorf("revoked wake %s reached %s", w.ID, w.State)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetedDiscussionCannotRedispatchResolvedMessage(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "接话成员甲", domain.Permanent)
	two := f.member(t, "接话成员乙", domain.Permanent)
	scope := budgetedDiscussionChannel(t, f, 3)
	root := f.routedMessage(t, domain.MessageInput{
		Content: "这个取舍有两个观点", RecipientMemberIDs: []domain.ID{one.ID, two.ID},
	}, key("resolved fanout"), fixtureRouteSpec{})
	checkBudgetedDiscussionAudience(t, root, one.ID, two.ID)
	if _, err := f.s.RerouteMessage(f.ctx, scope, root.Message.ID, domain.RerouteMessageInput{}, key("retry resolved route")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("rerouting the resolved message returned %v, want conflict", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		pending, err := r.WakeupQueue(10, domain.Wakeup{})
		if err != nil {
			return err
		}
		if len(pending) != 2 || pending[0].Scope != scope || pending[1].Scope != scope {
			t.Fatalf("unexpected wakeups after rejected reroute: %+v", pending)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultChannelRelayQuotesOriginalQuestion(t *testing.T) {
	for _, names := range [][2]string{{"Yangjian", "codex"}, {"北辰", "白鹭"}} {
		t.Run(names[0], discussionWithClock(func(t *testing.T) {
			f := newFixture(t)
			a := f.member(t, names[0], domain.Permanent)
			b := f.member(t, names[1], domain.Permanent)
			c := f.member(t, "观察员", domain.Permanent)
			setChatDefault(t, f, a.ID, "choose")
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			source := f.message(t, domain.MessageInput{Content: "征求一下其他队友的意见"}, key("request"))
			request := takeDispatchedDiscussionRuns(t, f, ready, a)[a.ID]
			invitation := mustBudgetedDiscussionPost(t, f, request, "relay", "请你本人回答", b.ID, b.ID)
			checkBudgetedDiscussionAudience(t, invitation, b.ID)
			if invitation.Message.ReplyToMessageID != source.Message.ID || !slices.Equal(invitation.Message.RecipientMemberIDs, []domain.ID{b.ID}) {
				t.Fatalf("邀请未绑定原话或收件人 %+v", invitation)
			}
			replay := mustBudgetedDiscussionPost(t, f, request, "relay", "请你本人回答", b.ID, b.ID)
			if !reflect.DeepEqual(invitation, replay) {
				t.Fatal("重试重复投递")
			}
			request.finish <- ""
			reply := takeDispatchedDiscussionRuns(t, f, ready, b)[b.ID]
			reply.finish <- "我是" + b.Name
			if run := waitProviderRun(t, f, b.ID, domain.RunSucceeded); run.ID != reply.id.TurnID {
				t.Fatal("引用回复没有对应到受邀成员的执行回执")
			}
			awaitBudgetedDiscussionLedger(t, f, invitation.Message, 1)
			history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
			if err != nil || len(history.Items) != 3 {
				t.Fatalf("消息数有误 %+v %v", history, err)
			}
			var answer domain.Message
			for _, m := range history.Items {
				if m.SenderID == b.ID {
					answer = m
				}
			}
			if answer.Content != "我是"+b.Name || answer.ReplyToMessageID != source.Message.ID || answer.QuoteExcerpt != source.Message.Content {
				t.Fatalf("回复未引用原问题 %+v", answer)
			}
			p, err := f.s.Policy(f.ctx, f.scope)
			if err != nil || p.ID != "" || p.Enabled || p.AllowPreparation {
				t.Fatalf("讨论修改了执行授权 %+v %v", p, err)
			}
			next := f.message(t, domain.MessageInput{Content: "请再补充", ReplyToMessageID: answer.ID, RecipientMemberIDs: []domain.ID{b.ID, b.ID}}, key("quote and mention"))
			got := routeMessage(t, f, next.Message.ID, domain.MessageRouteResolved)
			if !slices.Equal(got.Route.RecipientMemberIDs, []domain.ID{b.ID}) {
				t.Fatal(got.Route)
			}
			direct := takeDispatchedDiscussionRuns(t, f, ready, b)[b.ID]
			consult := mustBudgetedDiscussionPost(t, f, direct, "consult", "请帮我核实一下", c.ID)
			checkBudgetedDiscussionAudience(t, consult, c.ID)
			direct.finish <- ""
			member := takeDispatchedDiscussionRuns(t, f, ready, c)[c.ID]
			follow := mustBudgetedDiscussionPost(t, f, member, "second", "请说明范围", b.ID)
			checkBudgetedDiscussionAudience(t, follow, b.ID)
			member.finish <- ""
			final := takeDispatchedDiscussionRuns(t, f, ready, b)[b.ID]
			stopped := mustBudgetedDiscussionPost(t, f, final, "stop", "请帮我核实一下", c.ID)
			checkBudgetedDiscussionAudience(t, stopped)
			final.finish <- ""
			awaitBudgetedDiscussionLedger(t, f, consult.Message, 2)
		}))
	}
}

func TestDefaultChannelRelayRejectsUnavailableAndExcludedMembers(t *testing.T) {
	f := newFixture(t)
	actor := f.member(t, "接话人", domain.Permanent)
	target := f.member(t, "候选成员", domain.Permanent)
	offline, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "运行器不可用", ProviderID: "absent"}, key("offline"))
	if err != nil {
		t.Fatal(err)
	}
	setChatDefault(t, f, actor.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "请征求意见"}, key("request"))
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, actor)[actor.ID]
	reject := func(k string, m domain.Member) {
		t.Helper()
		_, err := budgetedDiscussionPost(f, run.id, k, "请本人回答", m.ID)
		var problem domain.Problem
		if !errors.Is(err, domain.Forbidden) || !errors.As(err, &problem) || problem.Message == "" {
			t.Fatalf("缺少拒绝原因 %v", err)
		}
	}
	reject("offline", offline)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{AllowedWorkerIDs: []domain.ID{actor.ID}}, key("restrict")); err != nil {
		t.Fatal(err)
	}
	reject("excluded", target)
	visible := mustBudgetedDiscussionPost(t, f, run, "visible", "联系未成功")
	checkBudgetedDiscussionAudience(t, visible)
	run.finish <- ""
	sent := f.message(t, domain.MessageInput{Content: "请补充", RecipientMemberIDs: []domain.ID{target.ID}}, key("do not redirect"))
	got := routeMessage(t, f, sent.Message.ID, domain.MessageRouteUnavailable)
	if len(got.Route.RecipientMemberIDs) != 0 {
		t.Fatalf("错误转投 %+v", got.Route)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 3 {
		t.Fatalf("拒绝邀请产生副作用 %+v %v", history, err)
	}
}

func TestDefaultChannelDoesNotRedirectQuotesAfterDeparture(t *testing.T) {
	f := newFixture(t)
	actor, other := f.member(t, "默认", domain.Permanent), f.member(t, "被引用成员", domain.Permanent)
	setChatDefault(t, f, actor.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "请回答", RecipientMemberIDs: []domain.ID{other.ID}}, key("request"))
	reply := takeBudgetedDiscussionRuns(t, ready, f.scope, other)[other.ID]
	speech := mustBudgetedDiscussionPost(t, f, reply, "speech", "这是我的观点")
	reply.finish <- ""
	if _, err := f.s.LeaveMember(f.ctx, f.scope, other.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	sent := f.message(t, domain.MessageInput{Content: "再具体说说", ReplyToMessageID: speech.Message.ID}, key("quote"))
	got := routeMessage(t, f, sent.Message.ID, domain.MessageRouteUnavailable)
	if len(got.Route.RecipientMemberIDs) != 0 || got.Route.Detail == "" || got.ReplyToMessageID != speech.Message.ID {
		t.Fatalf("失效引用错误 %+v", got)
	}
}
