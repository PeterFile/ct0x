package platform_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/skills"
)

func TestBuiltinSkillCatalog(t *testing.T) {
	f := newFixture(t)
	personal, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: "skill-creator", Content: skillMarkdown("skill-creator", "原有用户技能")}, key("personal"))
	if err != nil {
		t.Fatal(err)
	}
	initial := make(map[string]domain.ID)
	for round := 0; round < 2; round++ {
		if round != 0 {
			reopenFixture(t, &f)
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		page, err := f.s.Skills(f.ctx, domain.Scope{}, "", domain.PageQuery{})
		if err != nil || len(page.Items) != 3 {
			t.Fatalf("应有两个内置技能和一个已有技能，得到 %d 个，错误 %v", len(page.Items), err)
		}
		for _, row := range page.Items {
			if row.Conflict || row.SourceMissing || row.ProjectID != "" || row.ChannelID != "" || len(row.Tools) != 0 {
				t.Fatalf("技能范围、权限或可用性错误 %s", row.Name)
			}
			if row.ID == personal.ID {
				continue
			}
			if row.Source != domain.BuiltinSkill || row.ContentSHA256 == "" || row.ID == "" {
				t.Fatalf("未保存内置快照 %s", row.Name)
			}
			detail, err := f.s.Skill(f.ctx, f.scope, row.ID)
			if err != nil || detail.ID != row.ID || !strings.Contains(detail.Content, "ClawHub") {
				t.Fatalf("频道无法核对内置技能来源 %s，错误 %v", row.Name, err)
			}
			switch row.Name {
			case "ct0x-skill-creator":
				if !slices.Equal(detail.Resources, []string{"LICENSE.txt", "references/output-patterns.md", "references/workflows.md"}) || strings.Contains(detail.Content, "package_skill.py") || strings.Contains(detail.Content, "init_skill.py") {
					t.Fatal("创建技能应保留许可和两份参考资料，移除脚本")
				}
			case "ct0x-darwin-skill":
				if len(detail.Resources) != 0 || !strings.Contains(detail.Content, "实测表现") || strings.Contains(detail.Content, "git add") {
					t.Fatal("优化技能应保留评估方法并移除仓库写入流程")
				}
			default:
				t.Fatalf("错误的内置技能 %s", row.Name)
			}
			if round == 1 && initial[row.Name] != row.ID {
				t.Fatalf("重启后版本变更 %s", row.Name)
			}
			initial[row.Name] = row.ID
		}
	}
}

func TestBuiltinSkillDirectBinding(t *testing.T) {
	snapshots, err := skills.Bundled()
	if err != nil {
		t.Fatal(err)
	}
	bodies := make(map[string]string, len(snapshots))
	for _, snapshot := range snapshots {
		record := snapshot.Record()
		bodies[record.Name] = record.Content
	}
	f := newDirectFixture(t, false, nil)
	for _, item := range []struct {
		bot      string
		selected []string
	}{
		{"普通助手", nil},
		{"技能设计", []string{"ct0x-skill-creator"}},
		{"技能改进", []string{"ct0x-darwin-skill"}},
		{"联合使用", []string{"ct0x-darwin-skill", "ct0x-skill-creator"}},
	} {
		bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: item.bot, Role: "整理流程", ProviderID: "test", Skills: item.selected}, key(item.bot))
		if err != nil {
			t.Fatal(err)
		}
		chat := f.directChat(t, bot.ID, "", "私聊"+item.bot)
		f.directSend(t, chat.ID, "请帮我整理技能流程 "+item.bot)
		req := nextRun(t, f.p)
		var packet struct {
			Skills []struct{ Name, Content string }
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Skills) != len(item.selected) {
			t.Fatalf("%s 收到了错误数量的技能 %d，错误 %v", item.bot, len(packet.Skills), err)
		}
		var names []string
		for _, skill := range packet.Skills {
			names = append(names, skill.Name)
			if skill.Content == "" || skill.Content != bodies[skill.Name] {
				t.Errorf("%s 收到的 %s 正文与内置快照不一致", item.bot, skill.Name)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, item.selected) {
			t.Fatalf("%s 应收到 %v，实际收到 %v", item.bot, item.selected, names)
		}
		f.directState(t, chat.ID, domain.RunSucceeded)
	}
}

func TestBuiltinSkillResource(t *testing.T) {
	f := newFixture(t)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "技能设计", Role: "整理可复用流程", ProviderID: "test", Skills: []string{"ct0x-skill-creator"}}, key("author"))
	if err != nil {
		t.Fatal(err)
	}
	run := startBotCoordinator(t, f, f.scope, bot, ready)
	var prompt struct {
		Skills []domain.ID `json:"skill_snapshot_ids"`
	}
	if err := json.Unmarshal([]byte(run.request.Prompt), &prompt); err != nil || len(prompt.Skills) != 1 {
		t.Fatalf("未绑定创建技能，错误 %v", err)
	}
	value, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolLoadSkill, Input: domain.ToolLoadSkillInput{SnapshotID: prompt.Skills[0], Resource: "references/output-patterns.md"}})
	if err != nil || !strings.Contains(value.(domain.ToolLoadSkillResult).Content, "# Output Patterns") {
		t.Fatalf("未能读取上游参考资料，错误 %v", err)
	}
}

func TestBuiltinSkillBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BUILTIN_SKILL_E2E") != "1" {
		t.Skip("设置 AW_RUN_BUILTIN_SKILL_E2E=1 检查内置技能")
	}
	f := newDirectFixture(t, false, nil)
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "技能助手", Role: "提炼任务步骤", ProviderID: "test"}, key("assistant"))
	if err != nil {
		t.Fatal(err)
	}
	f.directChat(t, bot.ID, "", "示教流程")
	runChatBrowser(t, f.s, os.Getenv("AW_BUILTIN_SKILL_EVIDENCE"), "builtin-skills")
	req := nextRun(t, f.p)
	var packet struct {
		Skills []struct{ Name, Content string }
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Skills) != 1 || packet.Skills[0].Name != "ct0x-skill-creator" || !strings.Contains(packet.Skills[0].Content, "chindden/skill-creator") {
		t.Fatalf("私聊未收到用户从技能库选用的技能，错误 %v", err)
	}
}
