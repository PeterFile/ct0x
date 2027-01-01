package platform_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotRelayInputBoundary(t *testing.T) {
	host := &controlledBrowser{reviews: make(chan domain.BrowserReview, 2)}
	f, driver := newBrowserFixture(t, host)
	source := browserChat(t, f, "小云")
	peer := saveLookupBot(t, f, "", "小圆", textRelayTask, "peer")
	f.documentBot(t, "小王")
	anchor := localHandoff(t, f, source.ID, "联系其他 Bot 前先问我", "ask")
	branch := createChatBranch(t, f, source.BotID, domain.BranchSource{DirectChatID: source.ID, MessageID: anchor.ID}, "历史副本")
	web := browserInput(t, f, source, textRelayRequest)
	view, err := f.s.SendBrowserMessage(f.ctx, source.ID, web, key("selection"))
	if err != nil || view.Message.DirectChatID != source.ID || view.Message.Content != textRelayRequest ||
		view.Message.HandoffRequest || view.Message.RelayRequest || view.Message.RelayID != "" || len(view.Deliveries) != 0 {
		t.Fatal("网页提问被当作分工", err)
	}
	read := nextRun(t, f.p)
	f.directState(t, source.ID, domain.RunSucceeded)
	if !read.SingleUse || !strings.Contains(read.Prompt, "网页夹具标记甲") || !strings.Contains(read.Prompt, textRelayRequest) ||
		len(host.reviews) != 1 || (<-host.reviews).Message != textRelayRequest {
		t.Fatal("未实际核对本次选区与原问题")
	}
	executions := int32(1)
	for _, tc := range []struct {
		name string
		chat domain.ID
		in   domain.DirectMessageInput
	}{
		{"unverified", source.ID, domain.DirectMessageInput{Content: textRelayRequest}},
		{"reply", source.ID, domain.DirectMessageInput{LocalInput: true, ReplyToMessageID: anchor.ID, Content: textRelayRequest}},
		{"branch", branch.ID, domain.DirectMessageInput{LocalInput: true, Content: textRelayRequest}},
		{"reported", source.ID, domain.DirectMessageInput{LocalInput: true, Content: textRelayRequest + "（摘自网页）"}},
	} {
		result, err := f.s.SendDirectMessage(f.ctx, tc.chat, tc.in, key(tc.name))
		if err != nil {
			if !errors.Is(err, domain.Forbidden) && !errors.Is(err, domain.Invalid) {
				t.Fatal(tc.name, err)
			}
			continue
		}
		if result.Message.Content != tc.in.Content || result.Message.RelayID != "" || result.Message.RelayRequest || result.Message.HandoffRequest || result.Message.DirectChatID != tc.chat ||
			len(result.Deliveries) != 0 || len(result.DeliveryOutcomes) != 0 {
			t.Fatal(tc.name, "非原始委派创建了交接")
		}
		if call := nextRun(t, f.p); call.SingleUse || !strings.Contains(call.Prompt, textRelayTask) {
			t.Fatal(tc.name, "正文偏离普通私聊")
		}
		executions++
		f.directState(t, tc.chat, domain.RunSucceeded)
	}
	for _, chat := range []domain.ID{source.ID, branch.ID} {
		active, err := f.s.DirectActivity(f.ctx, chat)
		if err != nil || len(active.Handoffs) != 0 {
			t.Fatal("不可信来源产生单人待批", err)
		}
		history, err := f.s.DirectHistory(f.ctx, chat, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range history.Items {
			if m.RelayID != "" || m.RelayRequest || m.HandoffRequest {
				t.Fatal("不可信来源产生接力建议或交接")
			}
			if m.SourceKind == domain.SourceUser && strings.Contains(m.Content, textRelayRequest) {
				if _, err := f.s.BotRelay(f.ctx, chat, m.ID); !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Forbidden) {
					t.Fatal("可从非授权原话读取分工", err)
				}
			}
		}
	}
	plain := localHandoff(t, f, source.ID, "发给小圆：核对小王的旧稿", "single")
	active, err := f.s.DirectActivity(f.ctx, source.ID)
	if err != nil || !plain.HandoffRequest || plain.RelayRequest || plain.RelayID != "" || len(active.Handoffs) != 1 || active.Handoffs[0].ID != plain.ID ||
		active.Handoffs[0].RecipientID != peer || active.Handoffs[0].Blocked || active.Handoffs[0].Content != "核对小王的旧稿" {
		t.Fatal("普通点名没有保留原单人审批", err)
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 2 || driver.pid.Load() != executions || len(host.reviews) != 0 || len(f.p.runs) != 0 {
		t.Fatal("来源检查额外启动了交接、网页审核或执行", err)
	}
}

func TestBotRelayDismissDuringRun(t *testing.T) {
	release := make(chan struct{}, 1)
	var stopping atomic.Bool
	defer close(release)
	const late = "已停止的草稿不能回传"
	f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-ctx.Done():
			stopping.Store(true)
			<-release
		case <-release:
		}
		return late
	})
	source, peer := textRelayChat(t, f)
	id := proposeTextRelay(t, f, source, peer)
	if _, err := f.s.DecideBotRelay(f.ctx, source.ID, id, domain.HandoffDecision{Action: "confirm"}, key("start")); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	delivery := handoffReceiver(t, f, peer)
	running := f.directState(t, delivery.ID, domain.RunRunning)
	dismiss := domain.HandoffDecision{Action: "dismiss"}
	decision := make(chan error, 1)
	go func() {
		stop, err := f.s.DecideBotRelay(f.ctx, source.ID, id, dismiss, key("stop"))
		if err == nil && (stop.ID != id || stop.State != "stopping") {
			err = errors.New("停止回执没有保留原申请和停止中状态")
		}
		decision <- err
	}()
	waitFor(t, func() bool { return len(decision) == 1 })
	if err := <-decision; err != nil {
		t.Fatal(err)
	}
	waitFor(t, stopping.Load)
	plan, err := f.s.BotRelay(f.ctx, source.ID, id)
	if err != nil || plan.State != "stopping" {
		t.Fatal("执行器未退出就结束了申请", err)
	}
	rejectRepeatedHandoff(t, f, source.ID, textRelayRequest)
	release <- struct{}{}
	waitFor(t, func() bool {
		p, err := f.s.BotRelay(f.ctx, source.ID, id)
		if err != nil || p.State != "stopping" && p.State != "dismissed" {
			t.Fatal("停止后出现意外终态", p.State, err)
		}
		return p.State == "dismissed"
	})
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.DirectTurn(running.TurnID)
		if err != nil || turn.ChatID != delivery.ID || turn.ProcessExitedAt == nil {
			t.Fatal("取消时缺少原执行的停止依据", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	original, err := f.s.DecideBotRelay(f.ctx, source.ID, id, dismiss, key("stop"))
	if err != nil || original.ID != id || original.State != "stopping" {
		t.Fatal("同键未保留原停止回执", err)
	}
	page, err := f.s.DirectHistory(f.ctx, source.ID, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range page.Items {
		if item.SourceKind == domain.SourceMember || strings.Contains(item.Content, late) {
			t.Fatal("取消后转发了已停止的任务")
		}
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 2 || len(f.p.runs) != 0 || f.executor.(*directTestDriver).pid.Load() != 1 {
		t.Fatal("停止中接受了重复申请", err)
	}
}
