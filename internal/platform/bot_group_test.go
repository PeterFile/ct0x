package platform_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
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
