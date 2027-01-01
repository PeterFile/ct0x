package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

func handoffRequest(t *testing.T, server *http.Server, method, path, k string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw bytes.Buffer
	if err := json.NewEncoder(&raw).Encode(body); err != nil {
		t.Fatal(err)
	}
	base := "http://" + server.Addr
	req := httptest.NewRequest(method, base+path, &raw)
	req.Header.Set("Origin", base)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", k)
	out := httptest.NewRecorder()
	server.Handler.ServeHTTP(out, req)
	return out
}

func TestBotHandoffDirectDeliveryAndReturn(t *testing.T) {
	const result = "校对完成，遗漏了第三行"
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if req.SingleUse {
			return result
		}
		return "普通回复"
	})
	sender, recipient := f.documentBot(t, "小云"), f.documentBot(t, "小圆")
	chat := f.directChat(t, sender, "", "周报")
	f.saveDocument(t, recipient, f.readDocument(t, recipient, domain.MemoryDocument), "只在个人私聊使用的内部代号", "private")
	f.directSend(t, chat.ID, "不能交接的早期对话")
	first := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	server := libraryAPI(t, f)
	const command = "发给小圆：请核对周报名单"
	send := func() domain.MessageResult {
		return libraryResponse[domain.MessageResult](t, handoffRequest(t, server, http.MethodPost,
			"/api/v1/direct-chats/"+string(chat.ID)+"/messages", "dispatch", domain.DirectMessageInput{Content: command}), http.StatusCreated)
	}
	sent := send()
	delivered := nextRun(t, f.p)
	if !delivered.SingleUse || delivered.NativeSessionID != "" || delivered.SessionID == first.SessionID || delivered.CWD == first.CWD ||
		delivered.MCPURL != "" || delivered.OpenQuestion != nil || delivered.Boundary == nil || delivered.NetworkMode != first.NetworkMode ||
		!strings.Contains(delivered.Prompt, "请核对周报名单") || strings.Contains(delivered.Prompt, "内部代号") || strings.Contains(delivered.Prompt, "早期对话") {
		t.Fatal("交接未在只含指定任务的独立接收会话中执行")
	}
	if sent.Message.DirectChatID != chat.ID || sent.Message.SourceKind != domain.SourceUser || sent.Message.ID != send().Message.ID {
		t.Fatal("重试交接未保留同一条原始用户消息")
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 2 {
		t.Fatalf("未出现独立接收会话 %d %v", len(chats.Items), err)
	}
	var received domain.ID
	for _, item := range chats.Items {
		if item.BotID == recipient {
			received = item.ID
		}
	}
	f.directState(t, received, domain.RunSucceeded)
	if record := handoffReceiver(t, f, recipient); record.Unread != 0 || record.FirstUnreadMessageID != "" {
		t.Fatal("一次交接产生了两组未读提醒")
	}
	for _, id := range []domain.ID{chat.ID, received} {
		history, err := f.s.DirectHistory(f.ctx, id, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		replies := 0
		for _, m := range history.Items {
			if id == received && (m.SourceKind == domain.SourceUser || strings.Contains(m.Content, "早期对话")) {
				t.Fatal("接收会话伪造了用户来源或泄露了另一个私聊")
			}
			if m.Content == result && m.SourceKind == domain.SourceMember && m.SenderID == recipient {
				replies++
			}
		}
		if replies != 1 {
			t.Fatalf("实际答复数量 %d", replies)
		}
	}
	primary, err := f.s.OpenPrimaryChat(f.ctx, recipient, key("primary"))
	if err != nil || primary.ID == received {
		t.Fatal("后台交接取代了收件方的主聊")
	}
	if _, err := f.s.SendDirectMessage(f.ctx, received, domain.DirectMessageInput{Content: "重放"}, key("replay")); err == nil {
		t.Fatal("后台交接会话允许直接写入")
	}
	f.directSend(t, chat.ID, "校对结果如何")
	next := nextRun(t, f.p)
	if !strings.Contains(next.Prompt, result) || next.SingleUse {
		t.Fatal("原聊天看不到交接结果，或重复唤醒接收 Bot")
	}
	f.directState(t, chat.ID, domain.RunSucceeded)
}

func localHandoff(t *testing.T, f fixture, chat domain.ID, text, nonce string) domain.Message {
	t.Helper()
	sent, err := f.s.SendDirectMessage(f.ctx, chat, domain.DirectMessageInput{Content: text, LocalInput: true}, key(nonce))
	if err != nil {
		t.Fatal(err)
	}
	return sent.Message
}

func rejectRepeatedHandoff(t *testing.T, f fixture, chat domain.ID, text string) {
	t.Helper()
	_, err := f.s.SendDirectMessage(f.ctx, chat, domain.DirectMessageInput{Content: text, LocalInput: true}, key("retry-with-new-key"))
	if !errors.Is(err, domain.Conflict) {
		t.Fatal("未决交接可以换键再次发送", err)
	}
}

func handoffReceiver(t *testing.T, f fixture, bot domain.ID) domain.DirectChat {
	t.Helper()
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, chat := range chats.Items {
		if chat.BotID == bot && chat.Handoff {
			return chat
		}
	}
	t.Fatal("找不到独立交接会话")
	return domain.DirectChat{}
}

func TestBotHandoffAskAndDismiss(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	sender, recipient := f.documentBot(t, "小云"), f.documentBot(t, "小圆")
	origin := f.directChat(t, sender, "", "原聊")
	other := f.directChat(t, sender, "", "同一 Bot 的其他私聊")
	localHandoff(t, f, origin.ID, "记住，不要私下联系其他 Bot，先问我。", "ask")
	f = restartDirectFixture(t, f)
	req := localHandoff(t, f, other.ID, "@小圆 请核对", "ask-message")
	rejectRepeatedHandoff(t, f, other.ID, "发给小圆：请核对")
	activity, err := f.s.DirectActivity(f.ctx, other.ID)
	if err != nil || len(activity.Handoffs) != 1 || activity.Handoffs[0].ID != req.ID ||
		activity.Handoffs[0].RecipientID != recipient || activity.Handoffs[0].Content != "请核对" {
		t.Fatal("跨聊规则没有保留或待确认内容有误", err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 2 {
		t.Fatal("确认前创建了交接会话")
	}
	confirm := domain.HandoffDecision{Action: "confirm"}
	deny := domain.HandoffDecision{Action: "dismiss"}
	if _, err := f.s.DecideHandoff(f.ctx, origin.ID, req.ID, confirm, key("cross-chat")); err == nil {
		t.Fatal("能从其他私聊确认交接")
	}
	server := libraryAPI(t, f)
	path := "/api/v1/direct-chats/" + string(other.ID) + "/handoffs/" + string(req.ID)
	if response := libraryRequest(t, server, "POST", path, "missing-origin", "", confirm); response.Code != http.StatusForbidden {
		t.Fatal("缺少本机请求来源仍能确认")
	}
	if response := handoffRequest(t, server, "POST", path, "tamper", map[string]string{"action": "confirm", "content": "改成别的任务"}); response.Code != http.StatusBadRequest {
		t.Fatal("同意时允许改写任务")
	}
	first := libraryResponse[domain.HandoffReceipt](t, handoffRequest(t, server, "POST", path, "approve", confirm), http.StatusOK)
	if first.ID != req.ID || first.State != domain.HandoffSent ||
		libraryResponse[domain.HandoffReceipt](t, handoffRequest(t, server, "POST", path, "approve", confirm), http.StatusOK) != first {
		t.Fatal("审批重试没有返回同一个回执")
	}
	if _, err := f.s.DecideHandoff(f.ctx, other.ID, req.ID, confirm, key("approve-again")); err == nil {
		t.Fatal("换键后重复审批")
	}
	if _, err := f.s.DecideHandoff(f.ctx, other.ID, req.ID, deny, key("deny-late")); err == nil {
		t.Fatal("已发出的交接可以回写为拒绝")
	}
	run := nextRun(t, f.p)
	if !run.SingleUse || !strings.Contains(run.Prompt, "请核对") {
		t.Fatal("审批没有唤醒正确的接收方")
	}
	delivery := handoffReceiver(t, f, recipient)
	f.directState(t, delivery.ID, domain.RunSucceeded)
	again := localHandoff(t, f, other.ID, "发给小圆：继续核对", "ask-again")
	if reply, err := f.s.DecideHandoff(f.ctx, other.ID, again.ID, deny, key("deny")); err != nil || reply.State != domain.HandoffDismissed {
		t.Fatalf("无法取消第二次交接 %v", err)
	}
	if _, err := f.s.DecideHandoff(f.ctx, other.ID, again.ID, confirm, key("resend")); err == nil {
		t.Fatal("取消后仍能发送")
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 3 {
		t.Fatal("一次确认唤醒了多个任务")
	}
}

func TestBotHandoffCurrentConsentOnly(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	sender, recipient := f.documentBot(t, "小云"), f.documentBot(t, "小圆")
	origin := f.directChat(t, sender, "", "原聊")
	localHandoff(t, f, origin.ID, "联系其他 Bot 前先问我", "ask")
	req := localHandoff(t, f, origin.ID, "发给小圆：请核对", "ask-message")
	server := libraryAPI(t, f)
	const path = "/api/v1/me/bot-messaging"
	current := libraryResponse[domain.BotMessaging](t, libraryRequest(t, server, "GET", path, "", "", nil), http.StatusOK)
	if !current.Enabled {
		t.Fatal("初始工作区不允许用户明确发起交接")
	}
	disable := domain.BotMessaging{Enabled: false, Version: current.Version}
	if r := libraryRequest(t, server, "PUT", path, "no-origin", "", disable); r.Code != http.StatusForbidden {
		t.Fatal("允许来自非工作区的修改")
	}
	if r := libraryRequest(t, server, "GET", path, "", "member", nil); r.Code != http.StatusForbidden {
		t.Fatal("成员能读取本机管理设置")
	}
	disabled := libraryResponse[domain.BotMessaging](t, handoffRequest(t, server, "PUT", path, "off", disable), http.StatusOK)
	if disabled.Enabled || disabled.Version != current.Version+1 {
		t.Fatal("关闭开关没有返回新版本")
	}
	if r := handoffRequest(t, server, "PUT", path, "stale", disable); r.Code != http.StatusConflict {
		t.Fatal("过期配置可以覆盖新版本")
	}
	confirm := domain.HandoffDecision{Action: "confirm"}
	if _, err := f.s.DecideHandoff(f.ctx, origin.ID, req.ID, confirm, key("consent")); err == nil {
		t.Fatal("工作区关闭后仍能确认交接")
	}
	libraryResponse[domain.BotMessaging](t, handoffRequest(t, server, "PUT", path, "on",
		domain.BotMessaging{Enabled: true, Version: disabled.Version}), http.StatusOK)
	if _, err := f.s.DecideHandoff(f.ctx, origin.ID, req.ID, confirm, key("restore")); err == nil {
		t.Fatal("全局设置恢复后复用了旧授权")
	}
	stale := localHandoff(t, f, origin.ID, "发给小圆：新申请", "next")
	_, err := f.s.SaveBot(f.ctx, recipient, domain.BotInput{Name: "小圆", Role: "助理", ProviderID: "test"}, key("change-role"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideHandoff(f.ctx, origin.ID, stale.ID, confirm, key("changed-target")); err == nil {
		t.Fatal("角色变化后复用了旧授权")
	}
	localHandoff(t, f, origin.ID, "禁止联系其他 Bot", "deny")
	if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{LocalInput: true, Content: "@小圆 再问一次"}, key("denied")); err == nil {
		t.Fatal("禁止后仍能联系接收 Bot")
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 {
		t.Fatal("失效的交接产生了收件会话")
	}
}

func TestBotHandoffRejectsImpliedPermissionAndSecrets(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	f.documentBot(t, "小圆")
	const text = "发给小圆：请核对"
	old := f.directSend(t, origin.ID, text)
	nextRun(t, f.p)
	f.directState(t, origin.ID, domain.RunSucceeded)
	for name, input := range map[string]domain.DirectMessageInput{
		"quote":           {LocalInput: true, Content: text, ReplyToMessageID: old.ID},
		"mention-quote":   {LocalInput: true, Content: "@小圆\n> 核对名单"},
		"multiline-quote": {LocalInput: true, Content: "发给小圆：\n> 核对名单"},
		"inline-quote":    {LocalInput: true, Content: "发给小圆：> 核对名单"},
		"explain":         {LocalInput: true, Content: "@小圆 核对名单，这句话是什么意思？"},
		"reported":        {LocalInput: true, Content: "@小圆 说过“核对名单”"},
		"attributed":      {LocalInput: true, Content: "@小圆 说：核对名单"},
		"quoted-text":     {LocalInput: true, Content: "“发给小圆：请核对”"},
		"comment":         {LocalInput: true, Content: "> 发给小圆：请核对"},
		"negation":        {LocalInput: true, Content: "不要发给小圆：请核对"},
		"example":         {LocalInput: true, Content: "请解释这句话\n发给小圆：请核对"},
	} {
		if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, input, key(name)); err != nil {
			t.Fatal(err)
		}
		if req := nextRun(t, f.p); req.SingleUse {
			t.Fatalf("%s 触发了交接", name)
		}
		f.directState(t, origin.ID, domain.RunSucceeded)
	}
	for name, text := range map[string]string{
		"secret":  "发给小圆：password=fixture-only",
		"missing": "发给谁：请核对",
		"self":    "@小云 再问一次",
	} {
		if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{LocalInput: true, Content: text}, key(name)); err == nil {
			t.Fatalf("未拒绝 %s", name)
		}
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 {
		t.Fatal("非授权源触发了交接")
	}
}

func TestBotHandoffRequiresUnconditionalRequest(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	recipient := f.documentBot(t, "小圆")
	for name, content := range map[string]string{
		"hold":        "发给小圆：核对一遍，但先别发",
		"example":     "发给小圆：这只是一句示例，别执行",
		"quote":       "给小圆发消息：核对名单。这是我转述的原话。",
		"pending":     "@小圆 核对名单，等我批准再发送",
		"conditional": "发给小圆：核对名单，如果我同意才能发",
		"ask":         "交给小圆：整理清单，发送前先问我",
		"proxy":       "发给小圆：核对名单，替我确认发送",
		"withdraw":    "发给小圆：核对名单，取消这次交接",
		"deferred":    "@小圆 Review the list, but do not send it yet",
	} {
		if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{Content: content, LocalInput: true}, key(name)); !errors.Is(err, domain.Invalid) {
			t.Fatalf("不明确的交接未被拦截：%s，%v", name, err)
		}
	}
	localHandoff(t, f, origin.ID, "联系其他 Bot 前先问我", "ask-first")
	if _, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{Content: "发给小圆：核对名单，暂时别发", LocalInput: true}, key("held")); !errors.Is(err, domain.Invalid) {
		t.Fatal("已要求先问仍接受了含有暂缓指令的消息")
	}
	if activity, err := f.s.DirectActivity(f.ctx, origin.ID); err != nil || len(activity.Handoffs) != 0 {
		t.Fatal("不明确的消息产生了可执行的交接申请", err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 {
		t.Fatal("不明确的消息触发了私下交接", err)
	}
	localHandoff(t, f, origin.ID, "允许联系其他 Bot", "allow")
	const task = "请核对名单，不要改数据。明天能完成吗？"
	localHandoff(t, f, origin.ID, "发给小圆："+task, "explicit")
	if req := nextRun(t, f.p); !req.SingleUse || !strings.Contains(req.Prompt, task) {
		t.Fatal("明确的交接没有按原文单次发送")
	}
	f.directState(t, handoffReceiver(t, f, recipient).ID, domain.RunSucceeded)
}

func TestBotHandoffRevokeDuringRun(t *testing.T) {
	release := make(chan struct{})
	f := newDirectFixture(t, false, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "不应串出的草稿"}}); err != nil {
			return ""
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "不得回传的结果"
	})
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	recipient := f.documentBot(t, "小圆")
	input := localHandoff(t, f, origin.ID, "发给小圆：整理数据", "handoff")
	nextRun(t, f.p)
	chat := handoffReceiver(t, f, recipient)
	active := f.directState(t, chat.ID, domain.RunRunning)
	if active.Text != "" {
		t.Fatal("已接受但未核验的草稿被公开")
	}
	rejectRepeatedHandoff(t, f, origin.ID, "@小圆 整理数据")
	localHandoff(t, f, origin.ID, "禁止联系其他 Bot", "revoke")
	close(release)
	f.directState(t, chat.ID, domain.RunFailed)
	notice := f.directNotice(t, origin.ID, input.ID, input.Content)
	if !strings.Contains(notice.Content, "未转发") {
		t.Fatalf("没有明确告知已阻止转发 %s", notice.Content)
	}
	for _, id := range []domain.ID{origin.ID, chat.ID} {
		page, err := f.s.DirectHistory(f.ctx, id, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range page.Items {
			if strings.Contains(m.Content, "不得回传") || strings.Contains(m.Content, "草稿") {
				t.Fatal("撤销后出现收件方回复")
			}
		}
	}
}

func TestBotHandoffUnknownSurvivesRestartAndReconciles(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	driver := f.executor.(*directTestDriver)
	driver.finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error {
		r.State = domain.RunUnknown
		return nil
	}
	origin := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	recipient := f.documentBot(t, "小圆")
	msg := localHandoff(t, f, origin.ID, "@小圆 请核对", "dispatch")
	nextRun(t, f.p)
	chat := handoffReceiver(t, f, recipient)
	unknown := f.directState(t, chat.ID, domain.RunUnknown)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	f.db = reopened
	f = restartDirectFixture(t, f)
	if again := localHandoff(t, f, origin.ID, msg.Content, "dispatch"); again.ID != msg.ID {
		t.Fatal("重启后重试生成了新交接")
	}
	rejectRepeatedHandoff(t, f, origin.ID, "给小圆发消息：请核对")
	if primary, err := f.s.OpenPrimaryChat(f.ctx, recipient, key("primary")); err != nil || primary.ID == chat.ID {
		t.Fatal("重启后交接会话成为主聊")
	}
	receipt, err := f.s.ReconcileDirectChat(f.ctx, chat.ID, domain.DirectReconcileInput{TurnID: unknown.TurnID}, key("review"))
	if err != nil || receipt.State != domain.RunFailed {
		t.Fatal("后台交接无法核对原进程", err)
	}
	f.directNotice(t, origin.ID, msg.ID, msg.Content)
	if len(f.p.runs) != 0 {
		t.Fatal("核对时重发了结果不明的交接")
	}
	localHandoff(t, f, origin.ID, "联系其他 Bot 前先问我", "ask-after-review")
	fresh := localHandoff(t, f, origin.ID, msg.Content, "fresh-after-review")
	current, err := f.s.DirectActivity(f.ctx, origin.ID)
	if err != nil || len(current.Handoffs) != 1 || current.Handoffs[0].ID != fresh.ID || fresh.ID == msg.ID {
		t.Fatal("核对后的新请求没有单独申请授权", err)
	}
}

func TestBotHandoffLocalAdapter(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	adapter := genericEvidenceDescriptor(t, root, "non-interactive", provider.TransportNonInteractive)
	adapter.NoAccount, adapter.Capabilities.Workspace, adapter.Capabilities.Network = true, true, true
	registry := newGenericEvidenceRegistry(t, adapter)
	service, _ := openGenericEvidenceService(t, root, registry)
	f := fixture{ctx: t.Context(), s: service}
	bot := func(name string) domain.ID {
		b, err := service.SaveBot(f.ctx, "", domain.BotInput{Name: name, ProviderID: adapter.ID, Role: "整理报告"}, key("create-"+name))
		if err != nil {
			t.Fatal(err)
		}
		return b.ID
	}
	origin := f.directChat(t, bot("小云"), "", "汇总")
	peer := bot("小圆")
	msg := localHandoff(t, f, origin.ID, "给小圆发消息：请核对", "send")
	receiver := handoffReceiver(t, f, peer)
	f.directState(t, receiver.ID, domain.RunSucceeded)
	history, err := service.DirectHistory(f.ctx, origin.ID, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var found int
	for _, m := range history.Items {
		if m.SourceKind == domain.SourceMember && m.SenderID == peer && m.ReplyToMessageID == msg.ID && m.Content == "离线夹具答复" {
			found++
		}
	}
	if found != 1 || readProviderStatus(t, service).Connectivity != domain.ConnectivityAvailable {
		t.Fatal("本机独立适配器未生成唯一可核验的回传")
	}
}

func TestBotHandoffBudgetAndRoute(t *testing.T) {
	release := make(chan struct{})
	f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "核对已完成"
	})
	f.executor.(*directTestDriver).finish = func(_ domain.RunRequest, receipt *domain.ExecutionReceipt) error {
		receipt.Accounting = &domain.InferenceAccounting{Complete: true, Usage: receipt.Usage,
			Cost: &domain.MonetaryCost{Basis: domain.CostProviderReported, Currency: "USD", Amount: "0.04"}}
		return nil
	}
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "会计"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	origin := f.directChat(t, f.documentBot(t, "小云"), project.ID, "对账")
	peer := f.documentBot(t, "小圆")
	cfg := budgetConfig()
	cfg.Limits = append(cfg.Limits, domain.BudgetLimit{Scope: domain.ProjectBudget, TargetID: project.ID, LimitUSD: .3})
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limits")); err != nil {
		t.Fatal(err)
	}
	account, err := f.s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "test", Label: "交接账号"}, key("account"))
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := f.s.UpdateProviderAccount(f.ctx, account.ID, domain.ProviderAccountUpdate{Revision: 1, Default: &yes}, key("default")); err != nil {
		t.Fatal(err)
	}
	localHandoff(t, f, origin.ID, "请发给小圆：核对收据", "once")
	req := nextRun(t, f.p)
	recipient := handoffReceiver(t, f, peer)
	if recipient.ProjectID != project.ID || req.AccountID != account.ID || req.AccountRevision != 1 ||
		len(req.Boundary.WritableRoots) != 1 || req.AccountHome != req.Boundary.WritableRoots[0] {
		t.Fatal("交接未保留原项目预算范围或没有绑定默认账号目录")
	}
	held, err := f.s.Budgets(f.ctx)
	if err != nil || len(held.Limits) != 2 {
		t.Fatal("缺少交接预算", err)
	}
	for _, limit := range held.Limits {
		if limit.ReservedUSD != .2 {
			t.Fatal("交接没有原子预留工作区和项目预算")
		}
	}
	if _, err = f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{LocalInput: true, Content: "@小圆 再查一次"}, key("another")); err == nil {
		t.Fatal("并发交接绕开预算")
	}
	close(release)
	result := f.directState(t, recipient.ID, domain.RunSucceeded)
	report, err := f.s.Usage(f.ctx, domain.UsageQuery{RunID: result.TurnID})
	if err != nil || len(report.Items) != 1 || report.Items[0].AccountID != account.ID || report.Items[0].BotID != peer ||
		report.Items[0].ProjectID != project.ID || report.Items[0].DirectChatID != recipient.ID || report.Totals.ActualUSD != .04 {
		t.Fatal("交接用量没有唯一归因给收件方及原项目", err)
	}
}

func TestBotHandoffRevokeBeforeLaunch(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	source := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	peer := f.documentBot(t, "小圆")
	change := make(chan error, 1)
	f.executor.(*directTestDriver).before = func() {
		off := false
		_, err := f.s.SetBotMessaging(f.ctx, domain.BotMessagingInput{Enabled: &off}, key("off"))
		change <- err
	}
	msg := localHandoff(t, f, source.ID, "发给小圆：请核对", "once")
	recipient := handoffReceiver(t, f, peer)
	f.directState(t, recipient.ID, domain.RunFailed)
	if err := <-change; err != nil {
		t.Fatal(err)
	}
	if len(f.p.runs) != 0 {
		t.Fatal("服务商在权限撤销后仍收到任务正文")
	}
	f.directNotice(t, source.ID, msg.ID, msg.Content)
}

func TestBotHandoffConcurrentConfirm(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	source := f.directChat(t, f.documentBot(t, "小云"), "", "原聊")
	peer := f.documentBot(t, "小圆")
	localHandoff(t, f, source.ID, "联系其他 Bot 前先问我", "ask")
	msg := localHandoff(t, f, source.ID, "发给小圆：请核对", "once")
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, name := range []string{"one", "two"} {
		go func() {
			<-start
			_, err := f.s.DecideHandoff(f.ctx, source.ID, msg.ID, domain.HandoffDecision{Action: "confirm"}, key(name))
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatalf("并发确认必须只成功一次 %v %v", a, b)
	}
	nextRun(t, f.p)
	f.directState(t, handoffReceiver(t, f, peer).ID, domain.RunSucceeded)
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 2 || len(f.p.runs) != 0 {
		t.Fatal("一次交接产生多个接收任务", err)
	}
}
