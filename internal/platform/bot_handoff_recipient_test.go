package platform_test

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotHandoffRecipientNames(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "来源")
	short := f.documentBot(t, "Yuan")
	long := f.documentBot(t, "Yuan Chen")
	f.documentBot(t, "Yuan：Chen")
	f.documentBot(t, "Yuan Chen 说")
	f.documentBot(t, "Yuan 密码")
	f.documentBot(t, "小圆")
	f.documentBot(t, "小圆发消息：校对")
	var task strings.Builder
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for i := range 66 {
			name := fmt.Sprintf("公开名册中的校对同事编号%03d", i)
			if err := tx.SaveBot(domain.Bot{ID: domain.ID(fmt.Sprintf("%032x", i+1)), WorkspaceID: origin.WorkspaceID,
				Name: name, CreatedAt: origin.CreatedAt, UpdatedAt: origin.UpdatedAt}); err != nil {
				return err
			}
			task.WriteString(name + " ")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request := "@Yuan Chen 检查 " + task.String()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		roster, err := r.BotRoster(origin.BotID, request)
		if err != nil {
			return err
		}
		if len(roster) != 64 {
			t.Fatal("测试没有覆盖名册截断")
		}
		for _, person := range roster {
			if person.ID == long {
				t.Fatal("长姓名未落在提示名册之外")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{request, "@Yuan Chen Check this list", "@Yuan Chen", "@Yuan　Chen　核对名单",
		"@Yuan   Chen  核对", "@Yuan Chen > 核对", "@Yuan Chen 说：核对", "@Yuan 略读：核对", "@Yuan Chen:",
		"@Yuan：Chen：核对报告", "发给Yuan：Chen：核对报告", "@Yuan: Chen: Check this list",
		"@Yuan 明天 12:30 见", "@Yuan 核对以下内容：清单", "给小圆发消息：校对发消息：核对"} {
		_, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{LocalInput: true, Content: text}, key(fmt.Sprintf("invalid-%d", i)))
		if !errors.Is(err, domain.Invalid) || !strings.Contains(err.Error(), "未发送") || !strings.Contains(err.Error(), "冒号") {
			t.Fatalf("没有明确阻止歧义交接 %d，%v", i, err)
		}
	}
	for i, text := range []string{"@Yuan Chen: Check this list, but do not send", "@Yuan Chen：核对，等我批准再发送", "@Yuan Chen：核对，取消这次交接", "@Yuan 密码：仅作占位"} {
		if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{LocalInput: true, Content: text}, key(fmt.Sprintf("hold-%d", i))); !errors.Is(err, domain.Invalid) {
			t.Fatal("同名前缀绕过交接条件", err)
		}
	}
	if history, err := f.s.DirectHistory(f.ctx, origin.ID, domain.HistoryQuery{}); err != nil || len(history.Items) != 0 {
		t.Fatal("拒绝发送的内容仍写入私聊", err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 || len(f.p.runs) != 0 {
		t.Fatal("歧义指令创建了收件会话或唤醒了 Bot", err)
	}
	for i, text := range []string{"@Yuan 说：核对名单", "@Yuan Chen：> 核对名单", "@Yuan Chen: What does this command mean?",
		"@Yuan\u2028核对", "@Yuan\u2029核对", "@Yuan\u0085核对", "@Yuan\v核对", "@Yuan\f核对"} {
		localHandoff(t, f, origin.ID, text, fmt.Sprintf("quote-%d", i))
		if req := nextRun(t, f.p); req.SingleUse {
			t.Fatal("将引用或询问交给了其他 Bot")
		}
		f.directState(t, origin.ID, domain.RunSucceeded)
	}
	localHandoff(t, f, origin.ID, "Ask me before contacting other Bots", "ask")
	for i, item := range []struct {
		request   string
		recipient domain.ID
		body      string
	}{
		{"@Yuan Check this list", short, "Check this list"},
		{"@Yuan：核对报告：三月", short, "核对报告：三月"},
		{"@Yuan: 明天 12:30 见", short, "明天 12:30 见"},
		{"@Yuan Chen：核对报告：三月", long, "核对报告：三月"},
		{"发给Yuan Chen：明天 10:30 前核对", long, "明天 10:30 前核对"},
		{"@Yuan Chen: Check this list: March", long, "Check this list: March"},
	} {
		id := localHandoff(t, f, origin.ID, item.request, fmt.Sprintf("send-%d", i)).ID
		a, err := f.s.DirectActivity(f.ctx, origin.ID)
		if err != nil || len(a.Handoffs) != 1 || a.Handoffs[0].ID != id || a.Handoffs[0].Blocked || a.Handoffs[0].RecipientID != item.recipient || a.Handoffs[0].Content != item.body {
			t.Fatal("审批对象、原始消息或正文错误", i, err)
		}
		action := "dismiss"
		if item.body == "Check this list: March" {
			action = "confirm"
		}
		decision := domain.HandoffDecision{Action: action}
		k := key(fmt.Sprintf("decision-%d", i))
		receipt, err := f.s.DecideHandoff(f.ctx, origin.ID, id, decision, k)
		if err != nil || receipt.ID != id {
			t.Fatal("处理审批失败", err)
		}
		if replay, err := f.s.DecideHandoff(f.ctx, origin.ID, id, decision, k); err != nil || replay != receipt {
			t.Fatal("原审批无法返回原回执", err)
		}
	}
	req := nextRun(t, f.p)
	if !req.SingleUse || !strings.Contains(req.Prompt, "Check this list: March") || strings.Contains(req.Prompt, "Chen: Check") {
		t.Fatal("收件任务包含错误的姓名片段或正文")
	}
	delivery := handoffReceiver(t, f, long)
	f.directState(t, delivery.ID, domain.RunSucceeded)
	f.documentBot(t, "Yuan Check")
	if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{LocalInput: true, Content: "@Yuan Check this list"}, key("longest")); !errors.Is(err, domain.Invalid) {
		t.Fatal("按最长姓名擅自选择了收件人", err)
	}
	if a, err := f.s.DirectActivity(f.ctx, origin.ID); err != nil || len(a.Handoffs) != 0 {
		t.Fatal("歧义指令仍产生了待确认的申请", err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 2 || len(f.p.runs) != 0 {
		t.Fatal("短名、撤回或重复审批创建了多余的交接", err)
	}
}

func TestBotHandoffRecipientRecheck(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	f.documentBot(t, "Yuan")
	localHandoff(t, f, origin.ID, "联系其他 Bot 前先问我", "ask")
	message := localHandoff(t, f, origin.ID, "@Yuan Chen 核对", "before-long")
	long := f.documentBot(t, "Yuan Chen")
	check := func(id domain.ID, nonce string) {
		t.Helper()
		a, err := f.s.DirectActivity(f.ctx, origin.ID)
		if err != nil || len(a.Handoffs) != 1 || !a.Handoffs[0].Blocked || !a.Handoffs[0].RecipientChanged || a.Handoffs[0].Content != "" || a.Handoffs[0].RecipientName != "" {
			t.Fatal("收件人变化后仍显示可执行的旧申请", err)
		}
		if _, err := f.s.DecideHandoff(f.ctx, origin.ID, id, domain.HandoffDecision{Action: "confirm"}, key("confirm-"+nonce)); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatal("收件人变化后仍能批准旧申请", err)
		}
		if _, err := f.s.DecideHandoff(f.ctx, origin.ID, id, domain.HandoffDecision{Action: "dismiss"}, key("dismiss-"+nonce)); err != nil {
			t.Fatal(err)
		}
	}
	check(message.ID, "short")
	if replay := localHandoff(t, f, origin.ID, message.Content, "before-long"); replay.ID != message.ID {
		t.Fatal("同一请求被解释成新收件人")
	}
	message = localHandoff(t, f, origin.ID, "@Yuan Chen: 核对三月", "full")
	if _, err := f.s.SaveBot(f.ctx, long, domain.BotInput{Name: "Chen", Role: "校对", ProviderID: "test"}, key("renamed")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "Yuan Chen", Role: "替代者", ProviderID: "test"}, key("reuse-name")); err != nil {
		t.Fatal(err)
	}
	check(message.ID, "reused")
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 || len(f.p.runs) != 0 {
		t.Fatal("收件人变化的审批已投递", err)
	}
}

func TestBotHandoffRecipientBeforeLaunch(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	short := f.documentBot(t, "Yuan")
	change := make(chan error, 1)
	f.executor.(*directTestDriver).before = func() {
		_, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "Yuan Chen", Role: "校对", ProviderID: "test"}, key("new-recipient"))
		change <- err
	}
	msg := localHandoff(t, f, origin.ID, "@Yuan Chen 核对", "before")
	receiver := handoffReceiver(t, f, short)
	f.directState(t, receiver.ID, domain.RunFailed)
	if err := <-change; err != nil {
		t.Fatal(err)
	}
	if len(f.p.runs) != 0 {
		t.Fatal("歧义交接在启动前仍传给服务商")
	}
	f.directNotice(t, origin.ID, msg.ID, msg.Content)
}

func TestBotHandoffRecipientBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_HANDOFF_E2E") != "1" {
		t.Skip("设置 AW_RUN_HANDOFF_E2E=1 验证完整收件人")
	}
	f := newDirectFixture(t, false, nil)
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "收件人核对")
	short := f.documentBot(t, "Yuan")
	long := f.documentBot(t, "Yuan Chen")
	localHandoff(t, f, origin.ID, "联系其他 Bot 前先问我", "ask")
	runChatBrowser(t, f.s, os.Getenv("AW_HANDOFF_EVIDENCE"), "bot-handoff-recipient")
	a, err := f.s.DirectActivity(f.ctx, origin.ID)
	if err != nil || len(a.Handoffs) != 1 || a.Handoffs[0].RecipientID != long || a.Handoffs[0].Content != "Check this list: March" || len(f.p.runs) != 0 {
		t.Fatal("页面未等待确认或绑定了错误收件人", err)
	}
	t.Logf("source_chat_id=%s short_id=%s long_id=%s request_id=%s", origin.ID, short, long, a.Handoffs[0].ID)
}

func TestBotHandoffRecipientActions(t *testing.T) {
	f, origin := teamFixture(t, teamResponse)
	peer := f.documentBot(t, "Yuan Chen")
	const command = "帮我创建两个 Bot，一个做市场调研，一个负责文案"
	const request = "@Yuan Chen: " + command
	in := localHandoff(t, f, origin.ID, request, "delegate")
	first := nextRun(t, f.p)
	if !in.HandoffRequest || !first.SingleUse || first.OpenQuestion != nil || first.NativeSessionID != "" ||
		!strings.Contains(first.Prompt, command) || strings.Contains(first.Prompt+first.SystemPrompt, "workspace_bots") || strings.Contains(first.Prompt, "dr eggbot") {
		t.Fatal("收件轮误用了建队权限、会话或名册")
	}
	delivery := handoffReceiver(t, f, peer)
	f.directState(t, delivery.ID, domain.RunSucceeded)
	teamBotCount(t, f, 2)
	history, err := f.s.DirectHistory(f.ctx, origin.ID, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var found, reported bool
	for _, m := range history.Items {
		if m.HasTeamPlan {
			t.Fatal("把交接内容当成了团队方案")
		}
		if m.ID == in.ID {
			found = m.HandoffRequest
		}
		if m.ReplyToMessageID == in.ID {
			reported = m.SenderID == peer && m.Content == teamResponse
		}
	}
	if !found || !reported {
		t.Fatal("原申请或回报未绑定原始身份")
	}
	ordinary := f.directSend(t, origin.ID, request)
	if req := nextRun(t, f.p); req.SingleUse || ordinary.HandoffRequest {
		t.Fatal("未核实来源获得了交接或建队权限")
	}
	f.directState(t, origin.ID, domain.RunSucceeded)
	teamBotCount(t, f, 2)
	trusted := sendTeamRequest(t, f, origin.ID, command)
	if req := nextRun(t, f.p); trusted.HandoffRequest || !req.SingleUse || req.OpenQuestion != nil || !strings.Contains(req.Prompt, "dr eggbot") || strings.Contains(req.Prompt, "handoff_reports") {
		t.Fatal("本机明确的建队请求被交接回报干扰")
	}
	f.directState(t, origin.ID, domain.RunSucceeded)
	teamBotCount(t, f, 4)
}

func TestBotHandoffRecipientAuthorBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_HANDOFF_E2E") != "1" {
		t.Skip("设置 AW_RUN_HANDOFF_E2E=1 核对改名后的回报入口")
	}
	f, origin := teamFixture(t, "名单已核对，暂缺一项")
	peer := f.documentBot(t, "小圆")
	in := localHandoff(t, f, origin.ID, "@小圆：核对名单", "send")
	if req := nextRun(t, f.p); !req.SingleUse {
		t.Fatal("未建立独立交接")
	}
	delivery := handoffReceiver(t, f, peer)
	f.directState(t, delivery.ID, domain.RunSucceeded)
	if _, err := f.s.SaveBot(f.ctx, peer, domain.BotInput{Name: "小月", Role: "原收件人校对名单", ProviderID: "test",
		Avatar: domain.BotAvatar{Shape: "leaf", Tint: "cyan"}}, key("rename")); err != nil {
		t.Fatal(err)
	}
	other, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "小圆", Role: "后来使用旧名", ProviderID: "test",
		Avatar: domain.BotAvatar{Shape: "cloud", Tint: "blue"}}, key("reuse-old-name"))
	if err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_HANDOFF_EVIDENCE"), "bot-handoff-author")
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 2 || len(f.p.runs) != 0 {
		t.Fatal("查看已改名收件人时发生重投或创建了新私聊", err)
	}
	t.Logf("source_chat_id=%s original_id=%s replacement_id=%s request_id=%s", origin.ID, peer, other.ID, in.ID)
}
