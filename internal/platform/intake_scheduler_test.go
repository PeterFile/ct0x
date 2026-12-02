package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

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
	scope := f.message(t, domain.MessageInput{Content: "新话题：调度验证", Routing: domain.RoutePublic}, key("scheduler topic")).Message.Scope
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

func TestSchedulerPrioritizesDefaultDispatchedUserDiscussion(t *testing.T) {
	const discussion = "本周的导出讨论还有哪些疑问？"
	const background = "后台讨论"
	for _, tc := range []struct {
		name string
		age  time.Duration
		want string
	}{
		{"recent background yields", 0, discussion},
		{"aged background proceeds", time.Minute, background},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			worker := f.member(t, "讨论成员", domain.Permanent)
			scope := f.message(t, domain.MessageInput{Content: "新话题：调度优先级", Routing: domain.RoutePublic}, key("scheduler topic")).Message.Scope
			persistQueuedInputs(t, f, scope, []queuedInput{{worker.ID, background, "discussion_invitation", time.Now().Add(-tc.age)}})
			input := f.message(t, domain.MessageInput{Content: discussion, ThreadID: scope.ThreadID}, key("default user discussion"))
			if input.Task != nil || input.Decision != nil || len(input.Deliveries) != 0 {
				t.Fatalf("expected background routing of an unaddressed discussion: %+v", input)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			if got := runInput(t, nextRun(t, f.p)); got != tc.want {
				t.Errorf("first run got %q, want %q", got, tc.want)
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
	s, err := platform.New(platform.Config{DataDir: t.TempDir(), MaxActive: 2}, f.db, f.p)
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
