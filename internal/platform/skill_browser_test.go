package platform_test

import (
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSkillDraftBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SKILL_DRAFT_E2E") != "1" {
		t.Skip("设置 AW_RUN_SKILL_DRAFT_E2E=1 检查频道草稿和全局技能")
	}
	f := newFixture(t)
	runChatBrowser(t, f.s, os.Getenv("AW_SKILL_DRAFT_EVIDENCE"), "skill-draft")
	const name = "source-check"
	var draft, promoted domain.SkillSnapshot
	for _, scope := range []domain.Scope{f.scope, {}} {
		page, err := f.s.Skills(f.ctx, scope, name, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Items {
			if row.Name != name {
				continue
			}
			snapshot, err := f.s.Skill(f.ctx, scope, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if scope.ChannelID == "" {
				if snapshot.Source != domain.UserSkill || snapshot.ProjectID != "" || snapshot.ChannelID != "" {
					t.Fatal("全局技能库出现频道草稿")
				}
				promoted = snapshot
			} else if snapshot.Source == domain.ProjectDraftSkill {
				if snapshot.ProjectID != scope.ProjectID || snapshot.ChannelID != scope.ChannelID {
					t.Fatal("草稿未保存在所属频道")
				}
				draft = snapshot
			}
		}
	}
	if draft.ID == "" || promoted.ID == "" || draft.ID == promoted.ID || draft.ContentSHA256 == "" ||
		draft.ContentSHA256 != promoted.ContentSHA256 || draft.Content != "  逐条检查引用。\n\n\t保留原文。\n" || draft.Content != promoted.Content {
		t.Fatal("草稿与全局快照的标识、正文或校验值不符")
	}
}
