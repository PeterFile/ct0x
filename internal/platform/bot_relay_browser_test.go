package platform_test

import (
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotRelayBudgetBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_RELAY_E2E") != "1" {
		t.Skip("设置 AW_RUN_RELAY_E2E=1 核对接力拒绝与取消")
	}
	f := newDirectFixture(t, false, nil)
	source, id, peer := relayWithSpentBudget(t, f)
	runChatBrowser(t, f.s, os.Getenv("AW_RELAY_EVIDENCE"), "bot-relay-budget")
	if plan, err := f.s.BotRelay(f.ctx, source.ID, id); err != nil || plan.State != "dismissed" || len(plan.Steps) != 1 || plan.Steps[0].RecipientID != peer || plan.Steps[0].State != "waiting" {
		t.Fatal("拒绝后原分工不能取消或已派发", err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 || f.executor.(*directTestDriver).pid.Load() != 1 || len(f.p.runs) != 0 {
		t.Fatal("拒绝后仍有额外收件或执行", err)
	}
	t.Logf("chat=%s proposal=%s recipient=%s", source.ID, id, peer)
}

func TestBotRelayProgressBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_RELAY_E2E") != "1" {
		t.Skip("设置 AW_RUN_RELAY_E2E=1 核对接力进度的收件人")
	}
	f := newDirectFixture(t, false, nil)
	source, peer := textRelayChat(t, f)
	id := proposeTextRelay(t, f, source, peer)
	runChatBrowser(t, f.s, os.Getenv("AW_RELAY_EVIDENCE"), "bot-relay-progress")
	if plan, err := f.s.BotRelay(f.ctx, source.ID, id); err != nil || plan.State != "succeeded" || len(plan.Steps) != 1 || plan.Steps[0].RecipientID != peer || plan.Steps[0].State != "succeeded" {
		t.Fatal("实际接力人不符", err)
	}
	delivery := handoffReceiver(t, f, peer)
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 2 || f.executor.(*directTestDriver).pid.Load() != 1 || len(f.p.runs) != 1 {
		t.Fatal("查看进度引发额外收件或执行", err)
	}
	t.Logf("chat=%s proposal=%s recipient=%s delivery=%s", source.ID, id, peer, delivery.ID)
}
