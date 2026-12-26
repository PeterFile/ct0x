package platform_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func startBotCoordinator(t *testing.T, f fixture, scope domain.Scope, bot domain.Bot, ready <-chan budgetedDiscussionRun) budgetedDiscussionRun {
	t.Helper()
	member, err := f.s.SaveMember(f.ctx, scope, "", domain.MemberInput{BotID: bot.ID}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.Channel(f.ctx, scope)
	if err != nil || channel.DefaultChatMemberID != member.ID {
		t.Fatalf("唯一的 Bot 应为频道管理员，实际 %s %v", channel.DefaultChatMemberID, err)
	}
	if _, err := f.s.SendMessage(f.ctx, scope, domain.MessageInput{Content: "核对资料", RecipientMemberIDs: []domain.ID{member.ID}}, key("read")); err != nil {
		t.Fatal(err)
	}
	run := takeBudgetedDiscussionRuns(t, ready, scope, member)[member.ID]
	t.Cleanup(func() { close(run.finish) })
	return run
}

func TestBotCoordinatorReadsPinnedResourcesAfterRollback(t *testing.T) {
	f := newFixture(t)
	const name = "source-review"
	const resource = "references/sample.txt"
	dir := t.TempDir()
	project := f.scope.ProjectID
	writeImportFixture(t, dir, name, "原始资料")
	_, first := previewImport(t, f, domain.SkillPreviewInput{
		ProjectID: project, SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: dir},
	})
	original := confirmImport(t, f, first, "import")[0]
	writeImportFixture(t, dir, name, "更新资料")
	_, change := previewImport(t, f, domain.SkillPreviewInput{ProjectID: project, SnapshotID: original.ID})
	updated := confirmImport(t, f, change, "update")[0]
	if original.ID == updated.ID || original.Content != updated.Content {
		t.Fatal("只改附属资料应产生正文相同的独立版本")
	}
	if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, "unavailable")); err != nil {
		t.Fatal(err)
	}
	unbound, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: "other", Content: skillMarkdown("other", "其他技能")}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "资料核对", Role: "检查来源", ProviderID: "test", Skills: []string{name}}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	second := f.fixtureChannel(t, "复审", "review")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	start := func(scope domain.Scope) (domain.ExecutionIdentity, domain.ID) {
		t.Helper()
		run := startBotCoordinator(t, f, scope, bot, ready)
		var prompt struct {
			Skills []domain.ID `json:"skill_snapshot_ids"`
		}
		if err := json.Unmarshal([]byte(run.request.Prompt), &prompt); err != nil || len(prompt.Skills) != 1 {
			t.Fatalf("本轮应只绑定一个技能，实际 %v %v", prompt.Skills, err)
		}
		tools := checkPromptTools(t, f, run.id, run.request)
		if !slices.Contains(tools, domain.ToolChannelTodos) || !slices.Contains(tools, domain.ToolLoadSkill) ||
			slices.Contains(tools, domain.ToolSearchSkills) || slices.Contains(tools, domain.ToolCreateSkillDraft) {
			t.Errorf("默认管理员的技能工具应只有 load_skill，实际 %v", tools)
		}
		return run.id, prompt.Skills[0]
	}
	running, selected := start(f.scope)
	if selected != updated.ID {
		t.Fatalf("首轮应选择 %s，实际 %s", updated.ID, selected)
	}
	restored, err := f.s.RollbackSkill(f.ctx, original.ID, domain.SkillRollbackInput{ProjectID: project, CurrentID: updated.ID}, key("restore"))
	if err != nil || restored.ID != original.ID {
		t.Fatalf("来源目录移走后回滚失败 %s %v", restored.ID, err)
	}
	fresh, selected := start(second)
	if selected != original.ID {
		t.Fatalf("回滚后新一轮应选择 %s，实际 %s", original.ID, selected)
	}
	for _, tc := range []struct {
		run  domain.ExecutionIdentity
		id   domain.ID
		want string
	}{{running, updated.ID, "更新资料"}, {fresh, original.ID, "原始资料"}} {
		value, err := f.s.CallMemberTool(f.ctx, tc.run, domain.MemberCall{Name: domain.ToolLoadSkill, Input: domain.ToolLoadSkillInput{SnapshotID: tc.id, Resource: resource}})
		if err != nil || value.(domain.ToolLoadSkillResult).Content != tc.want {
			t.Errorf("本轮未读取已绑定版本的附属资料 %q，实际 %v %v", tc.want, value, err)
		}
	}
	for _, call := range []domain.MemberCall{
		{Name: domain.ToolSearchSkills, Input: domain.ToolSearchSkillsInput{}},
		{Name: domain.ToolCreateSkillDraft, Input: skillDraftReplayInput(), PayloadSHA256: key("draft").PayloadSHA256},
		{Name: domain.ToolLoadSkill, Input: domain.ToolLoadSkillInput{SnapshotID: unbound.ID}},
	} {
		if _, err := f.s.CallMemberTool(f.ctx, running, call); !errors.Is(err, domain.Forbidden) {
			t.Errorf("管理员越权调用 %s，实际 %v", call.Name, err)
		}
	}
	if _, err := f.s.CallMemberTool(f.ctx, running, domain.MemberCall{Name: domain.ToolLoadSkill, Input: domain.ToolLoadSkillInput{SnapshotID: original.ID}}); !errors.Is(err, domain.Conflict) {
		t.Errorf("同一轮不能切换已绑定的技能版本，实际 %v", err)
	}
}

func TestBotCoordinatorRequiresBindingAndToolGrant(t *testing.T) {
	for _, tc := range []struct {
		name  string
		skill string
		tools []domain.ToolName
	}{
		{"未绑定快照", "missing", nil},
		{"工具受限", "review", []domain.ToolName{domain.ToolReadHistory}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			skill, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: "review", Content: skillMarkdown("review", "核对资料")}, key("skill"))
			if err != nil {
				t.Fatal(err)
			}
			bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "核对", Role: "检查来源", ProviderID: "test", Skills: []string{tc.skill}, Tools: tc.tools}, key("bot"))
			if err != nil {
				t.Fatal(err)
			}
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			run := startBotCoordinator(t, f, f.scope, bot, ready)
			if tools := checkPromptTools(t, f, run.id, run.request); slices.Contains(tools, domain.ToolLoadSkill) {
				t.Errorf("不应列出 load_skill，实际 %v", tools)
			}
			if _, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolLoadSkill, Input: domain.ToolLoadSkillInput{SnapshotID: skill.ID}}); !errors.Is(err, domain.Forbidden) {
				t.Errorf("不应允许读取技能，实际 %v", err)
			}
		})
	}
}
