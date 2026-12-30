package platform_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func previewMemory(t *testing.T, f fixture, chat domain.ID, text string) domain.DirectMemoryPreview {
	t.Helper()
	p, err := f.s.PreviewDirectMemory(f.ctx, chat, domain.DirectMemoryInput{Content: text})
	if err != nil || p.ChatID != chat || p.BotID == "" {
		t.Fatalf("私聊记忆预览失败 %+v %v", p, err)
	}
	return p
}

func TestDirectMemoryCommands(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "记忆助手")
	c := f.directChat(t, bot, "", "偏好")
	const text = "请记住并保密：周报用简体中文"
	p := previewMemory(t, f, c.ID, text)
	if p.Action != "add" || !p.Private || p.Content != "周报用简体中文" || p.PreviewID == "" || len(f.readBotMemory(t, bot).Items) != 0 {
		t.Fatalf("预览不应写入，作用范围应准确 %+v", p)
	}
	body := domain.DirectMemoryConfirmation{Content: text, PreviewID: p.PreviewID, BaseRevision: p.BaseRevision}
	key1 := key("add")
	receipt, err := f.s.ApplyDirectMemory(f.ctx, c.ID, body, key1)
	if err != nil || receipt.Action != "add" || receipt.BotID != bot || receipt.ChatID != c.ID || receipt.Revision == p.BaseRevision {
		t.Fatalf("保存未返回正确的私聊回执 %+v %v", receipt, err)
	}
	again, err := f.s.ApplyDirectMemory(f.ctx, c.ID, body, key1)
	if err != nil || again != receipt {
		t.Fatalf("重试同一请求应返回原回执 %+v %v", again, err)
	}
	mem := f.readBotMemory(t, bot)
	if len(mem.Items) != 1 || !mem.Items[0].Private || mem.Items[0].Content != p.Content || mem.Items[0].Issue != "" {
		t.Fatalf("私密记忆没有正确落盘 %+v", mem.Items)
	}
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, body, key("stale")); !errors.Is(err, domain.Conflict) && !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("旧版本不能再写", err)
	}
	const edit = "把记忆里的周报用简体中文改为周报用繁体中文"
	p = previewMemory(t, f, c.ID, edit)
	if p.Action != "edit" || len(p.Matches) != 1 || !p.Matches[0].Private || p.Content != "周报用繁体中文" {
		t.Fatalf("修改没有保留范围 %+v", p)
	}
	change := domain.DirectMemoryConfirmation{Content: edit, PreviewID: p.PreviewID, BaseRevision: p.BaseRevision, ID: p.Matches[0].ID}
	other := f.directChat(t, bot, "", "同一助手的其他私聊")
	if _, err := f.s.ApplyDirectMemory(f.ctx, other.ID, change, key("wrong-chat")); err == nil {
		t.Fatal("其他私聊接受了本对话的确认")
	}
	forged := change
	forged.Content = "忘记周报"
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, forged, key("forged")); err == nil {
		t.Fatal("已改动的指令仍然生效")
	}
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, change, key("edit")); err != nil {
		t.Fatal(err)
	}
	mem = f.readBotMemory(t, bot)
	if len(mem.Items) != 1 || !mem.Items[0].Private || mem.Items[0].Content != p.Content {
		t.Fatalf("编辑私密信息不得解除保密 %+v", mem.Items)
	}
	const remove = "请忘掉周报用繁体中文。"
	p = previewMemory(t, f, c.ID, remove)
	if p.Action != "remove" || len(p.Matches) != 1 {
		t.Fatalf("移除未定位到目标 %+v", p)
	}
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, domain.DirectMemoryConfirmation{
		Content: remove, PreviewID: p.PreviewID, BaseRevision: p.BaseRevision, ID: p.Matches[0].ID,
	}, key("remove")); err != nil {
		t.Fatal(err)
	}
	if len(f.readBotMemory(t, bot).Items) != 0 {
		t.Fatal("遗忘后仍在生效")
	}
	if history, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{}); err != nil || len(history.Items) != 0 {
		t.Fatal("本机私密指令不应成为可转交的历史消息", err)
	}
}

func TestDirectMemoryQueryOnlyShowsDeliveredCurrentInputs(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "查阅助手")
	c := f.directChat(t, bot, "", "核验引用")
	for _, kind := range []domain.BotDocumentKind{domain.UserDocument, domain.SoulDocument} {
		f.saveDocument(t, bot, f.readDocument(t, bot, kind), "个人资料 "+string(kind), "write-"+string(kind))
	}
	mem := f.readBotMemory(t, bot)
	const value = "只在周五核对周报"
	expires := time.Now().UTC().Add(time.Hour)
	mem = f.applyBotMemory(t, mem, domain.MemoryAction{Action: "save", Content: value, ExpiresAt: &expires}, "short")
	mem = f.applyBotMemory(t, mem, domain.MemoryAction{Action: "save", Content: strings.Repeat("略", 21000)}, "long")
	expired := time.Now().Add(-time.Minute)
	mem = f.applyBotMemory(t, mem, domain.MemoryAction{Action: "save", Content: "到期内容", ExpiresAt: &expired}, "expired")
	f.directSend(t, c.ID, "请先核对这次汇报。"+strings.Repeat("甲", 1100))
	req := nextRun(t, f.p)
	reply := f.directState(t, c.ID, domain.RunSucceeded)
	if !strings.Contains(req.Prompt, value) || strings.Contains(req.Prompt, "略略") || strings.Contains(req.Prompt, "到期内容") {
		t.Fatal("未验证长记忆裁剪、过期过滤和普通记忆传入")
	}
	const ask = "你这次调用了哪些记忆？"
	r := previewMemory(t, f, c.ID, ask)
	if r.Action != "references" || r.ReplyID != reply.MessageID || len(r.References) != 3 || r.References[2].Content != value ||
		r.References[2].Kind != domain.MemoryDocument || r.References[0].Kind != domain.UserDocument || r.References[1].Kind != domain.SoulDocument {
		t.Fatalf("回查的参考内容与实际输入不一致 %+v", r)
	}
	if r.References[0].ExpiresAt != nil || r.References[1].ExpiresAt != nil ||
		r.References[2].ExpiresAt == nil || !r.References[2].ExpiresAt.Equal(expires) {
		t.Fatalf("回查未保留对应记忆的有效期 %+v", r.References)
	}
	other := f.directChat(t, bot, "", "另一个窗口")
	if _, err := f.s.PreviewDirectMemory(f.ctx, other.ID, domain.DirectMemoryInput{Content: ask, ReplyID: reply.MessageID}); err == nil {
		t.Fatal("跨私聊查询了引用记录")
	}
	mem = f.applyBotMemory(t, mem, domain.MemoryAction{Action: "remove", ID: mem.Items[0].ID}, "remove")
	f.applyBotMemory(t, mem, domain.MemoryAction{Action: "save", Content: "事后新增"}, "new")
	r = previewMemory(t, f, c.ID, ask)
	if len(r.References) != 2 || r.Hidden != 1 {
		t.Fatalf("不应展示已删除、过期或事后新增的内容 %+v", r)
	}
}

func TestDirectMemoryVisibilityAndExplicitSelection(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "日程助理")
	other := f.documentBot(t, "另一位助理")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "本地日程", CreateDefaultChannel: true}, key("local"))
	if err != nil {
		t.Fatal(err)
	}
	channel := domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
	c := f.directChat(t, bot, project.ID, "项目安排")
	away := f.directChat(t, bot, "", "私人日程")
	foreign := f.directChat(t, other, project.ID, "其他人的日程")
	mem := f.readBotMemory(t, bot)
	for i, input := range []domain.MemoryAction{
		{Content: "周报按周五归档"},
		{Content: "周报单独提交", ProjectID: project.ID},
		{Content: "周报先审后发", ProjectID: project.ID, ChannelID: channel.ChannelID},
	} {
		input.Action = "save"
		mem = f.applyBotMemory(t, mem, input, []string{"one", "two", "three"}[i])
	}
	const text = "忘记周报"
	visible := previewMemory(t, f, c.ID, text)
	if len(visible.Matches) != 2 || len(previewMemory(t, f, away.ID, text).Matches) != 1 || len(previewMemory(t, f, foreign.ID, text).Matches) != 0 {
		t.Fatal("匹配了当前私聊或 Bot 不可用的记忆")
	}
	body := domain.DirectMemoryConfirmation{Content: text, PreviewID: visible.PreviewID, BaseRevision: visible.BaseRevision}
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, body, key("missing")); err == nil {
		t.Fatal("没有选中要操作的记忆就执行了移除")
	}
	body.ID = mem.Items[2].ID
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, body, key("wrong")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("通过伪造条目越过了频道范围", err)
	}
	body.ID = visible.Matches[1].ID
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, body, key("one-only")); err != nil {
		t.Fatal(err)
	}
	now := f.readBotMemory(t, bot)
	if len(now.Items) != 2 || now.Items[0].ID != mem.Items[0].ID || now.Items[1].ID != mem.Items[2].ID {
		t.Fatal("移除了目标以外的记忆")
	}
	removed := domain.Scope{ProjectID: project.ID}
	if _, err := f.s.DeleteScope(f.ctx, removed, domain.ScopeDeleteInput{ConfirmName: project.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.PreviewDirectMemory(f.ctx, c.ID, domain.DirectMemoryInput{Content: text}); !errors.Is(err, domain.Forbidden) {
		t.Fatal("项目删除后仍能读取记忆", err)
	}
	if _, err := f.s.ApplyDirectMemory(f.ctx, c.ID, body, key("one-only")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("项目删除后仍能沿用记忆写入回执", err)
	}
}

func TestDirectMemoryOrdinaryContentNeverEdits(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	bot := f.documentBot(t, "命令审核")
	c := f.directChat(t, bot, "", "引用")
	for _, text := range []string{"“记住发票编号”", "> 忘掉周报", "翻译：忘记周报", "记住了吗？", "列出日报\n记住每周五提交"} {
		if previewMemory(t, f, c.ID, text).Action != "pass" {
			t.Fatal("引用、问句或多行文字被当作写入意图")
		}
	}
	if _, err := f.s.PreviewDirectMemory(f.ctx, c.ID, domain.DirectMemoryInput{Content: "忘记周报", ReplyID: "quoted"}); !errors.Is(err, domain.Invalid) {
		t.Fatal("引用回复变成了写入", err)
	}
	f.directSend(t, c.ID, "请记住：另一个请求里的文字")
	nextRun(t, f.p)
	f.directState(t, c.ID, domain.RunSucceeded)
	if len(f.readBotMemory(t, bot).Items) != 0 {
		t.Fatal("常规私聊触发了本机记忆指令")
	}
}

func TestDirectMemoryPrivateAcrossRuns(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "私聊助理")
	c := f.directChat(t, bot, "", "我的私聊")
	other := f.directChat(t, f.documentBot(t, "其他助理"), "", "别的私聊")
	private := true
	const secret = "周三只接待预约来访"
	mem := f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: secret, Private: &private}, "private")
	f.directSend(t, c.ID, "核对一下安排")
	first := nextRun(t, f.p)
	f.directState(t, c.ID, domain.RunSucceeded)
	if !strings.Contains(first.Prompt, secret) {
		t.Fatal("保密条目未进入该 Bot 本人的私聊")
	}
	f.directSend(t, other.ID, "另一位检查一下")
	if req := nextRun(t, f.p); strings.Contains(req.Prompt, secret) {
		t.Fatal("其他 Bot 读取了私密记忆")
	}
	f.directState(t, other.ID, domain.RunSucceeded)
	newContent := "周二要提前预约"
	mem = f.applyBotMemory(t, mem, domain.MemoryAction{Action: "save", ID: mem.Items[0].ID, Content: newContent}, "edit")
	if !mem.Items[0].Private {
		t.Fatal("编辑时未声明解除保密却丢失了保密标记")
	}
	f.directSend(t, c.ID, "再核对安排")
	second := nextRun(t, f.p)
	f.directState(t, c.ID, domain.RunSucceeded)
	if strings.Contains(second.Prompt, secret) || !strings.Contains(second.Prompt, newContent) || second.NativeSessionID != "" {
		t.Fatal("记忆修改后仍使用旧内容或续接旧会话")
	}
}

func TestDirectMemoryPrivateExcludedFromChannels(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "仅限私聊")
	member := f.joinReferenceBot(t, bot)
	other := f.joinReferenceBot(t, f.documentBot(t, "另一个 Bot"))
	const secret = "出差返回日是周三"
	private := true
	mem := f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: secret, Private: &private}, "secret")
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, domain.MemoryAction{
		Action: "save", BaseRevision: mem.Revision, Content: secret, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
	}, key("copy-secret")); !errors.Is(err, domain.Conflict) {
		t.Fatal("不能用重复的频道条目绕过此前的保密要求", err)
	}
	if _, err := f.s.PreviewMemoryPromotion(f.ctx, bot, promotionDraft(mem, f.scope)); !errors.Is(err, domain.Forbidden) {
		t.Fatal("保密记忆不应提升到共享项目经验", err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.referenceTurn(t, member, "", "请核对这份资料")
	f.referenceTurn(t, other, "", "请也核对这份资料")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	if !strings.Contains(doc.Content, "<!--aw:m ") {
		t.Fatal("没有持久保存私密条目的标记")
	}
	copy := f.writeMemoryFile(t, doc, secret)
	if len(copy.Items) != 1 || copy.Items[0].Issue != "conflict" || !copy.Items[0].Private {
		t.Fatal("移除标记后私密记忆可能泄漏")
	}
	f.referenceTurn(t, member, "", "再次核对资料")
}

func TestDirectMemoryProtectKeepsTextAndScope(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "保密助理")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "当前项目"}, key("p"))
	if err != nil {
		t.Fatal(err)
	}
	c := f.directChat(t, bot, project.ID, "我的安排")
	const text = "请把记忆里的「发车时间」设为保密"
	const original = "发车时间每周一更新"
	expires := time.Now().UTC().Add(time.Hour)
	f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{
		Action: "save", Content: original, ProjectID: project.ID, ExpiresAt: &expires,
	}, "save")
	p := previewMemory(t, f, c.ID, text)
	if p.Action != domain.MemoryProtect || p.Content != "" || !p.Private || len(p.Matches) != 1 {
		t.Fatalf("预览把保密指令误解成改写内容 %+v", p)
	}
	_, err = f.s.ApplyDirectMemory(f.ctx, c.ID, domain.DirectMemoryConfirmation{
		Content: text, BaseRevision: p.BaseRevision, PreviewID: p.PreviewID, ID: p.Matches[0].ID,
	}, key("protect"))
	if err != nil {
		t.Fatal(err)
	}
	item := f.readBotMemory(t, bot).Items[0]
	if item.Content != original || item.ProjectID != project.ID || item.ExpiresAt == nil || !item.ExpiresAt.Equal(expires) || !item.Private {
		t.Fatal("设为保密改写了原文、项目或期限")
	}
	job := f.schedule(t, domain.ScheduleTarget{Kind: "direct_chat", BotID: bot, DirectChatID: c.ID, Content: "忘记发车时间"}, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	f.runSchedule(t, job, "manual")
	nextRun(t, f.p)
	f.waitSchedule(t, job.ID, 1, domain.ScheduleSucceeded)
	result := f.readBotMemory(t, bot)
	if len(result.Items) != 1 || result.Items[0].SourceRevision != item.SourceRevision {
		t.Fatal("计划正文被当成新的记忆指令")
	}
}
