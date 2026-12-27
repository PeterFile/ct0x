package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestChatBranchDirectCutoffAndOwnSession(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	old := f.documentBot(t, "原助手")
	bot := f.documentBot(t, "接手助手")
	parent := f.directChat(t, old, "", "来源")
	first := f.directSend(t, parent.ID, "第一问")
	original := nextRun(t, f.p)
	file, err := f.s.UploadDirectAttachment(f.ctx, parent.ID, "海棠.csv", strings.NewReader("源文件内容"), "source-file")
	if err != nil {
		t.Fatal(err)
	}
	url := "/api/v1/direct-chats/" + string(parent.ID) + "/attachments/" + string(file.ID) + "/content"
	second, err := f.s.SendDirectMessage(f.ctx, parent.ID, domain.DirectMessageInput{Content: "第二问\n" + url,
		AttachmentIDs: []domain.ID{file.ID}, ReplyToMessageID: first.ID}, key("second"))
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	nextRun(t, f.p)
	f.directState(t, parent.ID, domain.RunSucceeded)
	src := domain.BranchSource{DirectChatID: parent.ID, MessageID: second.Message.ID}
	child := createChatBranch(t, f, bot, src, "子分支")
	items := inheritedMessages(t, f, child)
	if len(items) != 2 || items[1].Content != "第一问" || items[0].ReplyToMessageID != items[1].ID ||
		!strings.Contains(items[0].Content, file.Name) || strings.Contains(items[0].Content, "/api/") || !strings.Contains(items[0].Content, "附件未带入") {
		t.Fatal("按轮次带入了迟回、遗失引用或暴露了原附件")
	}
	if _, err := f.s.DirectAttachmentContent(f.ctx, child.ID, file.ID); !errors.Is(err, domain.NotFound) {
		t.Fatal("分支可读取源文件", err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, child.ID, domain.DirectMessageInput{Content: "伪造引用", ReplyToMessageID: first.ID}, key("foreign")); !errors.Is(err, domain.NotFound) {
		t.Fatal("分支可直接引用父消息", err)
	}
	req, body := branchRun(t, f, child, "只核对现有问题")
	if len(body.Inherited) != 2 || body.Inherited[0].ID != items[1].ID || body.Inherited[1].ID != items[0].ID ||
		req.NativeSessionID != "" || req.SessionID == original.SessionID || req.PromptCacheKey == original.PromptCacheKey ||
		req.CWD == original.CWD || req.ClaimToken == original.ClaimToken || req.MCPURL != "" || req.MCPToken != "" || req.Boundary == nil ||
		strings.Contains(req.Prompt, "核对完成") || strings.Contains(req.Prompt, "源文件内容") || strings.Contains(req.Prompt, string(file.ID)) ||
		strings.Contains(req.SystemPrompt, "第一问") || !strings.Contains(req.SystemPrompt, "inherited_messages") {
		t.Fatal("未隔离父会话、迟回、旧权限或附件")
	}
	if _, err := os.Stat(filepath.Join(req.CWD, "attachment-"+string(file.ID))); !os.IsNotExist(err) {
		t.Fatal("源文件进入分支工作目录", err)
	}
	resume, body := branchRun(t, f, child, "继续审核")
	if resume.SessionID != req.SessionID || resume.NativeSessionID != "native-"+string(req.SessionID) ||
		len(body.Inherited) != 0 || len(body.Messages) != 1 || strings.Contains(resume.Prompt, "第一问") {
		t.Fatal("续接没有沿用本分支身份，或重复注入了前缀")
	}
	f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: "新审核规则"}, "rotate")
	rotated, body := branchRun(t, f, child, "复核")
	if rotated.SessionID == resume.SessionID || rotated.NativeSessionID != "" || !strings.Contains(rotated.Prompt, "新审核规则") ||
		len(body.Inherited) != 2 || body.Inherited[0].Content != "第一问" || len(body.Messages) != 5 || body.Messages[2].Content != "继续审核" {
		t.Fatal("资料变化后没有换代重建，或历史与本分支轮次混淆")
	}
	prefix := createChatBranch(t, f, old, domain.BranchSource{DirectChatID: child.ID, MessageID: items[1].ID}, "只到第一问")
	if messages := inheritedMessages(t, f, prefix); len(messages) != 1 || messages[0].Content != "第一问" || messages[0].ID == items[1].ID {
		t.Fatal("从继承消息二次分支未独立截断")
	}
	again := createChatBranch(t, f, old, domain.BranchSource{DirectChatID: child.ID, MessageID: body.Messages[1].ID}, "只到首次回复")
	if messages := inheritedMessages(t, f, again); len(messages) != 4 || messages[0].InheritedAuthor != "接手助手" ||
		messages[1].Content != "只核对现有问题" || messages[3].Content != "第一问" {
		t.Fatal("从分支新消息再分支时，作者或历史范围错误")
	}
}

func TestChatBranchNativeQuestionIsStatic(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	bot := f.documentBot(t, "权限助手")
	parent := f.directChat(t, bot, "", "文件核对")
	f.directSend(t, parent.ID, "先询问再执行")
	req := nextRun(t, f.p)
	q := domain.NativeQuestion{Key: "private-key", Text: "执行一次命令 echo private-operation", Permission: true}
	prompt, d := directPromptForTest(t, f, parent.ID, req, q)
	src := domain.BranchSource{DirectChatID: parent.ID, MessageID: d.SourceMessageID}
	child := createChatBranch(t, f, bot, src, "从权限题分支")
	if page, err := f.s.DirectDecisions(f.ctx, child.ID, domain.PageQuery{}); err != nil || len(page.Items) != 0 {
		t.Fatal("复制出了可操作的旧问题", err)
	}
	wrong := domain.AnswerInput{Version: 1, DirectSource: &domain.DirectAnswerSource{DirectChatID: child.ID, MessageID: child.LastMessageID}, Permission: domain.AllowOnce}
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, wrong, key("wrong")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("副本可授权旧命令", err)
	}
	select {
	case <-prompt.Ready:
		t.Fatal("创建分支提前回答了原题")
	case <-f.p.runs:
		t.Fatal("分支创建触发执行")
	default:
	}
	in := domain.AnswerInput{Version: 1, DirectSource: sourceForDirect(d), Permission: domain.AllowOnce}
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, in, key("answer")); err != nil {
		t.Fatal(err)
	}
	awaitNative(t, prompt)
	if answer, err := prompt.Claim(f.ctx); err != nil || answer.Permission != domain.AllowOnce {
		t.Fatal("原题无法正常领取一次性答复", err)
	}
	if err := prompt.Record(f.ctx, domain.NativeReceived); err != nil {
		t.Fatal(err)
	}
	prompt.Close()
	close(release)
	f.directState(t, parent.ID, domain.RunSucceeded)
	late := createChatBranch(t, f, bot, src, "已答后从旧题分支")
	for _, c := range []domain.DirectChat{child, late} {
		items := inheritedMessages(t, f, c)
		if len(items) != 2 || items[0].Content != "CLI 请求确认本次操作" || items[0].InheritedAuthor != "权限助手" {
			t.Fatal("旧题不是静态快照")
		}
		run, body := branchRun(t, f, c, "仅说明现状")
		if len(body.Inherited) != 2 || run.NativeSessionID != "" || run.SessionID == req.SessionID || run.ClaimToken == req.ClaimToken {
			t.Fatal("分支沿用了原生会话或执行身份")
		}
		for _, hidden := range []string{q.Key, "private-operation", "仅允许本次", "allow_once", "核对完成", req.ClaimToken, string(d.ID), string(d.AuthorTurnID)} {
			if strings.Contains(run.Prompt, hidden) {
				t.Fatal("模型获得了后续答复、命令、权限或旧原生回执")
			}
		}
	}
}

func TestChatBranchModelAndAdmission(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	driver := f.executor.(*directTestDriver)
	driver.status.Models = []domain.ProviderModel{{ID: "analysis", ThinkingLevels: []string{"high"}}, {ID: "hidden", IsHidden: true}}
	f = restartDirectFixture(t, f)
	bot := f.documentBot(t, "模型助手")
	parent := f.directChat(t, bot, "", "默认模型")
	msg := f.directSend(t, parent.ID, "换模型前")
	original := nextRun(t, f.p)
	f.directState(t, parent.ID, domain.RunSucceeded)
	src := domain.BranchSource{DirectChatID: parent.ID, MessageID: msg.ID}
	for _, model := range []domain.BotModel{
		{ProviderID: "unknown"}, {ProviderID: "test", Model: "hidden"},
		{ProviderID: "test", Model: "unknown"}, {ProviderID: "test", Model: "analysis", ThinkingLevel: "low"},
	} {
		if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{BotID: bot, Source: src, Model: &model}, key("invalid")); err == nil {
			t.Fatal("允许不可用的服务、模型或思考等级")
		}
	}
	model := domain.BotModel{ProviderID: "test", Model: "analysis", ThinkingLevel: "high"}
	in := domain.BranchInput{BotID: bot, Source: src, Model: &model}
	c, err := f.s.CreateBranch(f.ctx, in, key("select"))
	if err != nil || c.Branch == nil || c.Branch.Model == nil || *c.Branch.Model != model {
		t.Fatal("没有保存本分支的模型选择", err)
	}
	req, _ := branchRun(t, f, c, "使用新模型")
	if req.ProviderID != model.ProviderID || req.Model != model.Model || req.ThinkingLevel != model.ThinkingLevel ||
		req.NativeSessionID != "" || req.SessionID == original.SessionID {
		t.Fatal("分支没有按选择的模型和独立身份运行")
	}
	if saved, err := f.s.Bot(f.ctx, bot); err != nil || saved.Model != "" || saved.ThinkingLevel != "" {
		t.Fatal("基于同一 Bot 建分支改写了原配置", err)
	}
	normal, _ := branchRun(t, f, parent, "返回原模型")
	if normal.Model != "" || normal.SessionID != original.SessionID || normal.NativeSessionID == "" {
		t.Fatal("改变了父会话的模型或原生会话")
	}
	account, err := f.s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "test", Label: "测试账号"}, key("account"))
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := f.s.UpdateProviderAccount(f.ctx, account.ID, domain.ProviderAccountUpdate{Revision: 1, Default: &yes}, key("assign")); err != nil {
		t.Fatal(err)
	}
	switched, _ := branchRun(t, f, c, "新账号")
	if switched.AccountID != account.ID || switched.AccountRevision != 1 || switched.Model != model.Model || switched.NativeSessionID != "" ||
		switched.SessionID == req.SessionID || switched.Boundary == nil || len(switched.Boundary.WritableRoots) != 1 || switched.Boundary.WritableRoots[0] != switched.AccountHome {
		t.Fatal("更换默认账号后沿用了旧身份或未按当前账号限制目录")
	}
	if _, err := f.s.SaveBudgets(f.ctx, budgetConfig(), key("no-price")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateBranch(f.ctx, in, key("select")); !errors.Is(err, domain.Conflict) {
		t.Fatal("旧创建回执绕过当前预算", err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, c.ID, domain.DirectMessageInput{Content: "无对应单价"}, key("no-price")); !errors.Is(err, domain.Conflict) {
		t.Fatal("发送绕过所选模型的预算校验", err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "test", AccountID: account.ID},
			AuthRevision: 1, Status: "ok", UpdatedAt: time.Now().UTC(), Windows: []domain.QuotaWindow{{Key: "primary", UsedPercent: 100}}})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: src, BotID: bot}, key("over-quota")); !errors.Is(err, domain.Conflict) {
		t.Fatal("创建绕过当前账号额度", err)
	}
}

func TestChatBranchRejectsForeignSourceAndRevokedLaunch(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "有权助手")
	own := f.directChat(t, bot, "", "可见聊天")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		foreign := own
		foreign.ID, foreign.OwnerID = "foreign", "other-user"
		if err := tx.InsertDirectChat(foreign); err != nil {
			return err
		}
		input := domain.Message{ID: "foreign-msg", DirectChatID: foreign.ID, SenderID: foreign.OwnerID, SourceKind: domain.SourceUser,
			Content: "其他用户的消息", CreatedAt: own.CreatedAt}
		if _, err := tx.InsertDirectMessage(input); err != nil {
			return err
		}
		if err := tx.InsertExecutionNode("remote"); err != nil {
			return err
		}
		if err := tx.InsertProject(domain.Project{ID: "remote-project", WorkspaceID: own.WorkspaceID, NodeID: "remote",
			ProjectInput: domain.ProjectInput{Name: "远端"}, CreatedAt: own.CreatedAt}); err != nil {
			return err
		}
		if err := tx.InsertChannel(domain.Channel{ID: "remote-channel", ProjectID: "remote-project",
			ChannelInput: domain.ChannelInput{Name: "远端频道"}, CreatedAt: own.CreatedAt}); err != nil {
			return err
		}
		_, err := tx.InsertMessage(domain.Message{ID: "remote-msg", Scope: domain.Scope{ProjectID: "remote-project", ChannelID: "remote-channel"},
			SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "远端消息", CreatedAt: own.CreatedAt})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	private := domain.BranchSource{DirectChatID: "foreign", MessageID: "foreign-msg"}
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: private, BotID: bot}, key("private")); !errors.Is(err, domain.NotFound) {
		t.Fatal("允许读取其他用户的私聊", err)
	}
	remote := domain.BranchSource{ProjectID: "remote-project", ChannelID: "remote-channel", MessageID: "remote-msg"}
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: remote, BotID: bot}, key("remote")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("允许从其他执行节点取得项目权限", err)
	}
	source := f.directSend(t, own.ID, "已验证的来源")
	nextRun(t, f.p)
	f.directState(t, own.ID, domain.RunSucceeded)
	src := domain.BranchSource{DirectChatID: own.ID, MessageID: source.ID}
	branch := createChatBranch(t, f, bot, src, "受控分支")
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	driver := f.executor.(*directTestDriver)
	driver.status.BoundaryEnforcement = domain.BoundaryUnavailable
	f = restartDirectFixture(t, f)
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: src, BotID: bot, Title: branch.Title}, key(branch.Title)); !errors.Is(err, domain.Unavailable) {
		t.Fatal("重放绕过了执行边界核验", err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	driver.status.BoundaryEnforcement = domain.BoundaryEnforced
	driver.status.Capabilities.Direct, driver.status.Capabilities.OrdinaryKernel = false, true
	f = restartDirectFixture(t, f)
	req, _ := branchRun(t, f, branch, "受限执行")
	if !req.OrdinaryKernel || req.Boundary == nil || req.Boundary.ProjectWorkDir != req.CWD {
		t.Fatal("分支没有使用当前沙箱和独立目录")
	}
	driver.before = func() {
		if _, err := f.s.SaveBot(f.ctx, bot, domain.BotInput{Name: "有权助手", Role: "角色已修改", ProviderID: "test"}, key("revoke")); err != nil {
			t.Error(err)
		}
	}
	f.directSend(t, branch.ID, "启动时调整角色")
	f.directState(t, branch.ID, domain.RunFailed)
	select {
	case <-f.p.runs:
		t.Fatal("分支沿用已撤销的执行身份")
	default:
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	driver.before = nil
	driver.status.Capabilities.Direct, driver.status.Capabilities.OrdinaryKernel = true, false
	f = restartDirectFixture(t, f)
	if _, err := f.s.SendDirectMessage(f.ctx, branch.ID, domain.DirectMessageInput{Content: "继续"}, key("downgrade")); !errors.Is(err, domain.Conflict) {
		t.Fatal("允许分支降低沙箱保护", err)
	}
}

func TestChatBranchKeepsCodeInMessagesQuotesAndPrompt(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "代码核对")
	parent := f.directChat(t, bot, "", "代码讨论")
	const code = "行内 `handlers[0](42)`\n```js\nhandlers[i](value)\narr[0](/re/.test(value))\nconst example = '[示例](https://example.org/docs)'\n```\n普通调用 handlers[index](arg)\n[公开说明](https://example.org/guide)"
	first := f.directSend(t, parent.ID, code)
	nextRun(t, f.p)
	f.directState(t, parent.ID, domain.RunSucceeded)
	quoted, err := f.s.SendDirectMessage(f.ctx, parent.ID, domain.DirectMessageInput{ReplyToMessageID: first.ID,
		Content: "[本地报告](/private/project/report(1).md) [旧文件](file:///private/source.md) [任务](/api/v1/old-task)"}, key("quote"))
	if err != nil || quoted.Message.QuoteExcerpt != code {
		t.Fatal("原消息引用未保留代码", err)
	}
	nextRun(t, f.p)
	f.directState(t, parent.ID, domain.RunSucceeded)
	src := domain.BranchSource{DirectChatID: parent.ID, MessageID: quoted.Message.ID}
	for _, title := range []string{"代码分支", "再次分支"} {
		chat := createChatBranch(t, f, bot, src, title)
		items := inheritedMessages(t, f, chat)
		if len(items) != 3 || items[0].ReplyToMessageID != items[2].ID || items[0].Content != "本地报告 旧文件 任务" {
			t.Fatal("历史引用或本机敏感链接未正确处理")
		}
		if items[2].Content != code || items[0].QuoteExcerpt != code {
			t.Errorf("%s的代码原文或引用失真，实际正文 %q", title, items[2].Content)
		}
		req, body := branchRun(t, f, chat, "核对调用参数")
		if len(body.Inherited) != 3 || body.Inherited[0].Content != code || body.Inherited[2].QuoteExcerpt != code {
			t.Errorf("%s交给模型的代码或引用失真", title)
		}
		if strings.Contains(req.Prompt, "/private/") || strings.Contains(req.Prompt, "/api/v1/") || strings.Contains(req.Prompt, "file://") {
			t.Fatal("模型收到旧文件或内部地址")
		}
		src = domain.BranchSource{DirectChatID: chat.ID, MessageID: items[0].ID}
	}
}

func TestChatBranchRespectsMarkdownCodeRanges(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "代码助手")
	parent := f.directChat(t, bot, "", "正则示例")
	const code = "行内 `handlers?.[0](/ok/.test(s))` 和 ``[0](/ok/.test(`s`))``\n" +
		"```js\nconst hit = 处理器[0](/ok/.test(s))\n```\n" +
		"  ~~~~js\n[0](/ok/.test(s))\n~~~\n处理器[1](/ok/.exec(s))\n  ~~~~"
	first := f.directSend(t, parent.ID, code)
	nextRun(t, f.p)
	f.directState(t, parent.ID, domain.RunSucceeded)
	const public = "[公开说明](https://example.org/guide) ![图片](https://example.org/img.png)"
	const local = "[本地报告[1]](/private/project/report(1).md) ![截图[2]](</private/project/a b.png>) [![缩略图](/private/thumb.png)](/private/full.png)"
	const bare = "`file:///private/source.md` 和 `/api/v1/old-task`"
	unclosed := strings.Repeat("[", 12000)
	text := public + "\n" + local + "\n" + bare + "\n" + unclosed + "[末尾](/private/end.md)"
	want := public + "\n本地报告[1] 截图[2] 缩略图\n`原链接未带入` 和 `原链接未带入`\n" + unclosed + "末尾"
	quoted, err := f.s.SendDirectMessage(f.ctx, parent.ID, domain.DirectMessageInput{ReplyToMessageID: first.ID, Content: text}, key("quote-ranges"))
	if err != nil || quoted.Message.QuoteExcerpt != code {
		t.Fatal("原始代码或引用不完整", err)
	}
	nextRun(t, f.p)
	f.directState(t, parent.ID, domain.RunSucceeded)
	src := domain.BranchSource{DirectChatID: parent.ID, MessageID: quoted.Message.ID}
	for _, title := range []string{"正则分支", "正则再分支"} {
		chat := createChatBranch(t, f, bot, src, title)
		items := inheritedMessages(t, f, chat)
		if len(items) != 3 || items[0].ReplyToMessageID != items[2].ID {
			t.Fatal("代码引用丢失")
		}
		if items[2].Content != code || items[0].QuoteExcerpt != code {
			t.Errorf("%s的代码或引用失真，实际正文 %q", title, items[2].Content)
		}
		if items[0].Content != want {
			t.Errorf("%s没有保留公开文字或完整移除嵌套本地链接，本机地址残留 %t", title, strings.Contains(items[0].Content, "/private/"))
		}
		req, body := branchRun(t, f, chat, "核对正则表达式")
		if len(body.Inherited) != 3 || body.Inherited[0].Content != code || body.Inherited[2].QuoteExcerpt != code ||
			body.Inherited[2].Content != want || strings.Contains(req.Prompt, "/private/") || strings.Contains(req.Prompt, "/api/v1/") {
			t.Errorf("%s交给模型的代码或本地链接处理不正确", title)
		}
		src = domain.BranchSource{DirectChatID: chat.ID, MessageID: items[0].ID}
	}
}
