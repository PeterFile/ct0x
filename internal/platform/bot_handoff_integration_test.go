package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotHandoffMemoryAndPrimary(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	sender, recipient := f.documentBot(t, "小云"), f.documentBot(t, "小圆")
	origin := f.directChat(t, sender, "", "原聊")
	primary := f.directChat(t, recipient, "", "收件人原有主聊")
	const directive = "记住，不要私下联系其他 Bot，先问我"
	if p := previewMemory(t, f, origin.ID, directive); p.Action != domain.MemoryPass || p.PreviewID != "" {
		t.Fatal("交接权限被记忆预览截获")
	}
	private := true
	const memory = "原聊只看工作日"
	f.applyBotMemory(t, f.readBotMemory(t, sender), domain.MemoryAction{Action: "save", Private: &private, Content: memory}, "sender-memory")
	f.directSend(t, origin.ID, "先核对本周安排")
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, memory) {
		t.Fatal("原聊未载入本次私密记忆")
	}
	first := f.directState(t, origin.ID, domain.RunSucceeded)
	localHandoff(t, f, origin.ID, directive, "ask")
	m := localHandoff(t, f, origin.ID, "发给小圆：核对名单", "send")
	if a, err := f.s.DirectActivity(f.ctx, origin.ID); err != nil || len(a.Handoffs) != 1 || a.Handoffs[0].ID != m.ID || a.Handoffs[0].Blocked {
		t.Fatal("先问规则没有产生唯一有效申请", err)
	}
	if _, err := f.s.DecideHandoff(f.ctx, origin.ID, m.ID, domain.HandoffDecision{Action: "confirm"}, key("confirm")); err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	if !req.SingleUse || req.NativeSessionID != "" || !strings.Contains(req.Prompt, "核对名单") ||
		strings.Contains(req.Prompt, memory) || strings.Contains(req.Prompt, "本周安排") {
		t.Fatal("交接执行继承原聊会话或私密参考")
	}
	delivery := handoffReceiver(t, f, recipient)
	done := f.directState(t, delivery.ID, domain.RunSucceeded)
	if got, err := f.s.OpenPrimaryChat(f.ctx, recipient, key("primary")); err != nil || got.ID != primary.ID || got.Handoff {
		t.Fatal("交接替换了已有主聊", err)
	}
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{BotID: sender, Source: domain.BranchSource{
		DirectChatID: delivery.ID, MessageID: done.MessageID}}, key("branch")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("交接会话可以创建分支", err)
	}
	const ask = "你这次调用了哪些记忆？"
	if _, err := f.s.PreviewDirectMemory(f.ctx, delivery.ID, domain.DirectMemoryInput{Content: ask}); !errors.Is(err, domain.Forbidden) {
		t.Fatal("交接会话开放了私聊记忆", err)
	}
	if p := previewMemory(t, f, origin.ID, ask); p.ReplyID != first.MessageID || len(p.References) != 1 || p.References[0].Content != memory {
		t.Fatal("交接回报覆盖了上一轮的记忆依据")
	}
	if len(f.readBotMemory(t, sender).Items) != 1 || len(f.readBotMemory(t, recipient).Items) != 0 {
		t.Fatal("权限规则或回报写入了 Bot 记忆")
	}
}

func TestBotHandoffRosterAndBudget(t *testing.T) {
	reply := "清单开头" + strings.Repeat("甲", 10000) + "清单结论"
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if req.SingleUse {
			return reply
		}
		return "已整理"
	})
	sender := f.documentBot(t, "小云")
	role := "校对名单"
	peer, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "小圆", Role: "内部校验步骤", PublicRole: &role, ProviderID: "test"}, key("peer"))
	if err != nil {
		t.Fatal(err)
	}
	origin := f.directChat(t, sender, "", "发送方主聊")
	private := true
	const memory = "留在发件方的工作日偏好"
	f.applyBotMemory(t, f.readBotMemory(t, sender), domain.MemoryAction{Action: "save", Private: &private, Content: memory}, "preference")
	in := localHandoff(t, f, origin.ID, "发给小圆：核对三月名单", "delegate")
	first := nextRun(t, f.p)
	if !first.SingleUse || first.MCPURL != "" || first.MCPToken != "" || first.OpenQuestion != nil ||
		strings.Contains(first.Prompt+first.SystemPrompt, "workspace_bots") || strings.Contains(first.Prompt, memory) ||
		!strings.Contains(first.Prompt, "内部校验步骤") || !strings.Contains(first.Prompt, "核对三月名单") {
		t.Fatal("单次交接丢失收件人自己的配置，或继承了原聊资料和名册")
	}
	delivery := handoffReceiver(t, f, peer.ID)
	f.directState(t, delivery.ID, domain.RunSucceeded)
	if _, err := f.s.SetPrimaryBot(f.ctx, peer.ID, key("switch")); err != nil {
		t.Fatal(err)
	}
	index, err := f.s.Conversations(f.ctx)
	if err != nil || len(index.Bots) != 2 || !index.Bots[0].Primary || index.Bots[0].ID != peer.ID ||
		index.Bots[0].PrimaryChatID != "" || index.Bots[1].PrimaryChatID != origin.ID {
		t.Fatal("切换工作区主 Bot 时把只读交接当成了主会话", err)
	}
	target := domain.ScheduleTarget{Kind: "direct_chat", BotID: peer.ID, DirectChatID: delivery.ID, Content: "核对四月名单"}
	if _, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: "不能定时", Target: target,
		Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5}}, key("schedule")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("交接会话可以被定时任务继续使用", err)
	}
	longRole := strings.Repeat("公开", 40)
	for i := range 20 {
		name := fmt.Sprintf("同事%02d", i)
		if _, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: name, Role: "私有职责", PublicRole: &longRole, ProviderID: "test"}, key(name)); err != nil {
			t.Fatal(err)
		}
	}
	question := "小圆的结论是什么？" + strings.Repeat("乙", 16000)
	f.directSend(t, origin.ID, question)
	second := nextRun(t, f.p)
	var packet struct {
		Bots     []domain.BotRosterEntry `json:"workspace_bots"`
		Reports  []domain.Message        `json:"handoff_reports"`
		Messages []domain.Message        `json:"messages"`
	}
	if err := json.Unmarshal([]byte(second.Prompt), &packet); err != nil || second.SingleUse || len(second.Prompt) > 64<<10 ||
		len(packet.Messages) != 1 || packet.Messages[0].Content != question || len(packet.Bots) < 3 || packet.Bots[2].Role != longRole || !packet.Bots[0].Self ||
		packet.Bots[0].ID != sender || !packet.Bots[1].Primary || packet.Bots[1].ID != peer.ID || packet.Bots[1].Role != role ||
		strings.Contains(second.Prompt, "内部校验步骤") || strings.Contains(second.Prompt, "私有职责") || !strings.Contains(second.Prompt, memory) {
		t.Fatal("原聊未在预算内保留实际请求、本人记忆和公开名册", err)
	}
	if len(packet.Reports) != 1 || packet.Reports[0].SenderID != peer.ID || packet.Reports[0].ReplyToMessageID != in.ID ||
		!strings.HasPrefix(packet.Reports[0].Content, "清单开头") || !strings.HasSuffix(packet.Reports[0].Content, "清单结论") {
		t.Fatal("缺少已核验回报的两端内容或引用关系")
	}
	done := f.directState(t, origin.ID, domain.RunSucceeded)
	if used := previewMemory(t, f, origin.ID, "你这次调用了哪些记忆？"); used.ReplyID != done.MessageID || len(used.References) != 1 || used.References[0].Content != memory {
		t.Fatal("合并名册和回报后，记忆回执与真实输入不符")
	}
}

func TestBotHandoffBranchAuthor(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	sender, recipient := f.documentBot(t, "小云"), f.documentBot(t, "小圆")
	origin := f.directChat(t, sender, "", "原聊")
	req := localHandoff(t, f, origin.ID, "发给小圆：核对名单", "request")
	nextRun(t, f.p)
	f.directState(t, handoffReceiver(t, f, recipient).ID, domain.RunSucceeded)
	history, err := f.s.DirectHistory(f.ctx, origin.ID, domain.HistoryQuery{})
	if err != nil || len(history.Items) == 0 || history.Items[0].ReplyToMessageID != req.ID || history.Items[0].SenderID != recipient {
		t.Fatal("缺少对应收件人回报", err)
	}
	point := domain.BranchSource{DirectChatID: origin.ID, MessageID: history.Items[0].ID}
	child := createChatBranch(t, f, sender, point, "首次分支")
	check := func(c domain.DirectChat, author string) {
		t.Helper()
		report := inheritedMessages(t, f, c)[0]
		if report.SenderID != recipient || report.InheritedAuthor != author || report.ReplyToMessageID == "" || report.QuoteExcerpt != req.Content {
			t.Fatal("分支中的回报身份或原文引用有误", report.InheritedAuthor)
		}
	}
	check(child, "小圆")
	if _, err := f.s.SaveBot(f.ctx, recipient, domain.BotInput{Name: "小月", Role: "校对", ProviderID: "test"}, key("rename")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "小圆", Role: "文案", ProviderID: "test"}, key("reuse")); err != nil {
		t.Fatal(err)
	}
	check(createChatBranch(t, f, sender, point, "改名后的新分支"), "小月")
	check(createChatBranch(t, f, sender, domain.BranchSource{DirectChatID: child.ID, MessageID: child.LastMessageID}, "二次分支"), "小圆")
	if len(f.p.runs) != 0 {
		t.Fatal("继承回报时重新投递了历史消息")
	}
}

func TestBotHandoffPrivateContentAndPending(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	recipient := f.documentBot(t, "小圆")
	localHandoff(t, f, origin.ID, "联系其他 Bot 前先问我", "ask")
	const asset = "/api/v1/projects/p/artifacts/versions/v/content"
	for name, content := range map[string]string{
		"passphrase":      "口令：仅测试",
		"password":        "密码=仅测试",
		"key":             "密钥：仅测试",
		"query":           "https://example.invalid/report" + "?view=fixture",
		"fragment":        "https://example.invalid/report" + "#fixture",
		"content":         asset,
		"resource":        "[资料](" + asset + "?resource=cover.png)",
		"fullwidth":       "口令＝仅测试",
		"spaced":          "口令　＝　仅测试",
		"relative":        "//example.invalid/file" + "?mode=fixture",
		"double-relative": "%252F%252Fexample.invalid%252Fview%253Fmode%253Dfixture",
		"nested":          strings.ReplaceAll(asset, "/", "%252F"),
		"double-query":    "https%253A%252F%252Fexample.invalid%252Fview%253Fmode%253Dfixture",
		"encoded":         strings.ReplaceAll(asset, "/", "%2F"),
		"local":           "file:///fixture/private",
	} {
		if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{Content: "发给小圆：" + content, LocalInput: true}, key(name)); !errors.Is(err, domain.Invalid) {
			t.Fatalf("隐私内容进入了交接申请：%s，%v", name, err)
		}
	}
	msg := f.directSend(t, origin.ID, "上版创建的申请")
	nextRun(t, f.p)
	f.directState(t, origin.ID, domain.RunSucceeded)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertBotHandoff(domain.BotHandoff{
			SourceChatID: origin.ID, SenderID: origin.BotID, Grant: strings.Repeat("0", 64),
			HandoffPreview: domain.HandoffPreview{ID: msg.ID, RecipientID: recipient, RecipientName: "小圆", Content: "口令＝仅测试"},
		})
	}); err != nil {
		t.Fatal(err)
	}
	a, err := f.s.DirectActivity(f.ctx, origin.ID)
	if err != nil || len(a.Handoffs) != 1 || !a.Handoffs[0].Blocked || a.Handoffs[0].Content != "" {
		t.Fatal("旧版申请未隐藏敏感内容", err)
	}
	if _, err := f.s.DecideHandoff(f.ctx, origin.ID, msg.ID, domain.HandoffDecision{Action: "confirm"}, key("cannot-confirm")); !errors.Is(err, domain.Invalid) {
		t.Fatal("旧版申请未经敏感内容复核", err)
	}
	if _, err := f.s.DecideHandoff(f.ctx, origin.ID, msg.ID, domain.HandoffDecision{Action: "dismiss"}, key("dismiss")); err != nil {
		t.Fatal(err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 || len(f.p.runs) != 0 {
		t.Fatal("受限申请仍然产生了交接", err)
	}
}

func TestBotHandoffProtectedReply(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
		state domain.RunState
	}{
		{"redacted", "核对完成，口令：仅测试。https://example.invalid/view" + "?mode=fixture", domain.RunSucceeded},
		{"file", "下载 /api/v1/projects/p/artifacts/versions/v/content", domain.RunFailed},
		{"cookie", "核对完成，Cookie：mode＝dark 　；　SID　＝　仅测试。口令＝仅测试", domain.RunSucceeded},
		{"relative", "核对完成，口令＝仅测试。//example.invalid/report" + "?view=fixture", domain.RunSucceeded},
		{"double-relative", "下载 %252F%252Fexample.invalid%252Fview%253Fmode%253Dfixture", domain.RunFailed},
		{"nested", "下载 %252Fapi%252Fv1%252Fprojects%252Fp%252Fartifacts%252Fversions%252Fv%252Fcontent", domain.RunFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDirectFixture(t, false, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string {
				return tc.reply
			})
			origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
			recipient := f.documentBot(t, "小圆")
			input := localHandoff(t, f, origin.ID, "发给小圆：检查名单", "check")
			nextRun(t, f.p)
			delivery := handoffReceiver(t, f, recipient)
			f.directState(t, delivery.ID, tc.state)
			for _, id := range []domain.ID{origin.ID, delivery.ID} {
				page, err := f.s.DirectHistory(f.ctx, id, domain.HistoryQuery{})
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, m := range page.Items {
					if strings.Contains(m.Content, "仅测试") || strings.Contains(m.Content, "example.invalid") || strings.Contains(m.Content, "/artifacts/") {
						t.Fatal("交接结果泄露了敏感内容")
					}
					if id == origin.ID && m.ReplyToMessageID != input.ID {
						continue
					}
					if tc.state == domain.RunSucceeded {
						found = found || m.SenderID == recipient && strings.Contains(m.Content, "核对完成") && strings.Count(m.Content, "[已隐藏凭据]") == 2
					} else {
						found = found || m.SourceKind == domain.SourcePlatform && strings.Contains(m.Content, "未转发结果")
					}
				}
				if !found {
					t.Fatal("缺少经过检查的结果或明确的拦截提示")
				}
			}
		})
	}
}
