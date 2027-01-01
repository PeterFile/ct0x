package platform_test

import (
	"errors"
	"fmt"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotHandoffWholeRequest(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	source := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	first := f.documentBot(t, "小圆")
	f.documentBot(t, "小王")
	f.documentBot(t, "Yuan")
	f.documentBot(t, "Ann Smith")
	const multi = "发给小圆：查数据，再交给小王：写稿"
	reject := func(text, nonce string) {
		t.Helper()
		result, err := f.s.SendDirectMessage(f.ctx, source.ID, domain.DirectMessageInput{LocalInput: true, Content: text}, key(nonce))
		if !errors.Is(err, domain.Invalid) {
			t.Errorf("应拒绝单发 %q，产生交接 %v，错误 %v", text, result.Message.HandoffRequest, err)
		}
	}
	reject(multi, "allow")
	localHandoff(t, f, source.ID, "联系其他 Bot 前先问我", "ask")
	for i, text := range []string{
		multi, "发给小圆：查数据，再派给小王写稿", "发给小圆：查数据，再指派小王写稿", "发给小圆：查数据后分配给小王写稿",
		"发给小圆：查数据，再派给我的同事写稿", "发给小圆：请核对派给我的任务，再派给小王写稿",
		"发给小圆：查数据，再由小王写稿", "发给小圆：查数据，小王负责写稿",
		"发给小圆：第一步你核对 第二步由小王负责的团队写稿", "发给小圆：第一步核对第二步由小王负责的团队写稿",
		"发给小圆：查数据，下一步由小王写稿", "发给小圆：查数据，最后一步请小王写稿", "发给小圆：查数据，第 2 步由小王写稿",
		"发给小圆：查数据，下一步：小王写稿", "发给小圆：先核对数据下一步由小王负责的团队写稿",
		"发给小圆：查数据，并请 @小王 写稿", "发给小圆：请 @小王 写稿", "发给小圆：把汇总写到共享的文件夹",
		"发给小圆：查数据，写稿由小王负责", "发给小圆：查数据，写稿由小王来做", "发给小圆：查数据，再请校对员审校",
		"发给小圆：查数据，然后把资料转交小王写稿", "发给小圆：查数据 → 小王写稿",
		"发给小圆：请核对 @小王 的旧稿 @小夏：写稿", "给小圆发条消息：查数据再交给小林写稿", "发给小圆：查数据，再交给：写稿",
		"委托小圆：查数据，随后让小王写稿", "发给小圆：先查数据，最后由小林核对", "@小圆：查数据；@小王 写稿",
		"发给小圆：查数据，再交\u200b给小王：写稿", "发给小圆：查数据；＠小王：写稿", "@小圆：查数据 → 小林：写稿",
		"@Yuan: Check the numbers and ask Ann Smith to write a summary", "@Yuan: Review; Ann Smith: Draft",
		"发给小圆：把结果写到共享文件夹中的 report.md", "@Yuan: Save totals in the shared workspace",
		"委托小圆：在 /workspace 输出 data.csv", "按职责分工，先调研，再请文案同事写稿",
	} {
		reject(text, fmt.Sprintf("ask-%d", i))
	}
	if a, err := f.s.DirectActivity(f.ctx, source.ID); err != nil || len(a.Handoffs) != 0 {
		t.Fatal("多人或共享指令产生单人审批", len(a.Handoffs), err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 || len(f.p.runs) != 0 {
		t.Fatal("拒绝后仍有收件会话或执行", err)
	}
	for i, body := range []string{
		"请核对第 2 步由小王负责的表格", "查数据，下一步请核对总额", "查数据，核对下一步由小王负责的表格",
		"查数据，再指派给我", "核对派给我的任务", "请核对指派给我的任务", "检查分配给我的表格",
		"查数据，再请核对总额", "查数据，再请核对小王的旧稿", "查数据，再核对由小王负责的表格",
		"查数据，再写稿", "先查数据，再核对小王的旧稿", "请参考 @小王 的提示：表头日期在第三栏",
		"请列出 data.csv 的表头，时间：09:30", "把 2025 → 2026 放在表头", "查完数据后把摘要发给我",
	} {
		msg := localHandoff(t, f, source.ID, "发给小圆："+body, fmt.Sprintf("single-%d", i))
		a, err := f.s.DirectActivity(f.ctx, source.ID)
		if err != nil || len(a.Handoffs) != 1 || a.Handoffs[0].Blocked || a.Handoffs[0].ID != msg.ID || a.Handoffs[0].RecipientID != first || a.Handoffs[0].Content != body {
			t.Fatal("单人任务丢失或改写", body, err)
		}
		if _, err := f.s.DecideHandoff(f.ctx, source.ID, msg.ID, domain.HandoffDecision{Action: "dismiss"}, key(fmt.Sprintf("dismiss-%d", i))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBotHandoffPendingConsent(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	source := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	f.documentBot(t, "小圆")
	localHandoff(t, f, source.ID, "联系其他 Bot 前先问我", "ask")
	msg := localHandoff(t, f, source.ID, "发给小圆：核对月报", "pending")
	for i, enabled := range []bool{false, true} {
		if _, err := f.s.SetBotMessaging(f.ctx, domain.BotMessagingInput{Enabled: &enabled, Version: int64(i)}, key(fmt.Sprintf("setting-%d", i))); err != nil {
			t.Fatal(err)
		}
		a, err := f.s.DirectActivity(f.ctx, source.ID)
		if err != nil || len(a.Handoffs) != 1 || a.Handoffs[0].ID != msg.ID || !a.Handoffs[0].Blocked || a.Handoffs[0].Content != "" {
			t.Error("权限变化后仍显示有效申请", enabled, err)
		}
	}
	if receipt, err := f.s.DecideHandoff(f.ctx, source.ID, msg.ID, domain.HandoffDecision{Action: "dismiss"}, key("dismiss")); err != nil || receipt.State != domain.HandoffDismissed {
		t.Fatal("失效的申请不能取消", err)
	}
}
