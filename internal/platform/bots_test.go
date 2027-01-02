package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestBotCopiesTemplateOnce(t *testing.T) {
	f := newFixture(t)
	template := domain.ProfileInput{
		Name: "周报", Role: "整理工作日数据", ProviderID: "test", Model: "original", ThinkingLevel: "high",
		Skills: []string{"weekly"}, Tools: []domain.ToolName{domain.ToolReadHistory, domain.ToolCreateSkillDraft},
	}
	profile, err := f.s.SaveProfile(f.ctx, "", template, key("template"))
	if err != nil {
		t.Fatal(err)
	}
	in := domain.BotInput{Name: "小周", TemplateProfileID: profile.ID, Avatar: domain.BotAvatar{Shape: "cloud", Tint: "cyan"}}
	bot, err := f.s.SaveBot(f.ctx, "", in, key("copy"))
	if err != nil {
		t.Fatal(err)
	}
	if bot.ID == "" || bot.ID == profile.ID || bot.WorkspaceID != profile.WorkspaceID || bot.TemplateProfileID != profile.ID ||
		bot.Name != "小周" || bot.Avatar != in.Avatar || bot.Role != template.Role || bot.ProviderID != "test" ||
		bot.Model != "original" || bot.ThinkingLevel != "high" || !slices.Equal(bot.Skills, []string{"weekly"}) ||
		!slices.Equal(bot.Tools, []domain.ToolName{domain.ToolReadHistory}) {
		t.Fatalf("模板复制不符 %+v", bot)
	}
	empty := ""
	custom, err := f.s.SaveBot(f.ctx, "", domain.BotInput{TemplateProfileID: profile.ID, Name: "周一", Role: "汇总", Model: &empty, Skills: []string{}}, key("custom"))
	if err != nil || custom.Model != "" || custom.ThinkingLevel != "" || len(custom.Skills) != 0 || custom.Role != "汇总" {
		t.Fatalf("复制时无法清空模板配置 %+v %v", custom, err)
	}
	template.Role, template.Model, template.Tools = "只记录节假日", "changed", []domain.ToolName{domain.ToolCreateSkillDraft}
	if _, err := f.s.SaveProfile(f.ctx, profile.ID, template, key("changed-template")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveBot(f.ctx, "", domain.BotInput{TemplateProfileID: profile.ID}, key("empty-tools")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("模板工具过滤后扩大了权限 %v", err)
	}
	if _, err := f.s.ArchiveProfile(f.ctx, profile.ID, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveBot(f.ctx, "", domain.BotInput{TemplateProfileID: profile.ID}, key("archived")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("仍可从已归档模板创建 %v", err)
	}
	replayed, err := f.s.SaveBot(f.ctx, "", in, key("copy"))
	if err != nil || replayed.ID != bot.ID {
		t.Fatalf("归档后重试失败 %+v %v", replayed, err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("join"))
	if err != nil || member.ProfileID != "" || member.Role != bot.Role || member.Model != "original" ||
		!slices.Equal(member.Tools, bot.Tools) || !slices.Equal(member.Skills, bot.Skills) {
		t.Fatalf("模板修改或归档影响 Bot %+v %v", member, err)
	}
	edited, err := f.s.SaveBot(f.ctx, bot.ID, domain.BotInput{Name: "小周二号", Role: bot.Role, ProviderID: bot.ProviderID}, key("edit"))
	if err != nil || !slices.Equal(edited.Tools, bot.Tools) || edited.TemplateProfileID != profile.ID {
		t.Fatalf("编辑丢失工具配置或来源 %+v %v", edited, err)
	}
}

func TestBotChannelOverridesAndHistory(t *testing.T) {
	f := newFixture(t)
	old := f.member(t, "同事", domain.Permanent)
	temp := f.member(t, "临时助手", domain.Temporary)
	channel, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "核对"}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	other := domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: channel.ID}
	model := "default-a"
	in := domain.BotInput{Name: "记录员", Role: "记录", ProviderID: "test", Model: &model, Avatar: domain.BotAvatar{Shape: "leaf", Tint: "green"}}
	bot, err := f.s.SaveBot(f.ctx, "", in, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("first"))
	if err != nil || first.BotID != bot.ID || first.Model != model || first.BotOverrides == nil ||
		first.BotOverrides.Model != nil || first.Avatar == nil || *first.Avatar != in.Avatar {
		t.Fatalf("频道没有继承 Bot %+v %v", first, err)
	}
	override := domain.BotOverrides{Role: "只核对数字", Model: &domain.BotModel{ProviderID: "test", Model: "custom", ThinkingLevel: "low"}}
	second, err := f.s.SaveMember(f.ctx, other, "", domain.MemberInput{BotID: bot.ID, BotOverrides: &override}, key("second"))
	if err != nil || second.ID == first.ID || second.BotID != bot.ID || second.Model != "custom" || second.Role != override.Role {
		t.Fatalf("跨频道覆盖失败 %+v %v", second, err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(scope domain.Scope, member domain.ID, message, role, model, thinking string) domain.RunRequest {
		t.Helper()
		sent, err := f.s.SendMessage(f.ctx, scope, domain.MessageInput{Content: message, RecipientMemberIDs: []domain.ID{member}}, key(message))
		if err != nil {
			t.Fatal(err)
		}
		req := nextRun(t, f.p)
		var prompt struct {
			Role string `json:"responsibility"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil || prompt.Role != role || req.Model != model || req.ThinkingLevel != thinking {
			t.Fatalf("实际请求的角色 %q，模型 %q，思考级别 %q，错误 %v", prompt.Role, req.Model, req.ThinkingLevel, err)
		}
		waitForContextRun(t, f, scope, member, sent.Message.ID)
		return req
	}
	send(f.scope, first.ID, "请记录周报", "记录", "default-a", "")
	in.Name, in.Role, model, in.Avatar.Tint = "小记", "总结", "default-b", "blue"
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("edit")); err != nil {
		t.Fatal(err)
	}
	send(f.scope, first.ID, "请总结本周进度", "总结", "default-b", "")
	req := send(other, second.ID, "请检查这组数", "只核对数字", "custom", "low")
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || !slices.ContainsFunc(history.Items, func(m domain.Message) bool { return m.Content == "请记录周报" }) {
		t.Fatalf("更换模型后旧消息丢失 %+v %v", history, err)
	}
	read := func(scope domain.Scope, id domain.ID) domain.Member {
		t.Helper()
		page, err := f.s.MemberDirectory(f.ctx, scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range page.Items {
			if m.ID == id {
				return m
			}
		}
		t.Fatalf("缺少成员 %s", id)
		return domain.Member{}
	}
	if got := read(f.scope, first.ID); got.Role != in.Role || got.Model != model || got.Name != in.Name || *got.Avatar != in.Avatar {
		t.Fatalf("继承频道未跟随默认值 %+v", got)
	}
	if got := read(other, second.ID); got.Role != override.Role || got.Model != "custom" || got.Name != in.Name || *got.Avatar != in.Avatar {
		t.Fatalf("覆盖频道配置被重置 %+v", got)
	}
	runner := domain.BotOverrides{Model: &domain.BotModel{ProviderID: "test"}}
	got, err := f.s.SaveMember(f.ctx, other, second.ID, domain.MemberInput{BotOverrides: &runner}, key("runner"))
	if err != nil || got.Role != in.Role || got.Model != "" || got.ThinkingLevel != "" || got.BotID != bot.ID {
		t.Fatalf("无法单独恢复角色并改用运行器默认模型 %+v %v", got, err)
	}
	got, err = f.s.SaveMember(f.ctx, other, second.ID, domain.MemberInput{BotID: bot.ID, BotOverrides: &domain.BotOverrides{}}, key("reset"))
	if err != nil || got.Model != model || got.Role != in.Role || got.ThinkingLevel != "" {
		t.Fatalf("恢复默认值失败 %+v %v", got, err)
	}
	if _, err := f.s.LeaveMember(f.ctx, other, second.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	in.Name, in.Avatar.Tint = "第三版", "red"
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("rename")); err != nil {
		t.Fatal(err)
	}
	rejoined, err := f.s.SaveMember(f.ctx, other, "", domain.MemberInput{BotID: bot.ID}, key("again"))
	if err != nil || rejoined.ID == second.ID || rejoined.Name != in.Name || *rejoined.Avatar != in.Avatar {
		t.Fatalf("重加应使用新身份和最新配置 %+v %v", rejoined, err)
	}
	if left := read(other, second.ID); left.Status != domain.MemberLeft || left.Name != "小记" ||
		left.Avatar == nil || left.Avatar.Tint != "blue" || left.Model != "" || left.BotOverrides != nil {
		t.Fatalf("离席成员身份被重写或泄露执行配置 %+v", left)
	}
	history, err = f.s.History(f.ctx, other, domain.HistoryQuery{})
	if err != nil || !slices.ContainsFunc(history.Items, func(m domain.Message) bool {
		return m.SenderID == second.ID && m.Content == "已收到"
	}) {
		t.Fatalf("历史消息未保留 %+v %v", history, err)
	}
	sessions, err := f.s.Sessions(f.ctx, other, domain.PageQuery{})
	if err != nil || !slices.ContainsFunc(sessions.Items, func(s domain.Session) bool {
		return s.ID == req.SessionID && s.MemberID == second.ID
	}) {
		t.Fatalf("历史会话未保留 %+v %v", sessions, err)
	}
	for _, initial := range []domain.Member{old, temp} {
		if got := read(f.scope, initial.ID); got.BotID != "" || got.Avatar != nil || got.Name != initial.Name || got.Lifecycle != initial.Lifecycle {
			t.Fatalf("原成员被改写 %+v", got)
		}
	}
}

func TestBotMembershipCannotBeReboundOrDuplicated(t *testing.T) {
	f := newFixture(t)
	old := f.member(t, "原成员", domain.Permanent)
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "专员", Role: "校对", ProviderID: "test"}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []domain.MemberInput{
		{BotID: bot.ID, ProfileID: "other"},
		{BotID: bot.ID, Lifecycle: domain.Temporary},
		{BotID: bot.ID, Name: "冒用"},
		{BotID: bot.ID, Tools: []domain.ToolName{domain.ToolCreateSkillDraft}},
		{BotID: bot.ID, BotOverrides: &domain.BotOverrides{Model: &domain.BotModel{Model: "missing-provider"}}},
		{BotOverrides: &domain.BotOverrides{}, Name: "普通成员", ProviderID: "test"},
	} {
		if _, err := f.s.SaveMember(f.ctx, f.scope, "", invalid, key("invalid")); !errors.Is(err, domain.Invalid) {
			t.Fatalf("无效绑定 %+v 得到 %v", invalid, err)
		}
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, old.ID, domain.MemberInput{BotID: bot.ID}, key("attach")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("原成员被替换 %v", err)
	}
	results := make(chan error, 2)
	for _, token := range []string{"one", "two"} {
		go func() {
			_, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key(token))
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, domain.Conflict) || b == nil && errors.Is(a, domain.Conflict)) {
		t.Fatalf("同频道重复加入的结果 %v %v", a, b)
	}
	page, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("并发加入产生多余成员 %+v %v", page, err)
	}
	for _, m := range page.Items {
		if m.ID == old.ID {
			continue
		}
		if m.BotID != bot.ID {
			t.Fatalf("成员丢失 Bot 身份 %+v", m)
		}
		if _, err := f.s.SaveMember(f.ctx, f.scope, m.ID, domain.MemberInput{BotID: "other"}, key("swap")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("允许替换 Bot %v", err)
		}
	}
}

func TestBotRespectsChannelAccount(t *testing.T) {
	f := newFixture(t)
	template, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "校对", Role: "校对", ProviderID: "test"}, key("template"))
	if err != nil {
		t.Fatal(err)
	}
	account := domain.ProviderAccount{ID: "fixed", Label: "私有账号名", ProviderID: "test", Priority: 1, Revision: 1, AuthRevision: 1}
	policy := domain.AccountPolicy{AccountID: account.ID}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if err := tx.SaveProviderAccount(account); err != nil {
			return err
		}
		return tx.SaveAccountPolicy("profile", template.ID, policy)
	}); err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{TemplateProfileID: template.ID}, key("copy"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("join"))
	if err != nil || member.AssignedAccount.AccountID != "" {
		t.Fatalf("复制模板不应复制固定账号 %v", err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveAccountPolicy("member", member.ID, policy)
	}); err != nil {
		t.Fatal(err)
	}
	edit := domain.BotInput{Name: "换服务商", Role: "核对", ProviderID: "other"}
	checkConflict := func(recovery string) {
		t.Helper()
		_, err := f.s.SaveBot(f.ctx, bot.ID, edit, key("switch"))
		if !errors.Is(err, domain.Conflict) {
			t.Fatalf("允许沿用其他服务商的固定账号 %v", err)
		}
		for _, detail := range []string{"项目「测试」", "频道「群」", "跟随默认账号", "原来的 Agent", recovery} {
			if !strings.Contains(err.Error(), detail) {
				t.Fatalf("账号冲突缺少 %q，得到 %v", detail, err)
			}
		}
		if strings.Contains(err.Error(), account.Label) || strings.Contains(err.Error(), string(account.ID)) ||
			recovery == "" && strings.Contains(err.Error(), "恢复") {
			t.Fatalf("账号冲突暴露账号或错误提示恢复 %v", err)
		}
	}
	checkConflict("")
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive-channel")); err != nil {
		t.Fatal(err)
	}
	checkConflict("先恢复频道")
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive-project")); err != nil {
		t.Fatal(err)
	}
	checkConflict("先恢复项目和频道")
	archived = false
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("restore-project")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("restore-channel")); err != nil {
		t.Fatal(err)
	}
	unchanged, err := f.s.Bot(f.ctx, bot.ID)
	if err != nil || unchanged.ProviderID != "test" || unchanged.Name != bot.Name {
		t.Fatalf("切换失败时 Bot 资料未回滚 %+v %v", unchanged, err)
	}
	pin := domain.BotOverrides{Model: &domain.BotModel{ProviderID: "test", Model: "channel"}}
	if _, err := f.s.SaveMember(f.ctx, f.scope, member.ID, domain.MemberInput{BotOverrides: &pin}, key("pin")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveBot(f.ctx, bot.ID, edit, key("switch")); err != nil {
		t.Fatal(err)
	}
	page, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].ProviderID != "test" || page.Items[0].AssignedAccount != policy {
		t.Fatalf("频道账号和模型被覆盖 %+v %v", page, err)
	}
}

func TestBotPreservesArchivedMembersUntilRestore(t *testing.T) {
	f := newFixture(t)
	in := domain.BotInput{Name: "原名称", Role: "检查", ProviderID: "test"}
	bot, err := f.s.SaveBot(f.ctx, "", in, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	archive := func(project, archived bool, id string) {
		t.Helper()
		input := domain.ScopeUpdate{Archived: &archived}
		var err error
		if project {
			_, err = f.s.UpdateProject(f.ctx, f.scope.ProjectID, input, key(id))
		} else {
			_, err = f.s.UpdateChannel(f.ctx, f.scope, input, key(id))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string) {
		t.Helper()
		page, err := f.s.MemberDirectory(f.ctx, f.scope, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != member.ID || page.Items[0].Name != name {
			t.Fatalf("成员资料不符，期望 %q，得到 %+v %v", name, page, err)
		}
	}
	archive(false, true, "archive-channel")
	archive(true, true, "archive-project")
	in.Name = "新名称"
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("rename")); err != nil {
		t.Fatal(err)
	}
	check("原名称")
	archive(true, false, "restore-project")
	check("原名称")
	archive(false, false, "restore-channel")
	check("新名称")
	archive(true, true, "archive-project-2")
	in.Name = "最终名称"
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("rename-again")); err != nil {
		t.Fatal(err)
	}
	check("新名称")
	archive(true, false, "restore-project-2")
	check("最终名称")
}

func TestBotCreationGreeting(t *testing.T) {
	for _, tc := range []struct{ name, role, model, locale, greeting string }{
		{"小林", "核对数据", "tables", "zh-CN", "小林在，今天要核对哪张表？"},
		{"Leaf", "Copy editor", "editor", "en-US", "Hi, what would you like me to proofread?"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			release := make(chan struct{})
			f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
				select {
				case <-release:
					return tc.greeting
				case <-ctx.Done():
					return ""
				}
			})
			api := libraryAPI(t, f)
			input := domain.BotInput{Name: tc.name, Role: tc.role, ProviderID: "test", Model: &tc.model, GreetingLocale: tc.locale}
			create := func() domain.Bot {
				t.Helper()
				return libraryResponse[domain.Bot](t, libraryRequest(t, api, "POST", "/api/v1/bots", tc.name, "", input), 201)
			}
			bot := create()
			if replay := create(); replay.ID != bot.ID || replay.PrimaryChatID != bot.PrimaryChatID {
				t.Fatal("重试创建了新 Bot 或私聊")
			}
			checkinsFor(t, f, bot.ID)
			chat, err := f.s.OpenPrimaryChat(f.ctx, bot.ID, key("open"))
			if err != nil || chat.BotID != bot.ID || chat.ID != bot.PrimaryChatID || chat.ProjectID != "" || chat.Unread != 0 || chat.LastMessageID != "" {
				t.Fatal("问候生成前私聊应为空", chat, err)
			}
			req := nextRun(t, f.p)
			var prompt struct{ Name, Role, Locale string }
			if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil || prompt.Name != tc.name || prompt.Role != tc.role || prompt.Locale != tc.locale ||
				req.ProviderID != input.ProviderID || req.Model != tc.model || !req.SingleUse || req.OpenQuestion != nil || req.MCPToken != "" {
				t.Fatal("问候的角色、语言、模型或权限错误", req.Prompt, req.Model, err)
			}
			history, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
			if err != nil || len(history.Items) != 0 {
				t.Fatal("内部请求出现在聊天记录中", history, err)
			}
			close(release)
			run := f.directState(t, chat.ID, domain.RunSucceeded)
			if _, err := f.s.SaveBot(f.ctx, bot.ID, input, key("invalid")); !errors.Is(err, domain.Invalid) {
				t.Fatal("编辑 Bot 不应允许再次发送问候", err)
			}
			if _, err := f.s.SaveBot(f.ctx, bot.ID, domain.BotInput{Name: tc.name, Role: "新角色", ProviderID: "test"}, key("edit")); err != nil {
				t.Fatal(err)
			}
			history, err = f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
			if err != nil || len(history.Items) != 1 || len(f.p.runs) != 0 {
				t.Fatal("创建后应只有一条问候", history, err)
			}
			if msg := history.Items[0]; msg.SourceKind != domain.SourceMember || msg.SenderID != bot.ID || msg.Content != tc.greeting {
				t.Fatal("问候身份或内容不符", msg)
			}
			usage, err := f.s.Usage(f.ctx, domain.UsageQuery{RunID: run.TurnID})
			if err != nil || len(usage.Items) != 1 || usage.Items[0].BotID != bot.ID || usage.Totals.Input != 100 ||
				usage.Items[0].MessageID != "" || usage.Items[0].ReplyMessageID != history.Items[0].ID {
				t.Fatal("问候用量未归入新 Bot", usage, err)
			}
		})
	}
}

func TestBotGreetingQueueSurvivesRestart(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	reopenFixture(t, &f)
	input := domain.BotInput{Name: "小林", Role: "检查进度", ProviderID: "test", GreetingLocale: "zh-CN"}
	bot, err := f.s.SaveBot(f.ctx, "", input, key("queued"))
	if err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if again, err := f.s.SaveBot(f.ctx, "", input, key("queued")); err != nil || again.PrimaryChatID != bot.PrimaryChatID {
		t.Fatal("重启后没有复用私聊", err)
	}
	f.directState(t, bot.PrimaryChatID, domain.RunSucceeded)
	first := nextRun(t, f.p)
	f.directSend(t, bot.PrimaryChatID, "接下来做什么？")
	next := nextRun(t, f.p)
	f.directState(t, bot.PrimaryChatID, domain.RunSucceeded)
	var packet struct{ Messages []domain.Message }
	if err := json.Unmarshal([]byte(next.Prompt), &packet); err != nil || len(packet.Messages) != 2 ||
		packet.Messages[0].SenderID != bot.ID || packet.Messages[1].SourceKind != domain.SourceUser ||
		first.SessionID == next.SessionID || next.NativeSessionID != "" || next.SingleUse || len(f.p.runs) != 0 {
		t.Fatal("首轮对话未沿用实际问候，或重放了内部请求", err, next.Prompt)
	}
}

func TestBotGreetingUnavailable(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	input := domain.BotInput{Name: "小叶", Role: "编辑", ProviderID: "offline", GreetingLocale: "zh-CN"}
	bot, err := f.s.SaveBot(f.ctx, "", input, key("offline"))
	if err != nil || bot.PrimaryChatID == "" {
		t.Fatal("离线时应保留 Bot 及主聊", err)
	}
	f.directState(t, bot.PrimaryChatID, domain.RunFailed)
	history, err := f.s.DirectHistory(f.ctx, bot.PrimaryChatID, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 1 || history.Items[0].SourceKind != domain.SourcePlatform ||
		history.Items[0].ReplyToMessageID != "" || len(f.p.runs) != 0 {
		t.Fatal("不可用时只能提示错误，不得伪造问候或改用其他 Agent", history, err)
	}
	log, err := f.s.BotWorkLog(f.ctx, bot.ID, domain.BotWorkQuery{})
	if err != nil || len(log.Items) != 1 || log.Items[0].Source.MessageID != history.Items[0].ID {
		t.Fatal("工作日志没有定位到问候失败通知", log, err)
	}
}

func TestWorkspacePrimaryBot(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	create := func(name string) domain.Bot {
		t.Helper()
		input := domain.BotInput{Name: name, Role: "核对", ProviderID: "test"}
		return libraryResponse[domain.Bot](t, libraryRequest(t, api, "POST", "/api/v1/bots", name, "", input), 201)
	}
	first, second := create("周报"), create("安全")
	if !first.Primary || second.Primary {
		t.Fatalf("应自动选定首个 Bot，收到 %+v 和 %+v", first, second)
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 0 || first.PrimaryChatID != "" || second.PrimaryChatID != "" {
		t.Fatal("未请求问候时不应自动创建私聊", chats, err)
	}
	chat := f.directChat(t, first.ID, "", "主会话")
	path := func(id domain.ID) string { return "/api/v1/bots/" + string(id) + "/primary" }
	for _, check := range []struct {
		id     domain.ID
		token  string
		status int
	}{{second.ID, "agent", 403}, {"missing", "", 404}} {
		response := libraryRequest(t, api, "PUT", path(check.id), "denied", check.token, struct{}{})
		if response.Code != check.status {
			t.Fatalf("请求状态 %d，期望 %d", response.Code, check.status)
		}
	}
	choose := func(id domain.ID, request string) {
		t.Helper()
		result := libraryResponse[domain.Bot](t, libraryRequest(t, api, "PUT", path(id), request, "", struct{}{}), 200)
		if !result.Primary || result.ID != id {
			t.Fatalf("设置主 Bot 的回执有误 %+v", result)
		}
	}
	choose(second.ID, "switch")
	choose(first.ID, "restore")
	choose(second.ID, "switch")
	current := libraryResponse[domain.Conversations](t, libraryRequest(t, api, "GET", "/api/v1/conversations", "", "", nil), 200)
	if len(current.Bots) != 2 || current.Bots[0].ID != first.ID || !current.Bots[0].Primary ||
		current.Bots[1].Primary || current.Bots[0].PrimaryChatID != chat.ID || current.Bots[1].PrimaryChatID != "" {
		t.Fatalf("旧回执覆盖主 Bot 或改动了主会话 %+v", current.Bots)
	}
}

func TestBotRosterAcrossConversations(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	leader := f.documentBot(t, "总管")
	summary := "核对数字"
	peer, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "数据同事", Role: "内部处理习惯 secret=not-for-the-team",
		PublicRole: &summary, ProviderID: "test", Skills: []string{"hidden-skill"}}, key("peer"))
	if err != nil {
		t.Fatal(err)
	}
	f.saveDocument(t, peer.ID, f.readDocument(t, peer.ID, domain.SoulDocument), "保密偏好", "private")
	f.directSend(t, f.directChat(t, peer.ID, "", "专属会话").ID, "未公开的对话")
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, "内部处理习惯") {
		t.Fatal("Bot 本人没有收到自己的角色配置")
	}
	chat := f.directChat(t, leader, "", "分工")
	check := func(text string, primary domain.ID, name, role string) {
		t.Helper()
		f.directSend(t, chat.ID, text)
		req := nextRun(t, f.p)
		var prompt struct {
			Roster []domain.BotRosterEntry `json:"workspace_bots"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil || len(prompt.Roster) != 2 {
			t.Fatalf("私聊没有收到当前 Bot 名册 %v %d", err, len(prompt.Roster))
		}
		self, other := prompt.Roster[0], prompt.Roster[1]
		if self.ID != leader || !self.Self || self.Primary != (primary == leader) || other.ID != peer.ID || other.Name != name ||
			other.Self || other.Primary != (primary == peer.ID) || other.Role != role {
			t.Fatal("私聊收到的 Bot 身份和职责不符")
		}
		for _, hidden := range []string{"内部处理习惯", "not-for-the-team", "未公开的对话", "保密偏好", "hidden-skill"} {
			if strings.Contains(req.Prompt+req.SystemPrompt, hidden) {
				t.Fatal("花名册泄露了其他 Bot 的私有内容")
			}
		}
		if strings.Contains(req.SystemPrompt, name) || req.MCPToken != "" {
			t.Fatal("将花名册当作指令或扩大了私聊权限")
		}
	}
	check("谁可以核对数字", leader, peer.Name, summary)
	if _, err := f.s.SetPrimaryBot(f.ctx, peer.ID, key("promote")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveBot(f.ctx, peer.ID, domain.BotInput{Name: "统计同事", Role: peer.Role, ProviderID: peer.ProviderID}, key("rename")); err != nil {
		t.Fatal(err)
	}
	check("现在谁负责协调", peer.ID, "统计同事", summary)
	empty := ""
	if _, err := f.s.SaveBot(f.ctx, peer.ID, domain.BotInput{Name: "统计同事", Role: peer.Role, ProviderID: peer.ProviderID, PublicRole: &empty}, key("clear")); err != nil {
		t.Fatal(err)
	}
	check("再看一下名册", peer.ID, "统计同事", "")
}

func TestPublicBotRoleValidation(t *testing.T) {
	f := newFixture(t)
	summary := strings.Repeat("审", 80)
	input := domain.BotInput{Name: "复核", Role: "仅使用本月数据", PublicRole: &summary, ProviderID: "test"}
	bot, err := f.s.SaveBot(f.ctx, "", input, key("create"))
	if err != nil || bot.PublicRole != summary || !bot.Primary {
		t.Fatalf("未保存首个 Bot 及其公开职责 %+v %v", bot, err)
	}
	for _, bad := range []string{summary + "阅", "校对\n私人笔记", "password=private-example"} {
		input.PublicRole = &bad
		if _, err := f.s.SaveBot(f.ctx, bot.ID, input, key("invalid")); !errors.Is(err, domain.Invalid) {
			t.Fatalf("未拒绝无效公开职责 %v", err)
		}
	}
	stored, err := f.s.Bot(f.ctx, bot.ID)
	if err != nil || stored.PublicRole != summary || stored.Role != input.Role || !stored.Primary {
		t.Fatal("无效写入改变了原有配置")
	}
}

func TestBotRosterOnlyForBotMembers(t *testing.T) {
	f := newFixture(t)
	leader := f.documentBot(t, "总管")
	peer := f.documentBot(t, "专员")
	override := &domain.BotOverrides{Role: "只检查日期"}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: peer, BotOverrides: override}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	ordinary := f.member(t, "其他成员", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := f.referenceTurn(t, member, "", "你知道谁是主 Bot 吗")
	var prompt struct {
		Role   string                  `json:"responsibility"`
		Roster []domain.BotRosterEntry `json:"workspace_bots"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil || len(prompt.Roster) != 2 ||
		prompt.Role != override.Role || prompt.Roster[0].ID != peer || !prompt.Roster[0].Self || prompt.Roster[0].Role != "" ||
		prompt.Roster[1].ID != leader || !prompt.Roster[1].Primary || prompt.Roster[1].Role != "" {
		t.Fatalf("频道 Bot 身份、局部角色或主 Bot 有误 %+v %v", prompt.Roster, err)
	}
	other := f.referenceTurn(t, ordinary, "", "检查原文")
	if strings.Contains(other.Prompt, "workspace_bots") || strings.Contains(other.Prompt, string(leader)) {
		t.Fatal("普通成员收到了工作区 Bot 名册")
	}
	if strings.Contains(other.Prompt, override.Role) {
		t.Fatal("普通成员收到了未公开的局部角色")
	}
}

func TestBotChannelPublicRole(t *testing.T) {
	const private = "只给专员的私有规则"
	const assigned = "仅本频道内给专员的规则"
	const skill = "private-skill"
	const shared = "核对账单"
	checkPeer := func(where, text string) {
		t.Helper()
		if !strings.Contains(text, shared) || strings.Contains(text, private) || strings.Contains(text, assigned) || strings.Contains(text, skill) {
			t.Errorf("%s 缺少公开职责或泄露了专员的私有资料", where)
		}
	}
	routes := make(chan string, 1)
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		routes <- req.Prompt()
		return fixtureDiscussion(ctx, req)
	}), "")
	ready := budgetedDiscussionProvider(f)
	lead, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "总管", Role: "仅限总管的规则", ProviderID: "test"}, key("lead"))
	if err != nil {
		t.Fatal(err)
	}
	leader := f.joinReferenceBot(t, lead.ID)
	role := shared
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "专员", Role: private, ProviderID: "test", PublicRole: &role, Skills: []string{skill}}, key("peer"))
	if err != nil {
		t.Fatal(err)
	}
	peer, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID, BotOverrides: &domain.BotOverrides{Role: assigned}}, key("join peer"))
	if err != nil {
		t.Fatal(err)
	}
	ordinary := f.member(t, "同事", domain.Permanent)
	sent := f.routedMessage(t, domain.MessageInput{Content: "看看这笔支出"}, key("route"), fixtureRouteSpec{SpeakerNames: []string{lead.Name}})
	select {
	case text := <-routes:
		checkPeer("自动路由", text)
		if strings.Contains(text, lead.Role) || !strings.Contains(text, ordinary.Role) {
			t.Error("路由泄露了未公开的总管角色或丢失普通成员职责")
		}
	default:
		t.Fatal("未进行自动路由")
	}
	setChatDefault(t, f, leader.ID, "default")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := takeDispatchedDiscussionRuns(t, f, ready, leader)[leader.ID]
	defer close(run.finish)
	checkPeer("接话提示", run.request.Prompt+run.request.SystemPrompt)
	if !strings.Contains(run.request.Prompt, lead.Role) {
		t.Error("总管没有收到本人的私有职责")
	}
	checkTool := func(call domain.MemberCall) any {
		t.Helper()
		value, err := f.s.CallMemberTool(f.ctx, run.id, call)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		checkPeer(string(call.Name), string(data))
		return value
	}
	checkTool(domain.MemberCall{Name: domain.ToolListMembers, Input: domain.ToolPage{}})
	for _, in := range []domain.ToolCreateMemberInput{
		{ToolWrite: domain.ToolWrite{IdempotencyKey: "invite"}, InviteMemberID: peer.ID},
		{ToolWrite: domain.ToolWrite{IdempotencyKey: "by role"}, Role: shared},
	} {
		call := domain.MemberCall{Name: domain.ToolCreateMember, Input: in, PayloadSHA256: key(in.IdempotencyKey).PayloadSHA256}
		if got := checkTool(call).(domain.Member); got.ID != peer.ID || got.Role != shared {
			t.Error("未按公开职责复用同一名专员")
		}
		if in.InviteMemberID != "" {
			role = ""
			update := domain.BotInput{Name: bot.Name, Role: bot.Role, PublicRole: &role, ProviderID: bot.ProviderID}
			if _, err := f.s.SaveBot(f.ctx, bot.ID, update, key("clear role")); err != nil {
				t.Fatal(err)
			}
			replayed, err := f.s.CallMemberTool(f.ctx, run.id, call)
			if err != nil || replayed.(domain.Member).ID != peer.ID || replayed.(domain.Member).Role != "" {
				t.Fatalf("重读邀请时未保留原成员或披露了已撤销的职责 %v", err)
			}
			role = shared
			if _, err := f.s.SaveBot(f.ctx, bot.ID, update, key("restore role")); err != nil {
				t.Fatal(err)
			}
		}
	}
	run.finish <- "收到"
	waitForContextRun(t, f, f.scope, leader.ID, sent.Message.ID)
	f.message(t, domain.MessageInput{Content: "你们讨论一下当前项目的技术栈"}, key("discuss"))
	discussion := takeDispatchedDiscussionRuns(t, f, ready, leader)[leader.ID]
	defer close(discussion.finish)
	checkPeer("讨论提示", discussion.request.Prompt+discussion.request.SystemPrompt)
	var packet struct {
		Teammates []contextpack.Teammate
	}
	if err := json.Unmarshal([]byte(discussion.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	roles := map[domain.ID]string{}
	for _, member := range packet.Teammates {
		if member.Discussion != nil {
			roles[member.ID] = member.Role
		}
	}
	if roles[peer.ID] != shared || roles[ordinary.ID] != ordinary.Role {
		t.Error("讨论候选未显示专员公开职责和普通成员职责")
	}
}

func TestBotRouteRevokedRoleBeforeRecovery(t *testing.T) {
	testBotRouteRecovery(t, func(in *domain.BotInput) { *in.PublicRole = "" })
}

func TestBotRouteRenamedBeforeRecovery(t *testing.T) {
	testBotRouteRecovery(t, func(in *domain.BotInput) { in.Name = "核账专员" })
}

func testBotRouteRecovery(t *testing.T, change func(*domain.BotInput)) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls++
		cancel()
		return fixtureDiscussion(ctx, req)
	}), "")
	role := "已经公开的职责"
	in := domain.BotInput{Name: "会计", Role: "个人处理流程", ProviderID: "test", PublicRole: &role}
	bot, err := f.s.SaveBot(f.ctx, "", in, key("save"))
	if err != nil {
		t.Fatal(err)
	}
	f.joinReferenceBot(t, bot.ID)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	sent := f.message(t, domain.MessageInput{Content: "请帮忙看看这张表格"}, key("route"))
	if err := f.s.AdvanceMessageRouteForTest(ctx, f.scope, sent.Message.ID); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("未中断已开始的路由 %v，调用次数 %d", err, calls)
	}
	change(&in)
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("clear")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.AdvanceMessageRouteForTest(f.ctx, f.scope, sent.Message.ID); err != nil || calls != 1 {
		t.Fatalf("过期的公开资料再次进入路由 %v，调用次数 %d", err, calls)
	}
	routeMessage(t, f, sent.Message.ID, domain.MessageRouteUnavailable)
}

func TestChannelBotPeerSessionVisibility(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "负责人", domain.Permanent)
	setChatDefault(t, f, owner.ID, "default")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var previous domain.ID
	send := func(text string, resume bool) {
		t.Helper()
		req := f.referenceTurn(t, owner, "", text)
		if (req.NativeSessionID != "") != resume || (req.SessionID == previous) != resume {
			t.Errorf("%s，实际原生续接 %t，相同会话 %t，预期续接 %t", text, req.NativeSessionID != "", req.SessionID == previous, resume)
		}
		previous = req.SessionID
	}
	send("普通成员开始核对", false)
	role := "核对支出"
	in := domain.BotInput{Name: "会计", Role: "先读小票", PublicRole: &role, ProviderID: "test"}
	bot, err := f.s.SaveBot(f.ctx, "", in, key("add"))
	if err != nil {
		t.Fatal(err)
	}
	send("同事没有加入频道", true)
	peer := f.joinReferenceBot(t, bot.ID)
	send("同事加入后再核对", false)
	send("询问会计手头工作", true)
	in.Role = "先看发票"
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("private")); err != nil {
		t.Fatal(err)
	}
	send("仅调整同事的私有职责", true)
	role = ""
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("withdraw")); err != nil {
		t.Fatal(err)
	}
	send("同事撤回了公开职责", false)
	send("按照新分工继续", true)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, peer.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	send("同事离开频道", false)
	send("继续独立核对", true)
}

func TestBotPublicFieldsRejectCredentials(t *testing.T) {
	f := newFixture(t)
	role := "密码管理"
	in := domain.BotInput{Name: "密码管理员", Role: "保管自己的笔记", PublicRole: &role, ProviderID: "test"}
	bot, err := f.s.SaveBot(f.ctx, "", in, key("save"))
	if err != nil || bot.PublicRole != role || bot.Name != in.Name {
		t.Fatalf("不应拒绝正常的管理职责 %v", err)
	}
	for _, example := range []string{
		"密码：演示用假值", "Cookie: theme=light; SID=fixture", "https://example.invalid/p?view=demo", "Bearer 'fixture'",
		"口令＝仅测试", "访问令牌　＝　仅测试", "Cookie＝theme＝light； SID＝fixture",
		"//example.invalid/p?view=demo", "//example.invalid/p#demo",
	} {
		for _, field := range []string{"公开职责", "名称"} {
			update := in
			if field == "名称" {
				update.Name = example
			} else {
				update.PublicRole = &example
			}
			if _, err := f.s.SaveBot(f.ctx, bot.ID, update, key(field+example)); !errors.Is(err, domain.Invalid) {
				t.Errorf("%s 接受了带有凭据或敏感参数的内容", field)
			}
		}
	}
}

func TestBotPublicFieldsRedactLegacyData(t *testing.T) {
	f := newFixture(t)
	leader := f.joinReferenceBot(t, f.documentBot(t, "总管"))
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "校对", Role: "个人规则", ProviderID: "test"}, key("save"))
	if err != nil {
		t.Fatal(err)
	}
	bot.Name = "校对 密码：fixture-private 口令＝fixture-private"
	bot.PublicRole = "核对 Cookie: theme=light; SID=fixture-private；　 ID＝　\"test fixture-private\" //example.invalid/p?view=fixture-private"
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveBot(bot) }); err != nil {
		t.Fatal(err)
	}
	peer := f.joinReferenceBot(t, bot.ID)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := f.referenceTurn(t, leader, "", "有哪些同事")
	var packet struct {
		Teammates []contextpack.Teammate
		Roster    []domain.BotRosterEntry `json:"workspace_bots"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if len(packet.Teammates) != 1 || packet.Teammates[0].ID != peer.ID || len(packet.Roster) != 2 ||
		packet.Roster[1].ID != bot.ID || !strings.Contains(packet.Roster[1].Name, "校对") || !strings.Contains(packet.Roster[1].Role, "核对") ||
		packet.Teammates[0].Name != packet.Roster[1].Name || packet.Teammates[0].Role != packet.Roster[1].Role ||
		strings.Contains(req.Prompt+req.SystemPrompt, "fixture-private") {
		t.Fatal("旧资料在频道和工作区名册未被一致地脱敏")
	}
}

func TestBotPeerSessionIgnoresRosterRanking(t *testing.T) {
	f := newFixture(t)
	leader := f.joinReferenceBot(t, f.documentBot(t, "总管"))
	one := f.joinReferenceBot(t, f.documentBot(t, "审校"))
	two := f.joinReferenceBot(t, f.documentBot(t, "调研"))
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	query := func(peer domain.Member) domain.RunRequest {
		t.Helper()
		req := f.referenceTurn(t, leader, "", "能找到"+peer.Name+"吗")
		var packet struct {
			Roster []domain.BotRosterEntry `json:"workspace_bots"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Roster) != 3 || packet.Roster[1].ID != peer.BotID {
			t.Fatalf("当轮点名没有改变候选排列 %v", err)
		}
		return req
	}
	first, next := query(one), query(two)
	if first.NativeSessionID != "" || next.NativeSessionID == "" || first.SessionID != next.SessionID {
		t.Fatal("同一组公开分工因本轮查询顺序而丢失会话")
	}
}

func TestBotChecksModelBeforeSaving(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	reopenFixture(t, &f)
	driver := f.executor.(*directTestDriver)
	driver.status.Models = []domain.ProviderModel{
		{ID: "other", ThinkingLevels: []string{"medium"}},
		{ID: "magpie/mac/group/deepseek", IsDefault: true, ThinkingLevels: []string{"high"}},
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	level := "medium"
	input := domain.BotInput{Name: "小叶", Role: "编辑", ProviderID: "test", ThinkingLevel: &level, GreetingLocale: "zh-CN"}
	if _, err := f.s.SaveBot(f.ctx, "", input, key("unsupported")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("默认模型不支持所选等级，创建应失败，收到 %v", err)
	}
	level, input.GreetingLocale = "high", ""
	bot, err := f.s.SaveBot(f.ctx, "", input, key("valid"))
	if err != nil {
		t.Fatal(err)
	}
	input.Model = &driver.status.Models[0].ID
	if _, err := f.s.SaveBot(f.ctx, bot.ID, input, key("invalid-edit")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("显式模型不支持所选等级，编辑应失败，收到 %v", err)
	}
	saved, err := f.s.Bot(f.ctx, bot.ID)
	if err != nil || saved.Model != "" || saved.ThinkingLevel != "high" || len(f.p.runs) != 0 {
		t.Fatal("无效选择改变了已有配置或启动了问候", err)
	}
}

func TestBotChannelFollowsCurrentDefault(t *testing.T) {
	f := newFixture(t)
	driver := &directTestDriver{testProvider: f.p, status: installedProvider}
	f.executor = driver
	start := func(id string) {
		t.Helper()
		reopenFixture(t, &f)
		driver.status.Models = []domain.ProviderModel{{ID: id, IsDefault: true, ThinkingLevels: []string{"high"}}}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	start("first")
	level := "high"
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "小叶", Role: "编辑", ProviderID: "test", ThinkingLevel: &level}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	send := func(text string) domain.RunRequest {
		t.Helper()
		msg := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(text))
		req := nextRun(t, f.p)
		waitForContextRun(t, f, f.scope, member.ID, msg.Message.ID)
		if req.Model != "" || req.ThinkingLevel != level {
			t.Fatalf("模型或思考等级被改写 %q %q", req.Model, req.ThinkingLevel)
		}
		return req
	}
	first := send("检查")
	if next := send("继续"); next.SessionID != first.SessionID || next.NativeSessionID == "" {
		t.Fatal("配置未变时没有续接原生会话")
	}
	start("second")
	if next := send("更换默认模型"); next.SessionID == first.SessionID || next.NativeSessionID != "" {
		t.Fatal("更换默认模型后复用了旧模型的原生会话")
	}
}
