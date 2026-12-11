package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type queuedInput struct {
	member       domain.ID
	text, reason string
	at           time.Time
}

func persistQueuedInputs(t *testing.T, f fixture, scope domain.Scope, inputs []queuedInput) {
	t.Helper()
	if slices.ContainsFunc(inputs, func(in queuedInput) bool {
		return in.reason == "discussion_invitation" || in.reason == "discussion_reply"
	}) {
		_, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true, DiscussionBudget: 4, MaxInviteHops: 2}, key("scheduler discussion policy"))
		if err != nil {
			t.Fatal(err)
		}
	}
	err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, in := range inputs {
			msgID, deliveryID, wakeupID := domain.ID("message:"+in.text), domain.ID("delivery:"+in.text), domain.ID("wakeup:"+in.text)
			if _, err := tx.InsertMessage(domain.Message{ID: msgID, Scope: scope, Content: in.text, SenderID: domain.LocalUser,
				SourceKind: domain.SourceUser, CreatedAt: in.at}); err != nil {
				return err
			}
			if err := tx.InsertDelivery(domain.Delivery{ID: deliveryID, Scope: scope, MessageID: msgID, RecipientMemberID: in.member,
				State: domain.DeliveryQueued, CreatedAt: in.at}); err != nil {
				return err
			}
			if err := tx.SaveWakeup(domain.Wakeup{ID: wakeupID, Scope: scope, DeliveryID: deliveryID, MemberID: in.member,
				Reason: in.reason, State: domain.WakeupPending, CreatedAt: in.at, UpdatedAt: in.at}); err != nil {
				return err
			}
			if in.reason == "discussion_invitation" || in.reason == "discussion_reply" {
				discussion := domain.Discussion{Scope: scope, OriginMessageID: msgID, RootInviterID: in.member,
					MaxInviteHops: 2, MaxTargetedWakes: 4, CreatedAt: in.at}
				if err := tx.InsertDiscussion(discussion); err != nil {
					return err
				}
				event := domain.DiscussionEvent{Scope: scope, OriginMessageID: msgID, MessageID: msgID, SourceMessageID: msgID,
					Kind: domain.DiscussionInvite, ActorID: domain.LocalUser, RecipientID: in.member, DeliveryID: deliveryID, CreatedAt: in.at}
				if err := tx.InsertDiscussionEvent(event); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func runInput(t *testing.T, req domain.RunRequest) string {
	t.Helper()
	var prompt struct {
		Pending []domain.Message `json:"pending"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil || len(prompt.Pending) != 1 {
		t.Fatalf("provider consumed %d inputs, decode error=%v", len(prompt.Pending), err)
	}
	return prompt.Pending[0].Content
}

func TestSchedulerPrioritizesHumanAndBlockerRepliesWithBoundedAging(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "调度测试成员", domain.Permanent)
	scope := f.scope
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	persistQueuedInputs(t, f, scope, []queuedInput{
		{worker.ID, "等待已久的后台工作", "background_dispatch", at.Add(-time.Minute)},
		{worker.ID, "刚排队的后台工作", "background_dispatch", at},
		{worker.ID, "用户补充", "message", at.Add(time.Second)},
		{worker.ID, "用户回答阻塞问题", "decision_answer", at.Add(2 * time.Second)},
		{worker.ID, "成员回报阻塞问题", "discussion_reply", at.Add(3 * time.Second)},
		{worker.ID, "稍后到达的用户补充", "message", at.Add(20 * time.Second)},
	})
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"等待已久的后台工作", "用户补充", "用户回答阻塞问题", "成员回报阻塞问题", "刚排队的后台工作", "稍后到达的用户补充"}
	for i, item := range want {
		if got := runInput(t, nextRun(t, f.p)); got != item {
			t.Errorf("run %d got %q, want %q", i+1, got, item)
		}
	}
}

type wakeupPageGate struct {
	domain.Store
	reached, resume chan struct{}
}

func (g wakeupPageGate) View(ctx context.Context, read func(domain.Reader) error) error {
	return g.Store.View(ctx, func(r domain.Reader) error {
		return read(gatedWakeupReader{Reader: r, ctx: ctx, gate: g})
	})
}

type gatedWakeupReader struct {
	domain.Reader
	ctx  context.Context
	gate wakeupPageGate
}

func (r gatedWakeupReader) WakeupQueue(n int, after domain.Wakeup, providers ...domain.WakeupProvider) ([]domain.Wakeup, error) {
	if after.ID != "" {
		select {
		case r.gate.reached <- struct{}{}:
		case <-r.gate.resume:
		case <-r.ctx.Done():
			return nil, r.ctx.Err()
		}
		select {
		case <-r.gate.resume:
		case <-r.ctx.Done():
			return nil, r.ctx.Err()
		}
	}
	return r.Reader.WakeupQueue(n, after, providers...)
}

func TestSchedulerKeepsPriorityWhenTurnFinishesBetweenPages(t *testing.T) {
	const (
		first       = "等候已久的后台输入"
		preferred   = "用户解除阻塞"
		background  = "新到的后台输入"
		independent = "另一个频道的输入"
		pageSize    = 100
	)
	f := newFixture(t)
	worker := f.member(t, "频道调度成员", domain.Permanent)
	scope := f.scope
	other := runtimeFixtureChannel(t, f, "独立工作")
	otherWorker := runtimeFixtureMember(t, f, other, worker)
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	inputs := []queuedInput{
		{worker.ID, first, "background_dispatch", at.Add(-time.Minute)},
		{worker.ID, preferred, "decision_answer", at.Add(time.Second)},
		{worker.ID, background, "background_dispatch", at.Add(4 * time.Second)},
	}
	for i := range pageSize - 3 {
		inputs = append(inputs, queuedInput{worker.ID, fmt.Sprintf("待处理的后台输入 %02d", i), "background_dispatch", at.Add(3*time.Second + time.Duration(i)*time.Millisecond)})
	}
	persistQueuedInputs(t, f, scope, inputs)
	persistQueuedInputs(t, f, other, []queuedInput{{otherWorker.ID, independent, "message", at.Add(2 * time.Second)}})

	gate := wakeupPageGate{Store: f.db, reached: make(chan struct{}), resume: make(chan struct{})}
	s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: t.TempDir(), MaxActive: 3}, gate, f.p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	finish := make(chan struct{})
	var finishClaim string
	f.p.run = func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		select {
		case <-finish:
			if req.ClaimToken == finishClaim {
				at := time.Now().UTC()
				return domain.ExecutionReceipt{State: domain.RunSucceeded, NativeSessionID: "native", AcceptedAt: &at, FinishedAt: &at}, nil
			}
		case <-ctx.Done():
		}
		<-ctx.Done()
		return domain.ExecutionReceipt{State: domain.RunNotStarted}, ctx.Err()
	}
	watch, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	events, err := s.Events().Subscribe(watch, scope, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	firstRun, otherRun := nextRun(t, f.p), nextRun(t, f.p)
	if runInput(t, firstRun) == independent {
		firstRun, otherRun = otherRun, firstRun
	}
	if gotFirst, gotOther := runInput(t, firstRun), runInput(t, otherRun); gotFirst != first || gotOther != independent {
		t.Fatalf("initial runs got %q and %q, want %q and %q", gotFirst, gotOther, first, independent)
	}
	select {
	case <-gate.reached:
	case <-watch.Done():
		t.Fatal("scheduler did not reach the second wakeup page")
	}
	finishClaim = firstRun.ClaimToken
	close(finish)
	for event := range events {
		if event.Type != domain.EventTurn {
			continue
		}
		run, err := s.AgentRun(watch, event.EntityID)
		if err != nil {
			t.Fatal(err)
		}
		if run.ClaimToken == finishClaim && run.State == domain.RunSucceeded {
			close(gate.resume)
			if got := runInput(t, nextRun(t, f.p)); got != preferred {
				t.Errorf("after the first turn finished, got %q, want %q", got, preferred)
			}
			return
		}
	}
	t.Fatal("first turn completion was not recorded")
}

func TestSchedulerPrioritizesDefaultDispatchedUserDiscussion(t *testing.T) {
	const discussion = "本周的导出讨论还有哪些疑问？"
	const background = "后台讨论"
	for _, tc := range []struct {
		name string
		age  time.Duration
		want [2]string
	}{
		{"recent background yields", time.Second, [2]string{discussion, background}},
		{"aged background proceeds", time.Minute, [2]string{background, discussion}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var modelCalls atomic.Int32
			router := testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
				modelCalls.Add(1)
				return routeproposal.Proposal{}, domain.Unavailable
			})
			f := newFixtureWithRouter(t, router, "")
			worker := f.member(t, "讨论成员", domain.Permanent)
			setChatDefault(t, f, worker.ID, "scheduler discussion default")
			input := f.message(t, domain.MessageInput{Content: discussion}, key("default user discussion"))
			if input.Message.Route == nil || input.Message.Route.Status != domain.MessageRoutePending {
				t.Fatalf("expected the saved user message to be pending: %+v", input)
			}
			settled, err := f.completeFixtureRoute(f.ctx, input)
			if err != nil || settled.Message.Route == nil || settled.Message.Route.Status != domain.MessageRouteResolved ||
				len(settled.Deliveries) != 1 || settled.Deliveries[0].RecipientMemberID != worker.ID ||
				settled.Deliveries[0].State != domain.DeliveryQueued || settled.Task != nil || settled.Decision != nil {
				t.Fatalf("expected a queued default delivery for the discussion: %+v, %v", settled, err)
			}
			backgroundAt := settled.Deliveries[0].CreatedAt.Add(-tc.age)
			persistQueuedInputs(t, f, f.scope, []queuedInput{{worker.ID, background, "discussion_invitation", backgroundAt}})
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			for i, want := range tc.want {
				if got := runInput(t, nextRun(t, f.p)); got != want {
					t.Errorf("run %d got %q, want %q", i+1, got, want)
				}
			}
			if calls := modelCalls.Load(); calls != 0 {
				t.Errorf("default channel dispatch made %d model calls", calls)
			}
		})
	}
}

func TestSchedulerSkipsAFullBacklogBehindUnknownMember(t *testing.T) {
	f := newFixture(t)
	blocked, available := f.member(t, "待对账成员", domain.Permanent), f.member(t, "空闲成员", domain.Permanent)
	f.p.run = func(_ context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: "需要对账的原轮次", RecipientMemberIDs: []domain.ID{blocked.ID}}, key("unknown head"))
	nextRun(t, f.p)
	waitFor(t, func() bool {
		page, err := f.s.UnknownAttempts(f.ctx, f.scope, domain.PageQuery{})
		return err == nil && len(page.Items) == 1
	})
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.p.run = nil
	s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: t.TempDir(), MaxActive: 2}, f.db, f.p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	f.s = s
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	var queued []queuedInput
	for i := range 1200 {
		queued = append(queued, queuedInput{blocked.ID, fmt.Sprintf("待对账成员的新输入 %04d", i), "message", at.Add(time.Duration(i))})
	}
	queued = append(queued, queuedInput{available.ID, "空闲成员可以继续的输入", "message", at.Add(time.Second)})
	persistQueuedInputs(t, f, source.Message.Scope, queued)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := runInput(t, nextRun(t, f.p)); got != "空闲成员可以继续的输入" {
		t.Errorf("wrong member started while the original is unknown, input=%q", got)
	}
	runs, err := f.s.AgentRuns(f.ctx, source.Message.Scope, blocked.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunUnknown {
		t.Errorf("blocked member no longer has just one unknown run, count=%d, error=%v", len(runs.Items), err)
	}
}
