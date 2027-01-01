package platform_test

import (
	"context"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

type unstartedDirectDriver struct{ *directTestDriver }

func (d unstartedDirectDriver) Run(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	if strings.Contains(req.Prompt, "未启动的输入") {
		return domain.ExecutionReceipt{State: domain.RunNotStarted}, domain.Unavailable
	}
	return d.directTestDriver.Run(ctx, req, emit)
}

func TestDirectContinuationAfterLaunchFailure(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	d := f.executor.(*directTestDriver)
	d.finish = func(req domain.RunRequest, r *domain.ExecutionReceipt) error {
		if strings.Contains(req.Prompt, "已接受的失败输入") {
			r.State = domain.RunFailed
		}
		return nil
	}
	f.executor = unstartedDirectDriver{d}
	f = restartDirectFixture(t, f)
	chat := f.directChat(t, f.documentBot(t, "会话助手"), "", "启动失败")
	f.directSend(t, chat.ID, "已交付的输入")
	first := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	f.directSend(t, chat.ID, "未启动的输入")
	f.directState(t, chat.ID, domain.RunFailed)
	f = restartDirectFixture(t, f)
	f.directSend(t, chat.ID, "正常续接")
	next := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if next.SessionID != first.SessionID || next.PromptCacheKey != first.PromptCacheKey || next.NativeSessionID != "native-"+string(first.SessionID) ||
		strings.Contains(next.Prompt, "已交付的输入") || strings.Contains(next.Prompt, "未启动的输入") || !strings.Contains(next.Prompt, "正常续接") {
		t.Fatal("未启动的私聊丢失原生会话或重放了旧输入")
	}
	f.directSend(t, chat.ID, "已接受的失败输入")
	nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunFailed)
	f.directSend(t, chat.ID, "重新开始")
	fresh := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if fresh.SessionID == first.SessionID || fresh.PromptCacheKey == first.PromptCacheKey || fresh.NativeSessionID != "" ||
		!strings.Contains(fresh.Prompt, "已交付的输入") || !strings.Contains(fresh.Prompt, "正常续接") ||
		strings.Contains(fresh.Prompt, "未启动的输入") || strings.Contains(fresh.Prompt, "已接受的失败输入") {
		t.Fatal("已接受的失败轮次未重建会话或混入失败输入")
	}
}

func TestDirectContinuationTracksContactMode(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	chat := f.directChat(t, f.documentBot(t, "联络助手"), "", "权限变化")
	send := func(text string) domain.RunRequest {
		t.Helper()
		f.directSend(t, chat.ID, text)
		req := nextRun(t, f.p)
		f.directState(t, chat.ID, domain.RunSucceeded)
		return req
	}
	first := send("原始输入")
	off := false
	if _, err := f.s.SetBotMessaging(f.ctx, domain.BotMessagingInput{Enabled: &off}, key("off")); err != nil {
		t.Fatal(err)
	}
	denied := send("禁用后")
	if denied.NativeSessionID != "" || denied.SessionID == first.SessionID || !strings.Contains(denied.Prompt, "原始输入") ||
		!strings.Contains(denied.SystemPrompt, "Private contact with other bots is disabled") {
		t.Fatal("禁用私聊联络后沿用旧会话、遗漏历史或未更新指令")
	}
	localHandoff(t, f, chat.ID, "联系其他 Bot 前先问我", "ask")
	unchanged := send("保持禁用")
	if unchanged.NativeSessionID == "" || unchanged.SessionID != denied.SessionID || unchanged.SystemPrompt != denied.SystemPrompt {
		t.Fatal("工作区仍禁用私聊联络时误轮换了会话")
	}
	on := true
	if _, err := f.s.SetBotMessaging(f.ctx, domain.BotMessagingInput{Enabled: &on, Version: 1}, key("on")); err != nil {
		t.Fatal(err)
	}
	ask := send("启用后")
	if ask.NativeSessionID != "" || ask.SessionID == denied.SessionID || !strings.Contains(ask.SystemPrompt, "a separate confirmation") {
		t.Fatal("启用私聊联络后未切换到每次确认的会话")
	}
}

func TestDirectContinuationRevokedAtLaunch(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	chat := f.directChat(t, f.documentBot(t, "联络助手"), "", "启动前变更")
	f.directSend(t, chat.ID, "上一轮")
	first := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	driver := f.executor.(*directTestDriver)
	driver.before = func() {
		off := false
		if _, err := f.s.SetBotMessaging(f.ctx, domain.BotMessagingInput{Enabled: &off}, key("off")); err != nil {
			t.Error(err)
		}
	}
	f.directSend(t, chat.ID, "检查启动授权")
	f.directState(t, chat.ID, domain.RunFailed)
	if len(f.p.runs) != 0 {
		t.Fatal("已失效的私聊联络指令越过启动检查")
	}
	driver.before = nil
	on := true
	if _, err := f.s.SetBotMessaging(f.ctx, domain.BotMessagingInput{Enabled: &on, Version: 1}, key("on")); err != nil {
		t.Fatal(err)
	}
	f.directSend(t, chat.ID, "恢复联络")
	fresh := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if fresh.SessionID == first.SessionID || fresh.NativeSessionID != "" || !strings.Contains(fresh.Prompt, "上一轮") || strings.Contains(fresh.Prompt, "检查启动授权") {
		t.Fatal("启动时已观测到进程，不能复用其会话或重放失败输入")
	}
}

func TestDirectContinuationProtectsPrivateReferences(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "校对助手")
	chat := f.directChat(t, bot, "", "私聊资料")
	send := func(text string) domain.RunRequest {
		t.Helper()
		f.directSend(t, chat.ID, text)
		req := nextRun(t, f.p)
		f.directState(t, chat.ID, domain.RunSucceeded)
		return req
	}
	first := send("第一轮")
	if strings.Contains(first.SystemPrompt, "bot_references") || strings.Contains(first.SystemPrompt, "turn_instructions") ||
		strings.Count(first.SystemPrompt, "Answers to work questions do not authorize operations.") != 1 {
		t.Fatal("普通私聊携带了无关说明，或提问授权规则缺失或重复")
	}
	const secret = "私聊专用的语气偏好"
	doc := f.saveDocument(t, bot, f.readDocument(t, bot, domain.SoulDocument), secret+strings.Repeat("甲", 3000), "add")
	withRef := send("第二轮")
	if withRef.SessionID == first.SessionID || withRef.NativeSessionID != "" || !strings.Contains(withRef.Prompt, secret) ||
		strings.Contains(withRef.SystemPrompt, secret) || !strings.Contains(withRef.SystemPrompt, "bot_references as private data for this turn only") {
		t.Fatal("新增私聊资料后未轮换会话或未隔离私密内容")
	}
	omitted := send(strings.Repeat("乙", 20000))
	if omitted.SessionID != withRef.SessionID || omitted.NativeSessionID == "" || strings.Contains(omitted.Prompt, "bot_references") ||
		omitted.SystemPrompt != withRef.SystemPrompt {
		t.Fatal("本轮放不下资料时，续接会话仍需保留隐私规则")
	}
	f.saveDocument(t, bot, doc, "", "clear")
	cleared := send("清空后")
	if cleared.SessionID == withRef.SessionID || cleared.NativeSessionID != "" || strings.Contains(cleared.Prompt, secret) ||
		cleared.SystemPrompt != first.SystemPrompt {
		t.Fatal("清空资料后未轮换会话或仍携带私聊资料")
	}
}
