package platform_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const branchPath = "/api/v1/direct-chats/branches"

func createChatBranch(t *testing.T, f fixture, bot domain.ID, src domain.BranchSource, title string) domain.DirectChat {
	t.Helper()
	c, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: src, BotID: bot, Title: title}, key(title))
	if err != nil {
		t.Fatal(err)
	}
	if c.Branch == nil || c.Branch.Source != src || c.BotID != bot || c.ID == src.DirectChatID || c.Unread != 0 ||
		c.LastMessageID == "" || c.LastMessageID == src.MessageID || c.LastMessageID != c.Branch.AnchorMessageID || c.ThroughMessageID != c.LastMessageID {
		t.Fatal("分支来源、已读位置或锚点错误")
	}
	return c
}

func inheritedMessages(t *testing.T, f fixture, c domain.DirectChat) []domain.Message {
	t.Helper()
	var messages []domain.Message
	for q := (domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 19}}); ; {
		page, err := f.s.DirectHistory(f.ctx, c.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range page.Items {
			if m.InheritedAuthor == "" || m.DirectChatID != c.ID || m.ProjectID != c.ProjectID || m.ChannelID != "" ||
				m.SubareaID != "" || m.TaskID != "" || m.SubareaEntry || m.Route != nil || m.ReplySteps != nil || len(m.References)+len(m.RecipientMemberIDs) != 0 {
				t.Fatal("历史副本带有错误的身份、动态内容或执行权限")
			}
			if len(messages) > 0 && messages[len(messages)-1].Sequence <= m.Sequence {
				t.Fatal("分页顺序错误")
			}
			messages = append(messages, m)
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	if len(messages) != c.Branch.MessageCount || len(messages) == 0 || messages[0].ID != c.Branch.AnchorMessageID {
		t.Fatal("继承范围与回执不符")
	}
	return messages
}

type branchPrompt struct {
	Inherited []domain.Message `json:"inherited_messages"`
	Omitted   int              `json:"inherited_messages_omitted"`
	Truncated bool             `json:"inherited_anchor_truncated"`
	Messages  []domain.Message `json:"messages"`
}

func branchRun(t *testing.T, f fixture, c domain.DirectChat, text string) (domain.RunRequest, branchPrompt) {
	t.Helper()
	sent := f.directSend(t, c.ID, text)
	req := nextRun(t, f.p)
	f.directState(t, c.ID, domain.RunSucceeded)
	var body branchPrompt
	if err := json.Unmarshal([]byte(req.Prompt), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Messages) == 0 || body.Messages[len(body.Messages)-1].ID != sent.ID || len(req.Prompt) > 64<<10 {
		t.Fatal("本轮输入丢失或超出既有上下文上限")
	}
	for _, msg := range body.Messages {
		if msg.InheritedAuthor != "" {
			t.Fatal("继承消息混入本分支的成功轮次")
		}
	}
	return req, body
}

func TestChatBranchVisibleChannelAndSubarea(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "分支助手")
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "周刊", CreateDefaultChannel: true}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: p.ID, ChannelID: p.DefaultChannelID}
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if err := tx.SaveMember(domain.Member{ID: "editor", ProjectID: p.ID, ChannelID: scope.ChannelID, Status: domain.MemberActive,
			MemberInput: domain.MemberInput{Name: "责任编辑", Role: "编辑", Lifecycle: domain.Permanent}, JoinKind: domain.ManualJoin, CreatedAt: at}); err != nil {
			return err
		}
		for _, id := range []domain.ID{"area", "other"} {
			if err := tx.SaveTask(domain.Task{ID: id, ProjectID: p.ID, ChannelID: scope.ChannelID,
				TaskInput: domain.TaskInput{Title: "选题" + string(id), Description: "不应加载的实时任务描述", Kind: domain.GeneralTask},
				Status:    domain.TaskOpen, Revision: 1, CreatedAt: at}); err != nil {
				return err
			}
		}
		for _, m := range []domain.Message{
			{ID: "legacy", SenderID: "old", SourceKind: "unknown", Content: "历史公告"},
			{ID: "hidden", SenderID: "editor", SourceKind: domain.SourceMember, Content: "后台讨论", Background: true},
			{ID: "visible", SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "频道第一问", ReplyToMessageID: "hidden", QuoteExcerpt: "后台讨论", QuotedSourceKind: domain.SourceMember},
			{ID: "report", TaskID: "area", SenderID: "editor", SourceKind: domain.SourceMember, Content: "负责人已完成本轮执行（周刊）。…稿件](/secret/report.md)（完整报告见子区）"},
			{ID: "private", SubareaID: "area", SenderID: "editor", SourceKind: domain.SourceMember, Content: "本区方案", ReplyToMessageID: "visible", QuoteExcerpt: "频道第一问", QuotedSourceKind: domain.SourceUser},
			{ID: "foreign", SubareaID: "other", SenderID: "editor", SourceKind: domain.SourceMember, Content: "另一子区"},
			{ID: "delivery-gap:turn", SenderID: domain.Platform, SourceKind: domain.SourcePlatform, Content: "原始子区入口", TaskID: "area", SubareaEntry: true},
			{ID: "answer", SubareaID: "area", SenderID: domain.LocalUser, SourceKind: domain.SourcePolicy, Content: "同意本区方案", ReplyToMessageID: "private",
				QuoteExcerpt: "已过期摘录", QuotedSourceKind: domain.SourceMember, References: []domain.MessageReference{{Kind: "file", Path: "/secret/task.md"}}},
			{ID: "late", SubareaID: "area", SenderID: "editor", SourceKind: domain.SourceMember, Content: "后补进度"},
			{ID: "later", SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "后续频道消息"},
		} {
			m.Scope, m.CreatedAt = scope, at
			if _, err := tx.InsertMessage(m); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	channel := domain.BranchSource{ProjectID: p.ID, ChannelID: scope.ChannelID, MessageID: "delivery-gap:turn"}
	history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{SubareaID: &channel.SubareaID})
	if err != nil || len(history.Items) != 6 || history.Items[0].ID != "later" || history.Items[1].ID != channel.MessageID ||
		history.Items[5].SourceKind != domain.SourcePlatform || !strings.Contains(history.Items[5].Content, "管理员") {
		t.Fatal("频道历史缺少末条、入口或初始管理员通知", err)
	}
	main := createChatBranch(t, f, bot, channel, "从入口分支")
	msgs := inheritedMessages(t, f, main)
	if main.ProjectID != p.ID || main.Branch.SourceTitle != "日常" || len(msgs) != 5 ||
		msgs[0].Content != "原始子区入口" || msgs[0].InheritedAuthor != "平台" || !msgs[0].CreatedAt.Equal(at) ||
		msgs[1].InheritedAuthor != "责任编辑" || msgs[1].Content != "负责人已完成本轮执行（周刊）。稿件（完整报告见子区）" ||
		msgs[2].ReplyToMessageID != "" || msgs[2].QuoteExcerpt != "" || msgs[3].InheritedAuthor != "来源未知" || msgs[4].InheritedAuthor != "平台" {
		t.Fatal("主频道入口、旧版公告、作者或引用可见性错误")
	}
	for i, msg := range msgs {
		source := history.Items[i+1]
		if msg.Content != source.Content || msg.ID == source.ID || !msg.CreatedAt.Equal(source.CreatedAt) {
			t.Fatalf("主频道第 %d 条可见消息没有正确复制", i)
		}
	}
	subarea := channel
	subarea.SubareaID, subarea.MessageID = "area", "answer"
	sub := createChatBranch(t, f, bot, subarea, "从本区分支")
	msgs = inheritedMessages(t, f, sub)
	if sub.Branch.SourceTitle != "选题area" || len(msgs) != 2 || msgs[1].ReplyToMessageID != "" || msgs[1].QuoteExcerpt != "" ||
		msgs[0].InheritedAuthor != "你" || msgs[0].ReplyToMessageID != msgs[1].ID || msgs[0].QuoteExcerpt != "本区方案" || msgs[0].QuotedSourceKind != domain.SourceMember {
		t.Fatal("子区混入频道或其他子区的消息，或没有重算引用")
	}
	for _, bad := range []domain.BranchSource{
		{ProjectID: p.ID, ChannelID: scope.ChannelID, MessageID: "hidden"},
		{ProjectID: p.ID, ChannelID: scope.ChannelID, MessageID: "private"},
		{ProjectID: p.ID, ChannelID: scope.ChannelID, SubareaID: "other", MessageID: "answer"},
		{ProjectID: p.ID, ChannelID: scope.ChannelID, SubareaID: "area", MessageID: "visible"},
		{ProjectID: "wrong", ChannelID: scope.ChannelID, MessageID: "visible"},
	} {
		if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: bad, BotID: bot}, key("invalid")); !errors.Is(err, domain.NotFound) {
			t.Fatalf("允许不可见的锚点 %s %v", bad.MessageID, err)
		}
	}
	req, body := branchRun(t, f, sub, "继续讨论")
	if len(body.Inherited) != 2 || body.Inherited[0].Content != "本区方案" || body.Inherited[1].Content != "同意本区方案" || len(body.Messages) != 1 {
		t.Fatal("模型未收到本区可见历史")
	}
	for _, excluded := range []string{"频道第一问", "另一子区", "后补进度", "不应加载的实时任务描述", "后台讨论", "/secret", "已过期摘录"} {
		if strings.Contains(req.Prompt, excluded) {
			t.Fatal("模型收到范围外资料", excluded)
		}
	}
	archive := true
	if _, err := f.s.UpdateChannel(f.ctx, scope, domain.ScopeUpdate{Archived: &archive}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: channel, BotID: bot, Title: main.Title}, key(main.Title)); !errors.Is(err, domain.Conflict) {
		t.Fatal("重放绕过归档后的来源核验", err)
	}
}

func TestChatBranchRESTAndPaging(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "原助手")
	parent := f.directChat(t, bot, "", "原私聊")
	other := f.directChat(t, bot, "", "另一私聊")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for i := range 108 {
			msg := domain.Message{ID: domain.ID(fmt.Sprintf("source-%d", i)), DirectChatID: parent.ID, CreatedAt: parent.CreatedAt,
				SourceKind: domain.SourceMember, SenderID: bot, Content: fmt.Sprintf("历史第%d条", i)}
			if i == 107 {
				msg.ReplyToMessageID = "source-0"
			}
			if _, err := tx.InsertDirectMessage(msg); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	api := libraryAPI(t, f)
	src := domain.BranchSource{DirectChatID: parent.ID, MessageID: "source-107"}
	in := domain.BranchInput{BotID: bot, Source: src}
	post := func(body any, k string) domain.DirectChat {
		return libraryResponse[domain.DirectChat](t, libraryRequest(t, api, "POST", branchPath, k, "", body), 201)
	}
	c := post(in, "branch")
	if c.Branch == nil || c.Branch.Source != src || c.Branch.Model != nil || c.Branch.MessageCount != 108 || c.Title != "原私聊的分支" ||
		c.Unread != 0 || c.ThroughMessageID != c.Branch.AnchorMessageID || c.LastMessageID != c.ThroughMessageID || post(in, "branch").ID != c.ID {
		t.Fatal("创建快照字段不符或重试重复创建")
	}
	if res := libraryRequest(t, api, "POST", branchPath, "member", "member", in); res.Code != 403 {
		t.Fatal("成员可操作私聊")
	}
	for _, bad := range []any{
		map[string]any{"source": src, "bot_id": bot, "content": "伪造正文"},
		map[string]any{"source": map[string]any{"message_id": src.MessageID, "direct_chat_id": parent.ID, "sequence": 1}, "bot_id": bot},
		domain.BranchInput{BotID: bot, Source: domain.BranchSource{DirectChatID: parent.ID, ChannelID: "alias", MessageID: src.MessageID}},
		domain.BranchInput{BotID: bot, Source: domain.BranchSource{DirectChatID: parent.ID}},
		domain.BranchInput{BotID: bot, Source: src, Model: &domain.BotModel{Model: "未指定服务"}},
		domain.BranchInput{BotID: bot, Source: src, Title: strings.Repeat("字", 121)},
	} {
		if res := libraryRequest(t, api, "POST", branchPath, "bad", "", bad); res.Code != 400 {
			t.Fatalf("应拒绝伪造或冲突字段，HTTP %d", res.Code)
		}
	}
	change := in
	change.Title = "同键改标题"
	if res := libraryRequest(t, api, "POST", branchPath, "branch", "", change); res.Code != 409 {
		t.Fatalf("同键异载荷未拒绝，HTTP %d", res.Code)
	}
	change.Source.DirectChatID = other.ID
	if res := libraryRequest(t, api, "POST", branchPath, "wrong-chat", "", change); res.Code != 404 {
		t.Fatalf("允许从另一聊天定位，HTTP %d", res.Code)
	}
	items := inheritedMessages(t, f, c)
	first := items[107]
	if first.Content != "历史第0条" || items[0].ReplyToMessageID != first.ID || items[0].QuoteExcerpt != first.Content || first.ID == "source-0" {
		t.Fatal("跨页引用没有重新映射")
	}
	path := "/api/v1/direct-chats/" + string(c.ID) + "/messages?message_id="
	located := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, "GET", path+string(first.ID), "", "", nil), 200)
	if len(located.Items) != 1 || located.Items[0].InheritedAuthor != "原助手" || located.Items[0].Content != first.Content {
		t.Fatal("无法通过副本 ID 定位旧页")
	}
	if res := libraryRequest(t, api, "GET", path+"source-0", "", "", nil); res.Code != 404 {
		t.Fatal("原消息 ID 可在副本中定位")
	}
	list, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(list.Items) != 3 || list.Items[0].ID != c.ID {
		t.Fatal("分页复制改变排序或生成额外聊天", err)
	}
	for _, chat := range list.Items {
		if chat.ID == parent.ID && (chat.Unread != 108 || chat.ThroughMessageID != "") {
			t.Fatal("更改了来源读位")
		}
	}
	_, body := branchRun(t, f, c, "继续长历史")
	if len(body.Inherited) != 108 || body.Inherited[0].ID != first.ID || body.Inherited[107].ID != c.LastMessageID || body.Omitted != 0 {
		t.Fatal("模型只收到一页历史")
	}
	if replay := post(in, "branch"); replay.ID != c.ID || replay.LastMessageID != c.LastMessageID {
		t.Fatal("幂等重放未返回原创建快照")
	}
}

func TestChatBranchBoundedContextKeepsAnchor(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	bot := f.documentBot(t, "长文")
	parent := f.directChat(t, bot, "", "长历史")
	long := "开头标记" + strings.Repeat("很长的正文<&>", 9000) + "结尾标记"
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for i := range 13 {
			content := fmt.Sprintf("历史第%d条", i) + strings.Repeat("内容", 1200)
			if i == 12 {
				content = long
			}
			if _, err := tx.InsertDirectMessage(domain.Message{ID: domain.ID(fmt.Sprintf("large-%d", i)), DirectChatID: parent.ID,
				SenderID: bot, SourceKind: domain.SourceMember, Content: content, CreatedAt: parent.CreatedAt}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c := createChatBranch(t, f, bot, domain.BranchSource{DirectChatID: parent.ID, MessageID: "large-11"}, "常规锚点")
	_, body := branchRun(t, f, c, "核对末条")
	if len(body.Inherited) < 2 || body.Truncated || body.Omitted < 1 || len(body.Inherited)+body.Omitted != 12 ||
		body.Inherited[len(body.Inherited)-1].ID != c.LastMessageID {
		t.Fatal("超长历史没有保存锚点、最近消息和准确省略数量")
	}
	for i, msg := range body.Inherited {
		if !strings.HasPrefix(msg.Content, fmt.Sprintf("历史第%d条", i+body.Omitted)) {
			t.Fatal("截断没有保留连续的最近记录")
		}
	}
	big := createChatBranch(t, f, bot, domain.BranchSource{DirectChatID: parent.ID, MessageID: "large-12"}, "超长锚点")
	_, body = branchRun(t, f, big, "核对长文")
	if len(body.Inherited) != 1 || !body.Truncated || body.Omitted != 12 || body.Inherited[0].ID != big.LastMessageID ||
		!strings.HasPrefix(body.Inherited[0].Content, "开头标记") || !strings.HasSuffix(body.Inherited[0].Content, "结尾标记") {
		t.Fatal("超长锚点丢失或未显式标注截断")
	}
	page, err := f.s.DirectHistory(f.ctx, big.ID, domain.HistoryQuery{MessageID: big.LastMessageID})
	if err != nil || len(page.Items) != 1 || page.Items[0].Content != long {
		t.Fatal("模型输入截断篡改了可见历史", err)
	}
}

func TestChatBranchProjectRetiresDescendants(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "项目助手")
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "独立周报", CreateDefaultChannel: true}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: "旧项目专属记忆", ProjectID: p.ID}, "memory")
	scope := domain.Scope{ProjectID: p.ID, ChannelID: p.DefaultChannelID}
	file, err := f.s.UploadAttachment(f.ctx, scope, "月刊封面.png", strings.NewReader("测试内容"), "channel-file")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/projects/" + string(p.ID) + "/channels/" + string(scope.ChannelID) + "/attachments/" + string(file.ID) + "/content"
	origin := domain.Message{ID: "channel-file", Scope: scope, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, CreatedAt: p.CreatedAt,
		Content: "原稿\n![月刊封面.png](" + path + ")\n[查看任务](/api/v1/old-task)"}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if _, err := tx.InsertMessage(origin); err != nil {
			return err
		}
		return tx.BindAttachment(scope, file.ID, origin.ID)
	}); err != nil {
		t.Fatal(err)
	}
	src := domain.BranchSource{ProjectID: p.ID, ChannelID: scope.ChannelID, MessageID: origin.ID}
	branch := createChatBranch(t, f, bot, src, "频道分支")
	if got := inheritedMessages(t, f, branch)[0].Content; got != "原稿\n月刊封面.png（附件未带入）\n查看任务" {
		t.Fatal("没有保留可见名称或清除文件、任务地址")
	}
	childSource := domain.BranchSource{DirectChatID: branch.ID, MessageID: branch.LastMessageID}
	child := createChatBranch(t, f, bot, childSource, "二次分支")
	if _, err := f.s.DeleteScope(f.ctx, scope, domain.ScopeDeleteInput{ConfirmName: "日常"}, key("channel-delete")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: src, BotID: bot, Title: branch.Title}, key(branch.Title)); !errors.Is(err, domain.NotFound) {
		t.Fatal("重放绕过了失效频道", err)
	}
	req, packet := branchRun(t, f, child, "独立讨论")
	if !strings.Contains(req.Prompt, "旧项目专属记忆") || !strings.Contains(req.Prompt, file.Name) ||
		strings.Contains(req.Prompt, "old-task") || strings.Contains(req.Prompt, string(file.ID)) {
		t.Fatal("分支未使用正确项目记忆或携带了旧文件地址")
	}
	grandchild := createChatBranch(t, f, bot, domain.BranchSource{DirectChatID: child.ID, MessageID: packet.Messages[0].ID}, "三次分支")
	attachment, err := f.s.UploadDirectAttachment(f.ctx, grandchild.ID, "私聊.csv", strings.NewReader("私聊测试数据"), "own-file")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: p.ID}, domain.ScopeDeleteInput{ConfirmName: p.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	rebuilt, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: p.Name}, key("recreate"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []domain.DirectChat{branch, child, grandchild} {
		if c.ProjectID != p.ID {
			t.Fatal("后代未绑定原项目")
		}
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			got, err := r.DirectChat(c.ID)
			if err != nil || !got.ReadOnly || got.ProjectID != "" || got.ProjectName != p.Name || got.Branch == nil ||
				got.Branch.Source != c.Branch.Source || got.Session != (domain.DirectSession{}) {
				t.Fatal("原项目删除后没有保留只读来源或清空运行身份", err)
			}
			messages, err := r.BranchMessages(domain.BranchSource{DirectChatID: c.ID, MessageID: c.LastMessageID}, 0, 1<<32)
			if err != nil || len(messages) != 0 {
				t.Fatal("存储层允许再次导出只读私聊", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		page, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{MessageID: c.LastMessageID})
		if err != nil || len(page.Items) != 1 || page.Items[0].InheritedAuthor == "" || page.Items[0].ProjectID != "" {
			t.Fatal("只读历史丢失", err)
		}
		read, err := f.s.ReadDirectChat(f.ctx, c.ID, domain.DirectReadInput{ThroughMessageID: c.LastMessageID}, key("read"))
		if err != nil || !read.ReadOnly {
			t.Fatal("只读后不能更新读位", err)
		}
		if _, err := f.s.SendDirectMessage(f.ctx, c.ID, domain.DirectMessageInput{Content: "独立讨论"}, key("独立讨论")); !errors.Is(err, domain.Forbidden) {
			t.Fatal("删除后允许发送或重放", err)
		}
		if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{BotID: bot, Source: domain.BranchSource{DirectChatID: c.ID, MessageID: c.LastMessageID}}, key("new")); !errors.Is(err, domain.Forbidden) {
			t.Fatal("只读来源派生了新分支", err)
		}
	}
	if _, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: childSource, BotID: bot, Title: child.Title}, key(child.Title)); !errors.Is(err, domain.Forbidden) {
		t.Fatal("重放旧的创建请求穿透删除状态", err)
	}
	if _, err := f.s.DirectAttachmentContent(f.ctx, grandchild.ID, attachment.ID); !errors.Is(err, domain.Forbidden) {
		t.Fatal("只读后代仍有文件权限", err)
	}
	fresh := f.directChat(t, bot, rebuilt.ID, "同名新项目")
	restarted, _ := branchRun(t, f, fresh, "重新开始")
	if strings.Contains(restarted.Prompt, "旧项目专属记忆") || strings.Contains(restarted.Prompt, file.Name) ||
		restarted.NativeSessionID != "" || restarted.CWD == req.CWD {
		t.Fatal("同名新项目恢复了旧资料或执行身份")
	}
}
