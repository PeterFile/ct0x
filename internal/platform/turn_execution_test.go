package platform_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

func TestRejectedTurnEventFencesIgnoredSuccess(t *testing.T) {
	fault := &runReceiptFaultStore{state: domain.RunRunning, hit: make(chan domain.ID, 1)}
	f, _ := routedFixture(t, nil, func(db *store.Store) domain.Store {
		fault.Store = db
		return fault
	})
	member := f.member(t, "助手", domain.Permanent)
	setChatDefault(t, f, member.ID, "default")
	late := make(chan func(domain.ProviderEvent) error, 1)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			t.Error(err)
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		ack := domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}
		if err := emit(ack); !errors.Is(err, errRunReceiptCommit) {
			t.Errorf("接收回执未触发写入故障 %v", err)
		}
		if ctx.Err() == nil {
			t.Error("平台拒绝接收回执后未取消本轮")
		}
		if err := emit(ack); !errors.Is(err, domain.PreconditionFailed) {
			t.Errorf("失败后再次接收了事件 %v", err)
		}
		late <- emit
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "native",
			AcceptedAt: &at, FinishedAt: &at, Text: "未核验的答复", Usage: &domain.Usage{InputTokens: 17}}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "核对当前版本"}, key("input"))
	var id domain.ID
	select {
	case id = <-fault.hit:
	case <-time.After(launchTestTimeout):
		t.Fatal("未触发写入故障")
	}
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if run.State == domain.RunStarting || run.State == domain.RunRunning {
			return false
		}
		if run.State != domain.RunUnknown || run.AcceptedAt != nil || run.Reply != nil || run.Process != process ||
			run.Receipt == nil || run.Receipt.Text != "" || run.Receipt.Usage == nil || run.Receipt.Usage.InputTokens != 17 {
			t.Fatalf("忽略错误后回执未冻结或证据缺失，状态 %s，已接收 %t，已答复 %t", run.State, run.AcceptedAt != nil, run.Reply != nil)
		}
		return true
	})
	if err := (<-late)(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "迟到文本"}}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("本轮结束后仍能推送活动 %v", err)
	}
}

func TestCompletedTurnRejectsLateActivity(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "助手", domain.Permanent)
	setChatDefault(t, f, member.ID, "default")
	late := make(chan func(domain.ProviderEvent) error, 1)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, NativeSessionID: "native", AcceptedAt: &at}); err != nil {
			t.Error(err)
			return domain.ExecutionReceipt{}, err
		}
		late <- emit
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "native",
			AcceptedAt: &at, FinishedAt: &at, Text: "本轮答复"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "核对前次提交"}, key("input"))
	waitProviderRun(t, f, member.ID, domain.RunSucceeded)
	if err := (<-late)(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "迟到文本"}}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("成功回执后仍能推送活动 %v", err)
	}
}

func TestShutdownPersistsInFlightAcceptance(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "助手", domain.Permanent)
	setChatDefault(t, f, member.ID, "default")
	started := make(chan struct{})
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			t.Error(err)
			return domain.ExecutionReceipt{}, err
		}
		close(started)
		<-ctx.Done()
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{NativeSessionID: "native", AcceptedAt: &at}); err != nil {
			t.Errorf("关闭中丢失已接收的输入 %v", err)
		}
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, AcceptedAt: &at, NativeSessionID: "native"}, ctx.Err()
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "核对上一版"}, key("input"))
	select {
	case <-started:
	case <-time.After(launchTestTimeout):
		t.Fatal("执行器未启动")
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	run := waitProviderRun(t, f, member.ID, domain.RunUnknown)
	if run.Process != process || run.AcceptedAt == nil || run.Reply != nil {
		t.Fatalf("关闭时丢失接收回执或发布了未知结果，状态 %s", run.State)
	}
}

func TestRejectedTurnEventRevokesDirectQuestionBeforeReturn(t *testing.T) {
	events := make(chan func(domain.ProviderEvent) error, 1)
	release := make(chan struct{})
	defer close(release)
	f := newDirectFixture(t, true, func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		events <- emit
		<-release
		return "未核验的内容"
	})
	chat := f.directChat(t, f.documentBot(t, "助手"), "", "工具确认")
	f.directSend(t, chat.ID, "检查文件")
	req := nextRun(t, f.p)
	prompt, _ := directPromptForTest(t, f, chat.ID, req, domain.NativeQuestion{Key: "read", Text: "读取本地文件", Permission: true})
	defer prompt.Close()
	if err := (<-events)(domain.ProviderEvent{Process: &process}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("接受了第二个进程 %v", err)
	}
	awaitNative(t, prompt)
	if _, err := prompt.Claim(f.ctx); err == nil {
		t.Fatal("拒绝进程后仍能领取旧授权")
	}
}
