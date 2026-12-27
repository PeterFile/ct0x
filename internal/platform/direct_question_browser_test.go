package platform_test

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectQuestionsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_QUESTIONS_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_QUESTIONS_E2E=1 验证私聊和收件箱共同作答")
	}
	const first = "核对海棠月报"
	const second = "核对云杉书单"
	const follow = "继续复核云杉书单"
	const month = "按十二月汇总"
	const order = "按作者排序"
	received, resumed := make(chan struct{}), make(chan struct{})
	var starts, claims atomic.Int32
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if starts.Add(1) > 3 || req.OpenQuestion == nil || req.MCPToken != "" {
			t.Error("私聊未绑定原生提问，或答复重复启动了执行")
			return "执行错误"
		}
		if strings.Contains(req.Prompt, follow) {
			if strings.Contains(req.Prompt, "海棠") || strings.Contains(req.Prompt, month) {
				t.Error("另一私聊的答复进入了书单上下文")
			}
			close(resumed)
			return "已复核云杉书单。"
		}
		isFirst := strings.Contains(req.Prompt, first)
		if isFirst == strings.Contains(req.Prompt, second) {
			t.Error("原生请求没有限定在一段私聊")
			return ""
		}
		title, want := "书单怎么排序？", order
		if isFirst {
			title, want = "月报按哪个月汇总？", month
		}
		prompt, err := req.OpenQuestion(ctx, domain.NativeQuestion{Key: "same-native-key", NativeSessionID: "native-" + string(req.SessionID), Text: title})
		if err != nil {
			t.Error(err)
			return ""
		}
		defer prompt.Close()
		select {
		case <-ctx.Done():
			return ""
		case <-prompt.Ready:
		}
		answer, err := prompt.Claim(ctx)
		if err != nil || answer.Text != want || answer.Permission != "" || len(answer.Answers) != 0 {
			t.Errorf("答复没有交给原提问，错误 %v", err)
			return ""
		}
		if _, err := prompt.Claim(ctx); err == nil {
			t.Error("重复领取了答复")
		}
		claims.Add(1)
		if isFirst {
			select {
			case <-ctx.Done():
				return ""
			case <-received:
			}
		}
		if err := prompt.Record(ctx, domain.NativeReceived); err != nil {
			t.Error(err)
			return ""
		}
		if isFirst {
			select {
			case <-ctx.Done():
				return ""
			case <-resumed:
			}
		}
		if err := prompt.Record(ctx, domain.NativeResumed); err != nil {
			t.Error(err)
			return ""
		}
		if isFirst {
			return "海棠月报已按十二月汇总。"
		}
		close(received)
		return "云杉书单已按作者排序。"
	})
	bot := f.documentBot(t, "林星")
	a, b := f.directChat(t, bot, "", "月报核对"), f.directChat(t, bot, "", "阅读计划")
	f.directSend(t, a.ID, first)
	f.directSend(t, b.ID, second)
	for range 2 {
		if req := nextRun(t, f.p); req.OpenQuestion == nil {
			t.Fatal("私聊没有接入原生问题")
		}
	}
	waitFor(t, func() bool {
		decisions, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{})
		return err == nil && len(decisions.Items) == 2
	})
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_QUESTIONS_EVIDENCE"), "direct-questions")
	f.directState(t, a.ID, domain.RunSucceeded)
	f.directState(t, b.ID, domain.RunSucceeded)
	if starts.Load() != 3 || claims.Load() != 2 {
		t.Fatalf("执行 %d 轮，领取 %d 次", starts.Load(), claims.Load())
	}
	for id, foreign := range map[domain.ID]string{a.ID: "云杉", b.ID: "海棠"} {
		page, err := f.s.DirectHistory(f.ctx, id, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range page.Items {
			if m.DirectChatID != id || m.ChannelID != "" || strings.Contains(m.Content, foreign) {
				t.Fatal("私聊问答进入了错误的历史")
			}
		}
	}
}
