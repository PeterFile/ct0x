package platform_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDirectLatencyBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_LATENCY") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_LATENCY=1 测量 Chromium 中的私聊首段正文")
	}
	var count atomic.Int32
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		round := count.Add(1)
		if !strings.Contains(req.Prompt, fmt.Sprintf("核对报表第%d行", round)) || (round > 1) != (req.NativeSessionID != "") {
			t.Error("私聊输入或续接状态不匹配")
		}
		time.Sleep(175 * time.Millisecond)
		text := fmt.Sprintf("第%d行日期正确 %d。", round, time.Now().UnixMilli())
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveResponding, Text: text}}); err != nil {
			t.Error(err)
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(time.Second):
			return fmt.Sprintf("已确认第%d行。", round)
		}
	})
	f.directChat(t, f.documentBot(t, "林星"), "", "核对报表")
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-latency")
	if count.Load() != 5 {
		t.Fatalf("私聊执行了 %d 轮", count.Load())
	}
}
