package platform_test

import (
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestWorkspaceSkillAccessStopsPinnedLoad(t *testing.T) {
	f := newFixture(t)
	skill, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: "review", Content: skillMarkdown("review", "核对报告")}, key("skill"))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "核对", Role: "检查", ProviderID: "test", Skills: []string{string(skill.ID)}}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := startBotCoordinator(t, f, f.scope, bot, ready)
	check := func(want bool) {
		t.Helper()
		value, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolLoadSkill, Input: domain.ToolLoadSkillInput{SnapshotID: skill.ID}})
		if want && (err != nil || value.(domain.ToolLoadSkillResult).Content != skill.Content || value.(domain.ToolLoadSkillResult).Skill.Access != nil) ||
			!want && !errors.Is(err, domain.Forbidden) {
			t.Fatalf("已绑定技能读取结果与当前权限不符 %v %v %v", want, value, err)
		}
	}
	check(true)
	server := libraryAPI(t, f)
	path := "/api/v1/skills/" + string(skill.ID) + "/access"
	change := func(v int, action string, status int) domain.SkillSnapshot {
		t.Helper()
		response := libraryRequest(t, server, "PUT", path, action, "", map[string]any{"version": v, "action": action})
		if response.Code != status {
			t.Fatalf("技能设置 %s 返回 %d %s", action, response.Code, response.Body.String())
		}
		if status != 200 {
			return domain.SkillSnapshot{}
		}
		return libraryResponse[domain.SkillSnapshot](t, response, status)
	}
	for range 2 {
		changed := change(0, "disable", 200)
		if changed.Access == nil || !changed.Access.Disabled || changed.Access.Version != 1 || changed.ID != skill.ID {
			t.Fatalf("停用回执与版本不符 %v", changed)
		}
		check(false)
	}
	change(0, "all", 412)
	check(false)
	change(1, "enable", 200)
	check(true)
	change(2, "remove", 200)
	check(false)
	change(3, "restore", 200)
	check(true)
}

func TestWorkspaceSkillScopeSurvivesUpdatesAndRestart(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	const name = "check-table"
	empty := domain.ID("")
	input := domain.SkillInput{Name: name, Content: skillMarkdown(name, "核查表格"), CurrentID: &empty}
	first, err := f.s.SaveSkill(f.ctx, input, key("create"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveSkill(f.ctx, input, key("duplicate")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("不应覆盖已保存技能 %v", err)
	}
	create := func(label string) domain.Bot {
		bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: label, Role: "校对", ProviderID: "test", Skills: []string{name}}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		return bot
	}
	one, two := create("核对"), create("复审")
	a, b := f.directChat(t, one.ID, "", "报告甲"), f.directChat(t, two.ID, "", "报告乙")
	directSkillTurn(t, f, a, "第一份", false, first)
	directSkillTurn(t, f, b, "第二份", false, first)
	update := func(id domain.ID, version int64, action string, bots ...domain.ID) error {
		t.Helper()
		_, err := f.s.SetSkillAccess(f.ctx, id, domain.SkillAccessInput{Version: &version, Action: action, BotIDs: bots}, key(action+string(id)))
		return err
	}
	if err := update(first.ID, 0, "limit", one.ID); err != nil {
		t.Fatal(err)
	}
	directSkillTurn(t, f, b, "第三份", false)
	input.CurrentID = &first.ID
	input.Content = skillMarkdown(name, "逐列检查")
	second, err := f.s.SaveSkill(f.ctx, input, key("edit"))
	if err != nil || second.ID == first.ID || second.Access == nil || !slices.Equal(second.Access.BotIDs, []domain.ID{one.ID}) {
		t.Fatalf("更新后范围有变 %v %v", second, err)
	}
	page, err := f.s.InstalledSkills(f.ctx, name, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != second.ID || page.Items[0].Content != "" {
		t.Fatalf("已安装列表只能展示当前版本的摘要 %v %v", page, err)
	}
	if err := update(first.ID, 1, "all"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("旧版不能覆盖使用范围 %v", err)
	}
	directSkillTurn(t, f, a, "第四份", false, second)
	if err := update(second.ID, 1, "disable"); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	directSkillTurn(t, f, a, "第五份", false)
	if err := update(second.ID, 2, "enable"); err != nil {
		t.Fatal(err)
	}
	directSkillTurn(t, f, a, "第六份", false, second)
	directSkillTurn(t, f, b, "第七份", true)
	if err := update(second.ID, 3, "all"); err != nil {
		t.Fatal(err)
	}
	directSkillTurn(t, f, b, "第八份", false, second)
}

func TestWorkspaceSkillAccessScopeAndWatch(t *testing.T) {
	f := newFixture(t)
	server := libraryAPI(t, f)
	name := "access-review"
	in := domain.SkillInput{Name: name, Content: skillMarkdown(name, "核查"), ProjectID: f.scope.ProjectID}
	project, err := f.s.SaveSkill(f.ctx, in, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	path := func(id domain.ID) string { return "/api/v1/skills/" + string(id) + "/access" }
	body := map[string]any{"action": "disable", "version": 0}
	if got := libraryRequest(t, server, "PUT", path(project.ID), "blocked", "", body); got.Code != 404 {
		t.Fatalf("不能从全局修改项目技能 %d", got.Code)
	}
	dir := t.TempDir()
	writeImportFixture(t, dir, name, "初始")
	_, choices := previewImport(t, f, domain.SkillPreviewInput{SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: dir}})
	on := true
	choices.WatchLocal = &on
	first := confirmImport(t, f, choices, "import")[0]
	if got := libraryRequest(t, server, "PUT", path(first.ID), "blocked", "member", body); got.Code != 403 {
		t.Fatalf("Agent 不能自行更改技能范围 %d", got.Code)
	}
	stopped := libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "PUT", path(first.ID), "disable", "", body), 200)
	if stopped.LocalWatch != domain.SkillWatching || stopped.Access == nil || !stopped.Access.Disabled {
		t.Fatalf("停用误改本地监听 %v", stopped)
	}
	writeImportFixture(t, dir, name, "更新")
	_, choices = previewImport(t, f, domain.SkillPreviewInput{SnapshotID: first.ID})
	second := confirmImport(t, f, choices, "update")[0]
	if second.Access == nil || !second.Access.Disabled || second.LocalWatch != domain.SkillWatching || second.ID == first.ID {
		t.Fatalf("更新误改启用状态 %v", second)
	}
	restored, err := f.s.RollbackSkill(f.ctx, first.ID, domain.SkillRollbackInput{CurrentID: second.ID}, key("rollback"))
	if err != nil || restored.Access == nil || !restored.Access.Disabled || restored.ID != first.ID {
		t.Fatalf("恢复误改启用状态 %v %v", restored, err)
	}
}
