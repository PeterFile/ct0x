package platform_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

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
