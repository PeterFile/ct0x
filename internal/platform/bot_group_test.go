package platform_test

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func groupBots(t *testing.T, f fixture) []domain.ID {
	t.Helper()
	names := []string{"研究员", "编码助手", "文件检索员", "实验员", "设计师", "校对员", "出纳"}
	ids := make([]domain.ID, 0, len(names))
	for _, name := range names {
		bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: name, Role: name, ProviderID: "test"}, key("bot:"+name))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, bot.ID)
	}
	return ids
}

func createGroup(t *testing.T, f fixture, ids []domain.ID) fixture {
	t.Helper()
	c, err := f.s.CreateQuickChannel(f.ctx, domain.QuickChannelInput{BotGroup: true, BotIDs: ids}, key("group"))
	if err != nil || !c.BotGroup || c.DefaultChatMemberID != "" {
		t.Fatalf("群聊创建失败或额外指定接话人 %+v %v", c, err)
	}
	f.scope = domain.Scope{ProjectID: c.ProjectID, ChannelID: c.ID}
	return f
}

func TestBotGroupBoundary(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	ids := groupBots(t, f)
	api := libraryAPI(t, f)
	const path = "/api/v1/quick-channels"
	for name, input := range map[string]domain.QuickChannelInput{
		"empty":     {},
		"one":       {BotIDs: ids[:1]},
		"seven":     {BotIDs: ids},
		"duplicate": {BotIDs: []domain.ID{ids[0], ids[0]}},
		"project":   {BotIDs: ids[:2], ProjectID: f.scope.ProjectID},
		"folder":    {BotIDs: ids[:2], RootPath: t.TempDir()},
	} {
		input.BotGroup = true
		res := libraryRequest(t, api, http.MethodPost, path, name, "", input)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("无效群聊 %s 返回 %d %s", name, res.Code, res.Body)
		}
	}
	if _, err := f.s.CreateQuickChannel(f.ctx, domain.QuickChannelInput{BotGroup: true, BotIDs: []domain.ID{ids[0], "missing"}}, key("invalid")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("无效 Bot 未拒绝 %v", err)
	}
	projects, err := f.s.Projects(f.ctx, domain.PageQuery{})
	if err != nil || len(projects.Items) != 1 {
		t.Fatalf("失败留下了项目 %+v %v", projects, err)
	}
	rootless := domain.QuickChannelInput{BotGroup: true, GroupName: "选题会", BotIDs: ids[:2]}
	create := func() domain.Channel {
		return libraryResponse[domain.Channel](t, libraryRequest(t, api, http.MethodPost, path, "create-group", "", rootless), http.StatusCreated)
	}
	c := create()
	if !c.BotGroup || c.Name != "选题会" || c.DefaultChatMemberID != "" || create().ID != c.ID {
		t.Fatalf("群聊身份、成员或幂等键错误 %+v", c)
	}
	p, err := f.s.Project(f.ctx, c.ProjectID)
	if err != nil || !p.Unassigned || p.RootPath != "" {
		t.Fatalf("群聊意外绑定项目 %+v %v", p, err)
	}
	f.scope = domain.Scope{ProjectID: c.ProjectID, ChannelID: c.ID}
	list, err := f.s.Conversations(f.ctx)
	if err != nil || !slices.ContainsFunc(list.Items, func(item domain.Conversation) bool {
		return item.Channel != nil && item.Channel.ID == c.ID && item.Channel.BotGroup
	}) {
		t.Fatalf("会话目录缺少群聊 %v", err)
	}
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 2 {
		t.Fatalf("群人数 %+v %v", members, err)
	}
	for _, m := range members.Items {
		if !slices.Contains(ids[:2], m.BotID) || m.Lifecycle != domain.Permanent {
			t.Fatalf("非选定 Bot 加入 %+v", m)
		}
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, members.Items[0].ID, key("underflow")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("移除到不足两人 %v", err)
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "其他", Role: "审阅", ProviderID: "test"}, key("plain")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("非 Bot 加入 %v", err)
	}
	add := func(id domain.ID, k string) (domain.Member, error) {
		return f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: id}, key(k))
	}
	if _, err := add(ids[0], "duplicate-bot"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("重复入群 %v", err)
	}
	for i, id := range ids[2:6] {
		if _, err := add(id, fmt.Sprintf("join-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := add(ids[6], "seventh"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("第七位入群 %v", err)
	}
	old := members.Items[0]
	for range 2 {
		if _, err := f.s.LeaveMember(f.ctx, f.scope, old.ID, key("leave")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := add(ids[6], "replacement"); err != nil {
		t.Fatal(err)
	}
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(page.Items) != 8 {
		t.Fatalf("入群退群记录缺失或重复 %+v %v", page, err)
	}
	joined, left := 0, 0
	for _, msg := range page.Items {
		if msg.SourceKind != domain.SourcePlatform || msg.SenderID == domain.Platform || msg.Route != nil {
			t.Fatalf("非 Bot 系统记录 %+v", msg)
		}
		if strings.HasSuffix(msg.Content, " 加入了群聊") {
			joined++
		}
		if msg.Content == old.Name+" 退出了群聊" && msg.SenderID == old.ID {
			left++
		}
	}
	if joined != 7 || left != 1 {
		t.Fatalf("加入 %d 退出 %d", joined, left)
	}
}

func TestBotGroupDelivery(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:6])
	team, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(team.Items) != 6 {
		t.Fatalf("成员 %+v %v", team, err)
	}
	var all []domain.ID
	for _, m := range team.Items {
		all = append(all, m.ID)
	}
	send := func(in domain.MessageInput, want []domain.ID) {
		t.Helper()
		sent := f.routedMessage(t, in, key(in.Content), fixtureRouteSpec{SpeakerNames: []string{team.Items[3].Name}})
		route := sent.Message.Route
		if route == nil || route.Status != domain.MessageRouteResolved || len(route.RecipientMemberIDs) != len(want) {
			t.Fatalf("未正确投递 %s %+v", in.Content, route)
		}
		for _, id := range want {
			if !slices.Contains(route.RecipientMemberIDs, id) {
				t.Fatalf("收件人错位 %s %+v", in.Content, route)
			}
		}
	}
	send(domain.MessageInput{Content: "一起看一下研究方向"}, all[3:4])
	chosen := all[1]
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &chosen}, key("choose")); err != nil {
		t.Fatal(err)
	}
	send(domain.MessageInput{Content: "请默认成员接话"}, all[1:2])
	automatic := domain.ID("")
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &automatic}, key("automatic")); err != nil {
		t.Fatal(err)
	}
	send(domain.MessageInput{Content: "自动判断接话人"}, all[3:4])
	send(domain.MessageInput{Content: "@" + team.Items[0].Name + " 请核对"}, all[:1])
	send(domain.MessageInput{Content: "@" + team.Items[1].Name + "，@" + team.Items[2].Name + " 核对结果"}, all[1:3])
	if _, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{Content: "@不在群内 请接话"}, key("not-in-group")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("未知群成员不能交给其他人 %v", err)
	}
	send(domain.MessageInput{Content: "请你先看", RecipientMemberIDs: all[:1]}, all[:1])
	send(domain.MessageInput{Content: "核对材料", RecipientMemberIDs: all[:2]}, all[:2])
	send(domain.MessageInput{Content: "@everyone 今天讨论发布计划"}, all)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{MaxInviteHops: 1}, key("save-policy")); err != nil {
		t.Fatal(err)
	}
	send(domain.MessageInput{Content: "@everyone　补充议题"}, all)
	send(domain.MessageInput{Content: "请解释代码 `@everyone`"}, all[3:4])
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(domain.Message{Scope: f.scope, ID: "reply-source", SenderID: all[4], SourceKind: domain.SourceMember, Content: "我来负责", CreatedAt: team.Items[4].CreatedAt})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	send(domain.MessageInput{Content: "继续", ReplyToMessageID: "reply-source"}, all[4:5])
}

func TestBotGroupFallback(t *testing.T) {
	f := newFixtureWithRouter(t, nil, "")
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:2])
	sent := f.routedMessage(t, domain.MessageInput{Content: "编码助手帮忙"}, key("fallback"), fixtureRouteSpec{})
	route := sent.Message.Route
	if route == nil || len(route.RecipientMemberIDs) != 1 {
		t.Fatalf("模型不可用时没有接话人 %+v", route)
	}
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 2 || !slices.ContainsFunc(members.Items, func(m domain.Member) bool { return m.ID == route.RecipientMemberIDs[0] && m.BotID == ids[1] }) {
		t.Fatalf("没有选中群内对应 Bot %+v %v", members, err)
	}
}

func TestBotGroupConcurrentMembership(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:5])
	adds := make(chan error, 2)
	for _, id := range ids[5:] {
		go func() {
			_, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: id}, key("join:"+string(id)))
			adds <- err
		}()
	}
	first, second := <-adds, <-adds
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, domain.Conflict) {
		t.Fatalf("仅一个并发请求可占最后一席 %v %v", first, second)
	}
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 6 {
		t.Fatalf("并发成员快照 %+v %v", members, err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		m := members.Items[0]
		m.ID, m.BotID, m.CreatorID = "tool-created", "", members.Items[1].ID
		return tx.SaveMember(m)
	}); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("写入层接受了非 Bot 成员 %v", err)
	}
}

func TestBotGroupMemoryAndPublicContext(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:2])
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 2 {
		t.Fatalf("群成员 %v %v", members, err)
	}
	a, b := members.Items[0], members.Items[1]
	common := contextpack.BotReference{Kind: domain.UserDocument, Content: "默认使用北京时间"}
	private := contextpack.BotReference{Kind: domain.MemoryDocument, Content: "校对偏好是逐项核对"}
	f.saveDocument(t, a.BotID, f.readDocument(t, a.BotID, common.Kind), common.Content, "common")
	f.saveDocument(t, a.BotID, f.readDocument(t, a.BotID, private.Kind), private.Content, "personal")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	first := f.referenceTurn(t, a, "", "群里公开讨论青杉路演", common, private)
	second := f.referenceTurn(t, b, "", "接着聊本次路演", common)
	if first.SessionID == second.SessionID || strings.Contains(second.Prompt, private.Content) || !strings.Contains(second.Prompt, "青杉路演") {
		t.Fatal("群内应共享公开发言并隔离各自的记忆和原生会话")
	}
}

func TestBotGroupBroadcastKeepsLowerPolicyAndAudience(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:3])
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{MaxInviteHops: 2, DiscussionBudget: 2}, key("lower-policy")); err != nil {
		t.Fatal(err)
	}
	msg := f.message(t, domain.MessageInput{Content: "@everyone 共同核查"}, key("broadcast"))
	if len(msg.Message.RecipientMemberIDs) != 3 {
		t.Fatalf("发送时的群成员快照不符 %+v", msg.Message)
	}
	late := f.joinReferenceBot(t, ids[3])
	sent, err := f.completeFixtureRoute(f.ctx, msg)
	route := sent.Message.Route
	if err != nil || route == nil || len(route.RecipientMemberIDs) != 2 || len(route.DeliveryOutcomes) != 3 || slices.Contains(route.RecipientMemberIDs, late.ID) {
		t.Fatalf("定向唤醒超限或向迟到成员补发 %+v %v", route, err)
	}
	replay := f.message(t, domain.MessageInput{Content: "@everyone 共同核查"}, key("broadcast"))
	if replay.Message.ID != msg.Message.ID || !slices.Equal(replay.Message.RecipientMemberIDs, msg.Message.RecipientMemberIDs) {
		t.Fatal("原发送请求重放时改写了收件范围")
	}
}

func TestBotGroupReplyAndAudienceKeepOriginalMembers(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:3])
	team, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(team.Items) != 3 {
		t.Fatalf("群成员 %v %v", team, err)
	}
	old := team.Items[0]
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(domain.Message{Scope: f.scope, ID: "before-leave", SenderID: old.ID, SourceKind: domain.SourceMember, Content: "我来核对", CreatedAt: old.CreatedAt})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	reply := f.message(t, domain.MessageInput{Content: "继续核对", ReplyToMessageID: "before-leave"}, key("reply"))
	broadcast := f.message(t, domain.MessageInput{Content: "@everyone 请查看议题"}, key("broadcast"))
	if _, err := f.s.LeaveMember(f.ctx, f.scope, old.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	rejoined := f.joinReferenceBot(t, old.BotID)
	if rejoined.ID == old.ID || rejoined.Name != old.Name {
		t.Fatal("重新加入群聊的 Bot 应使用新的成员身份")
	}
	resolved, err := f.completeFixtureRoute(f.ctx, reply)
	route := resolved.Message.Route
	if err != nil || route == nil || route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 ||
		len(route.DeliveryOutcomes) != 1 || route.DeliveryOutcomes[0].RecipientMemberID != old.ID {
		t.Fatalf("回复被转给了原发言人以外的成员 %+v %v", route, err)
	}
	resolved, err = f.completeFixtureRoute(f.ctx, broadcast)
	route = resolved.Message.Route
	if err != nil || route == nil || route.Status != domain.MessageRouteResolved || len(route.RecipientMemberIDs) != 2 ||
		!slices.Contains(route.RecipientMemberIDs, team.Items[1].ID) || !slices.Contains(route.RecipientMemberIDs, team.Items[2].ID) ||
		len(route.DeliveryOutcomes) != 3 || !slices.Equal(resolved.Message.RecipientMemberIDs, broadcast.Message.RecipientMemberIDs) {
		t.Fatalf("群发改写了发送时的收件人或向重入的同名成员补发 %+v %v", route, err)
	}
	named := f.routedMessage(t, domain.MessageInput{Content: "@" + old.Name + " @" + old.Name + " 请查看"}, key("new-mention"), fixtureRouteSpec{})
	if named.Message.Route == nil || !slices.Equal(named.Message.Route.RecipientMemberIDs, []domain.ID{rejoined.ID}) {
		t.Fatalf("再次点名应只投给当前同名成员一次 %+v", named.Message.Route)
	}
}

func TestBotGroupDirectChatIsolation(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:2])
	direct := f.directChat(t, ids[0], "", "单独核对")
	const shared = "日期采用北京时间"
	f.saveDocument(t, ids[0], f.readDocument(t, ids[0], domain.UserDocument), shared, "user")
	const secret = "周报的内部代号是红栎"
	const remember = "请记住并保密：" + secret
	preview := previewMemory(t, f, direct.ID, remember)
	if !preview.Private || preview.Content != secret {
		t.Fatal("私聊保密预览有误")
	}
	if _, err := f.s.ApplyDirectMemory(f.ctx, direct.ID, domain.DirectMemoryConfirmation{
		Content: remember, PreviewID: preview.PreviewID, BaseRevision: preview.BaseRevision,
	}, key("remember")); err != nil {
		t.Fatal(err)
	}
	private := f.directSend(t, direct.ID, "私聊限定紫藤记录")
	privateRun := nextRun(t, f.p)
	f.directState(t, direct.ID, domain.RunSucceeded)
	if _, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{Content: "@everyone 讨论", ReplyToMessageID: private.ID}, key("quote-private")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("群聊引用了私聊消息 %v", err)
	}
	public := f.message(t, domain.MessageInput{Content: "@研究员 群内青杉计划"}, key("public")).Message
	groupRun := nextRun(t, f.p)
	if !strings.Contains(privateRun.Prompt, secret) || !strings.Contains(privateRun.Prompt, shared) ||
		strings.Contains(groupRun.Prompt+groupRun.SystemPrompt, secret) || !strings.Contains(groupRun.Prompt, shared) {
		t.Fatal("群聊读取了私聊保密记忆，或没有提供工作区共享资料")
	}
	if !strings.Contains(privateRun.Prompt, private.Content) || !strings.Contains(groupRun.Prompt, "群内青杉计划") ||
		strings.Contains(groupRun.Prompt, private.Content) || privateRun.SessionID == groupRun.SessionID || groupRun.NativeSessionID != "" {
		t.Fatal("同一个 Bot 在私聊与群聊间共用了私聊输入或执行会话")
	}
	if _, err := f.s.SendDirectMessage(f.ctx, direct.ID, domain.DirectMessageInput{Content: "继续", ReplyToMessageID: public.ID}, key("quote-group")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("私聊引用了群消息 %v", err)
	}
	next := f.directSend(t, direct.ID, "继续单独核对")
	follow := nextRun(t, f.p)
	f.directState(t, direct.ID, domain.RunSucceeded)
	if !strings.Contains(follow.Prompt, next.Content) || strings.Contains(follow.Prompt, "群内青杉计划") || follow.SessionID != privateRun.SessionID {
		t.Fatal("回到原私聊时混入群聊内容或丢失原会话")
	}
}

func TestBotGroupAddressDoesNotExpandTaskReferencesOrMixedMentions(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:2])
	for _, title := range []string{"everyone", "核对导出口径", "研究员"} {
		task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: title}, key("task:"+title))
		if err != nil {
			t.Fatal(err)
		}
		input := domain.MessageInput{Content: "@" + title + " 看一下进度", References: []domain.MessageReference{{Kind: "task", TaskID: task.ID, Revision: task.Revision}}}
		sent, err := f.s.SendMessage(f.ctx, f.scope, input, key("reference:"+title))
		if err != nil || len(sent.Message.RecipientMemberIDs) != 0 || len(sent.Message.References) != 1 || sent.Message.References[0].Title != title {
			t.Errorf("任务引用 %s 被当作群聊点名 %+v %v", title, sent.Message, err)
		}
		if title == "核对导出口径" {
			input.Content = "@研究员 核对这项任务"
			item := f.message(t, input, key("task-mention"))
			if len(item.Message.RecipientMemberIDs) != 1 {
				t.Fatalf("无关任务引用吞掉了开头点名 %+v", item.Message)
			}
		}
	}
	if _, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{Content: "@研究员 @everyone 请回复"}, key("mixed")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("混合点名不应悄悄扩大到全员 %v", err)
	}
}

func TestBotGroupAddressStaysInOneGroup(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:2])
	first := f.message(t, domain.MessageInput{Content: "@研究员 仅限本群"}, key("first"))
	second, err := f.s.CreateQuickChannel(f.ctx, domain.QuickChannelInput{BotGroup: true, BotIDs: ids[:2]}, key("second-group"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: second.ProjectID, ChannelID: second.ID}
	if _, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{Content: "@everyone 接着聊", ReplyToMessageID: first.Message.ID}, key("other-quote")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("共享 Bot 的其他群能引用本群消息 %v", err)
	}
	foreign := f.routedMessage(t, domain.MessageInput{Content: "接着聊", RecipientMemberIDs: first.Message.RecipientMemberIDs}, key("foreign"), fixtureRouteSpec{})
	if route := foreign.Message.Route; route == nil || route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 {
		t.Fatalf("跨群成员 ID 意外送达 %+v", route)
	}
	local := f.routedMessage(t, domain.MessageInput{Content: "@研究员 只看此群"}, key("local"), fixtureRouteSpec{})
	if route := local.Message.Route; route == nil || len(route.RecipientMemberIDs) != 1 || slices.Equal(route.RecipientMemberIDs, first.Message.RecipientMemberIDs) {
		t.Fatalf("同一 Bot 的两个群共用成员身份 %+v", route)
	}
}

func TestBotGroupTeamHostIsolation(t *testing.T) {
	team := func() fixture {
		t.Helper()
		dir := t.TempDir()
		db, err := store.OpenWithOptions(filepath.Join(dir, "workspace.db"), store.OpenOptions{TeamWorkspace: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		s, err := platform.New(platform.Config{DataDir: dir}, db, &testProvider{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		return fixture{ctx: t.Context(), s: s, db: db}
	}
	host, peer, personal := team(), team(), newFixture(t)
	if host.s.DefaultExecutionNode() == peer.s.DefaultExecutionNode() {
		t.Fatal("两个专用团队主机的身份相同")
	}
	a, b, c := host.documentBot(t, "助理"), host.documentBot(t, "校对"), host.documentBot(t, "研究员")
	foreign := []domain.ID{peer.documentBot(t, "助理"), personal.documentBot(t, "校对")}
	for _, id := range foreign {
		if _, err := host.s.CreateQuickChannel(host.ctx, domain.QuickChannelInput{
			BotGroup: true, BotIDs: []domain.ID{a, id},
		}, key("mix-"+string(id))); !errors.Is(err, domain.NotFound) {
			t.Fatalf("外部 Bot 可以在本机建群 %v", err)
		}
	}
	host = createGroup(t, host, []domain.ID{a, b})
	projects, err := host.s.Projects(host.ctx, domain.PageQuery{})
	if err != nil || len(projects.Items) != 1 || projects.Items[0].NodeID != host.s.DefaultExecutionNode() || projects.Items[0].ID != host.scope.ProjectID {
		t.Fatalf("建群混用了主机，或拒绝建群后遗留工作区 %v", err)
	}
	for _, id := range foreign {
		if _, err := host.s.SaveMember(host.ctx, host.scope, "", domain.MemberInput{BotID: id}, key("add-"+string(id))); !errors.Is(err, domain.NotFound) {
			t.Fatalf("外部 Bot 可以加入本机群聊 %v", err)
		}
	}
	host.joinReferenceBot(t, c)
	members, err := host.s.Members(host.ctx, host.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 3 {
		t.Fatalf("群成员数错误 %v", err)
	}
	for _, member := range members.Items {
		if !slices.Contains([]domain.ID{a, b, c}, member.BotID) {
			t.Fatal("其他主机上的同名 Bot 出现在当前群聊中")
		}
	}
}

func TestBotGroupMemoryChangesRetirePriorSessions(t *testing.T) {
	for _, test := range []struct {
		action      domain.DirectMemoryAction
		instruction string
	}{
		{domain.MemoryProtect, "请把记忆里的「周报用简体中文」设为保密"},
		{domain.MemoryEdit, "把记忆里的周报用简体中文改为周报用繁体中文"},
		{domain.MemoryRemove, "请忘掉周报用简体中文。"},
	} {
		t.Run(string(test.action), func(t *testing.T) {
			f := newDirectFixture(t, true, nil)
			f = createGroup(t, f, []domain.ID{f.documentBot(t, "校对"), f.documentBot(t, "研究")})
			team, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(team.Items) != 2 {
				t.Fatalf("群聊名单不符 %v", err)
			}
			member := team.Items[0]
			direct := f.directChat(t, member.BotID, "", "校对偏好")
			shared := contextpack.BotReference{Kind: domain.UserDocument, Content: "使用北京时间"}
			original := contextpack.BotReference{Kind: domain.MemoryDocument, Content: "周报用简体中文"}
			f.saveDocument(t, member.BotID, f.readDocument(t, member.BotID, shared.Kind), shared.Content, "shared")
			f.applyBotMemory(t, f.readBotMemory(t, member.BotID), domain.MemoryAction{Action: "save", Content: original.Content}, "public")
			first := f.referenceTurn(t, member, "", "请检查格式", shared, original)
			resumed := f.referenceTurn(t, member, "", "继续检查", shared, original)
			if resumed.SessionID != first.SessionID || resumed.NativeSessionID == "" {
				t.Fatal("修改记忆前未复用原群会话，无法核对保密后的轮换")
			}
			preview := previewMemory(t, f, direct.ID, test.instruction)
			if preview.Action != test.action || len(preview.Matches) != 1 || preview.Matches[0].Content != original.Content {
				t.Fatal("私聊指令未定位原群使用的记忆")
			}
			receipt, err := f.s.ApplyDirectMemory(f.ctx, direct.ID, domain.DirectMemoryConfirmation{
				Content: test.instruction, PreviewID: preview.PreviewID, BaseRevision: preview.BaseRevision, ID: preview.Matches[0].ID,
			}, key("change"))
			if err != nil || receipt.Action != test.action || receipt.Revision == preview.BaseRevision {
				t.Fatalf("私聊变更回执有误 %v", err)
			}
			want := []contextpack.BotReference{shared}
			if test.action == domain.MemoryEdit {
				want = append(want, contextpack.BotReference{Kind: domain.MemoryDocument, Content: "周报用繁体中文"})
			}
			next := f.referenceTurn(t, member, "", "请再次检查", want...)
			if next.NativeSessionID != "" || next.SessionID == resumed.SessionID || strings.Contains(next.Prompt+next.SystemPrompt, original.Content) {
				t.Fatal("私聊修改记忆后同群仍复用旧原生会话或旧内容")
			}
		})
	}
}

func TestBotGroupMembershipRequiresWritableLocalScope(t *testing.T) {
	f := newFixture(t)
	ids := groupBots(t, f)
	f = createGroup(t, f, ids[:3])
	team, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(team.Items) != 3 {
		t.Fatalf("初始名单不符 %v", err)
	}
	api := libraryAPI(t, f)
	path := fmt.Sprintf("/api/v1/projects/%s/channels/%s/members", f.scope.ProjectID, f.scope.ChannelID)
	target := team.Items[0].ID
	add := domain.MemberInput{BotID: ids[3]}
	if response := libraryRequest(t, api, http.MethodPost, path, "member-add", "member", add); response.Code != http.StatusForbidden {
		t.Fatalf("成员身份可以自行加人 %d", response.Code)
	}
	if response := libraryRequest(t, api, http.MethodDelete, path+"/"+string(target), "member-delete", "member", nil); response.Code != http.StatusForbidden {
		t.Fatalf("成员身份可以自行移人 %d", response.Code)
	}
	archive := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archive}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, "", add, key("archived-add")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("归档群聊允许添加成员 %v", err)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, target, key("archived-remove")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("归档群聊允许移除成员 %v", err)
	}
	after, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || !slices.EqualFunc(team.Items, after.Items, func(a, b domain.Member) bool {
		return a.ID == b.ID && a.BotID == b.BotID
	}) {
		t.Fatalf("被拒绝的操作改变了群成员 %v", err)
	}
}
