package platform_test

import (
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSkillImportBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SKILL_IMPORT_E2E") != "1" {
		t.Skip("设置 AW_RUN_SKILL_IMPORT_E2E=1 检查工作区和项目技能的导入、更新与回滚")
	}
	repo := answerWorkspace{root: filepath.Join(t.TempDir(), "team-skills")}
	if err := os.Mkdir(repo.root, 0700); err != nil {
		t.Fatal(err)
	}
	repo.git(t, "init", "-q", "-b", "main")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	evidence := os.Getenv("AW_SKILL_IMPORT_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	sources := map[string]string{
		"source-review": "skills", "release-notes": "skills",
		"style-guide": "local", "report-check": "local",
	}
	originals := make(map[string]domain.ID)
	for _, version := range []string{"original", "updated"} {
		for name, folder := range sources {
			dir := filepath.Join(repo.root, folder, name)
			if err := os.MkdirAll(filepath.Join(dir, "references"), 0700); err != nil {
				t.Fatal(err)
			}
			text := "按原版清单核对材料"
			if version == "updated" {
				text = "按新版清单核对材料"
				if err := os.Remove(filepath.Join(dir, "references", "original.md")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skillMarkdown(name, text)), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "references", version+".md"), []byte(name+" "+text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		repo.git(t, "add", "--", "skills")
		repo.git(t, "commit", "-qm", version)
		runChatBrowser(t, f.s, filepath.Join(evidence, version), "skill-import")
		page, err := f.s.Skills(f.ctx, f.scope, "", domain.PageQuery{})
		if err != nil || len(page.Items) != len(sources) {
			t.Fatalf("%s 阶段应恰好保留 %d 个已选技能，得到 %d 个，错误 %v", version, len(sources), len(page.Items), err)
		}
		for _, row := range page.Items {
			skill, err := f.s.Skill(f.ctx, f.scope, row.ID)
			if err != nil || skill.Content != "# 按原版清单核对材料\n" || len(skill.Resources) != 1 || skill.Resources[0] != "references/original.md" {
				t.Fatalf("%s 阶段技能 %s 的原版正文或资源不符，错误 %v", version, row.Name, err)
			}
			if version == "original" {
				originals[row.Name] = row.ID
			} else if row.ID != originals[row.Name] {
				t.Fatalf("%s 回滚后未恢复原快照", row.Name)
			}
		}
	}
}
