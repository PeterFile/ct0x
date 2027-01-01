package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const textRelayRequest = "按职责分工，请小圆核对预算与表格"
const textRelayTask = "核对预算与表格"

func textRelayChat(t *testing.T, f fixture) (domain.DirectChat, domain.ID) {
	t.Helper()
	source := f.directChat(t, f.documentBot(t, "小云"), "", "核对分工")
	return source, saveLookupBot(t, f, "", "小圆", textRelayTask, "peer")
}

func proposeTextRelay(t *testing.T, f fixture, source domain.DirectChat, peer domain.ID) domain.ID {
	t.Helper()
	input := localHandoff(t, f, source.ID, textRelayRequest, "propose")
	if input.ID == "" || input.SourceKind != domain.SourceUser || input.RelayID != "" || !input.RelayRequest || input.HandoffRequest {
		t.Fatal("原话被当作平台建议或普通交接")
	}
	plan, err := f.s.BotRelay(f.ctx, source.ID, input.ID)
	if err != nil || plan.ID != input.ID || plan.ChatID != source.ID || plan.Blocked || plan.State != "pending" || len(plan.Steps) != 1 {
		t.Fatal("文字分工没有等待本人核对", err)
	}
	step := plan.Steps[0]
	if step.State != "waiting" || step.RecipientID != peer || step.RecipientName != "小圆" || step.PublicRole != textRelayTask ||
		step.Content != textRelayTask || step.Input != "" || step.Output != "" {
		t.Fatal("待审收件人、公开职责或指令不符，或文字交接引入了文件")
	}
	page, err := f.s.DirectHistory(f.ctx, source.ID, domain.HistoryQuery{AfterSequence: input.Sequence})
	if err != nil || len(page.Items) != 1 || page.Items[0].RelayID != input.ID || page.Items[0].SourceKind != domain.SourcePlatform ||
		page.Items[0].SenderID != domain.Platform || page.Items[0].ID == input.ID || strings.Contains(page.Items[0].Content, lookupPrivateRole) {
		t.Fatal("缺少唯一的原话对应建议，或带出私有职责", err)
	}
	a, err := f.s.DirectActivity(f.ctx, source.ID)
	if err != nil || len(a.Handoffs) != 0 || a.TurnID != "" {
		t.Fatal("分工在审批前启动了原聊或回落为单发", err)
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 1 || chats.Items[0].ID != source.ID {
		t.Fatal("审批前已经创建收件会话", err)
	}
	assertLookupIdle(t, f)
	return input.ID
}

func TestBotRelayTextApproval(t *testing.T) {
	const answer = "预算与表格一致"
	f := newDirectFixture(t, false, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string { return answer })
	source, peer := textRelayChat(t, f)
	id := proposeTextRelay(t, f, source, peer)
	if again := localHandoff(t, f, source.ID, textRelayRequest, "propose"); again.ID != id {
		t.Fatal("同键重复提交产生新申请")
	}
	confirm := domain.HandoffDecision{Action: "confirm"}
	if _, err := f.s.BotRelayReceipt(f.ctx, source.ID, id, confirm, key("once")); !errors.Is(err, domain.NotFound) {
		t.Fatal("未批准时出现原键回执", err)
	}
	accepted, err := f.s.DecideBotRelay(f.ctx, source.ID, id, confirm, key("once"))
	if err != nil || accepted.ID != id || accepted.State != "running" {
		t.Fatal("确认没有启动原申请", err)
	}
	req := nextRun(t, f.p)
	if !req.SingleUse || req.NativeSessionID != "" || req.OpenQuestion != nil || req.MCPURL != "" || req.AccountID != "" ||
		req.Boundary == nil || req.Boundary.Relay != nil || !strings.Contains(req.Prompt, textRelayTask) {
		t.Fatal("实际文字任务与批准的范围不同")
	}
	target := handoffReceiver(t, f, peer)
	done := f.directState(t, target.ID, domain.RunSucceeded)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		h, err := r.DeliveryHandoff(done.TurnID)
		if err != nil || h.ID == "" || h.ID == id || h.TurnID != done.TurnID || h.DeliveryChatID != target.ID ||
			h.SourceChatID != source.ID || h.SenderID != source.BotID || h.RecipientID != peer || h.Content != textRelayTask {
			t.Fatal("交接没有绑定独立进度、发件人和实际执行", err)
		}
		progress, err := r.DirectMessage(source.ID, h.ID)
		if err != nil || progress.SourceKind != domain.SourcePlatform || progress.RelayID != "" {
			t.Fatal("步骤进度被当成另一份申请", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	if got, err := f.s.BotRelayReceipt(f.ctx, source.ID, id, confirm, key("once")); err != nil || got != accepted {
		t.Fatal("未能只读查回原批准回执", err)
	}
	if _, err := f.s.BotRelayReceipt(f.ctx, source.ID, id, confirm, key("new-key")); !errors.Is(err, domain.NotFound) {
		t.Fatal("错误键借用了原回执", err)
	}
	if _, err := f.s.BotRelayReceipt(f.ctx, target.ID, id, confirm, key("once")); err == nil {
		t.Fatal("收件人读到了审批回执")
	}
	if _, err := f.s.BotRelayReceipt(f.ctx, source.ID, id, domain.HandoffDecision{Action: "dismiss"}, key("once")); err == nil {
		t.Fatal("取消操作借用确认回执")
	}
	again, err := f.s.DecideBotRelay(f.ctx, source.ID, id, confirm, key("once"))
	if err != nil || again.ID != id || again.State != accepted.State {
		t.Fatal("重启后未按原键取回批准回执", err)
	}
	if _, err := f.s.DecideBotRelay(f.ctx, source.ID, id, confirm, key("second")); !errors.Is(err, domain.Conflict) || !errors.Is(err, domain.RelayDecisionConflict) {
		t.Fatal("完成后接受重复审批或未明确拒绝新操作", err)
	}
	plan, err := f.s.BotRelay(f.ctx, source.ID, id)
	if err != nil || plan.State != "succeeded" || len(plan.Steps) != 1 || plan.Steps[0].State != "succeeded" {
		t.Fatal("旧键回执改变了实际终态", err)
	}
	if file, err := f.s.BotRelayFile(f.ctx, source.ID, id, 1); err == nil || len(file.Data) != 0 {
		t.Fatal("文字分工取得了文件")
	}
	page, err := f.s.DirectHistory(f.ctx, source.ID, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var proposals, reports, progress int
	for _, m := range page.Items {
		if m.RelayRequest != (m.ID == id) {
			t.Fatal("只有用户的原接力申请可标为接力请求")
		}
		const sent = "已将接力任务交给 "
		if m.Content == sent+"小圆" {
			want := domain.DirectBotSpan{Start: utf8.RuneCountInString(sent), Length: 2, BotID: peer}
			if m.SourceKind != domain.SourcePlatform || m.HandoffRequest || m.RelayID != "" || len(m.DirectBotParts) != 1 || m.DirectBotParts[0] != want {
				t.Fatal("接力进度没有精确绑定收件人或冒充了原申请")
			}
			progress++
		}
		if m.RelayID == id {
			proposals++
		}
		if m.SourceKind == domain.SourceMember {
			if m.SenderID != peer || m.Content != answer || m.ReplyToMessageID != id {
				t.Fatal("回报未引用原用户请求或实际作者")
			}
			reports++
		}
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 2 || len(f.p.runs) != 0 || f.executor.(*directTestDriver).pid.Load() != 1 ||
		proposals != 1 || reports != 1 || progress != 1 {
		t.Fatal("同一次批准重复投递、改变建议或回报数量", err)
	}
}

func TestBotRelayChangedAuthority(t *testing.T) {
	for _, change := range []string{"primary", "replacement", "withdraw", "deny", "budget"} {
		t.Run(change, func(t *testing.T) {
			f := newDirectFixture(t, false, nil)
			source, peer := textRelayChat(t, f)
			id := proposeTextRelay(t, f, source, peer)
			switch change {
			case "primary":
				for _, bot := range []domain.ID{peer, source.BotID} {
					if _, err := f.s.SetPrimaryBot(f.ctx, bot, key("primary-"+string(bot))); err != nil {
						t.Fatal(err)
					}
				}
			case "replacement":
				saveLookupBot(t, f, peer, "小月", textRelayTask, "renamed")
				if other := saveLookupBot(t, f, "", "小圆", textRelayTask, "replacement"); other == peer {
					t.Fatal("同名新同事复用了旧身份")
				}
			case "withdraw":
				saveLookupBot(t, f, peer, "小圆", "", "withdrawn")
			case "deny":
				localHandoff(t, f, source.ID, "禁止联系其他 Bot", "deny")
			case "budget":
				if _, err := f.s.SaveBudgets(f.ctx, budgetConfig(), key("revise")); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := f.s.BotRelay(f.ctx, source.ID, id)
			if err != nil || !plan.Blocked || len(plan.Steps) != 0 || plan.ID != id {
				t.Fatal("旧授权仍显示可执行的步骤", err)
			}
			if _, err := f.s.DecideBotRelay(f.ctx, source.ID, id, domain.HandoffDecision{Action: "confirm"}, key("approve")); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatal("失效授权未被阻止", err)
			}
			end, err := f.s.DecideBotRelay(f.ctx, source.ID, id, domain.HandoffDecision{Action: "dismiss"}, key("dismiss"))
			if err != nil || end.ID != id || end.State != "dismissed" {
				t.Fatal("失效申请不能由本人取消", err)
			}
			if change == "deny" {
				if _, err := f.s.SendDirectMessage(f.ctx, source.ID, domain.DirectMessageInput{Content: textRelayRequest, LocalInput: true}, key("forbidden")); !errors.Is(err, domain.Forbidden) {
					t.Fatal("口头禁止后仍受理了新分工", err)
				}
			}
			chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
			if err != nil || len(chats.Items) != 1 {
				t.Fatal("旧单产生了收件会话", err)
			}
			assertLookupIdle(t, f)
		})
	}
}

func TestBotRelayInsufficientBudget(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	source, _ := textRelayChat(t, f)
	cfg := budgetConfig()
	cfg.Limits[0].LimitUSD = .1
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.SendDirectMessage(f.ctx, source.ID, domain.DirectMessageInput{Content: textRelayRequest, LocalInput: true}, key("over-limit"))
	if !errors.Is(err, domain.Conflict) {
		t.Fatal("未拒绝超过剩余预算的分工", err)
	}
	page, err := f.s.DirectHistory(f.ctx, source.ID, domain.HistoryQuery{})
	if err != nil || len(page.Items) != 0 {
		t.Fatal("预算不足仍写入原话或可批准的建议", err)
	}
	assertLookupIdle(t, f)
}
