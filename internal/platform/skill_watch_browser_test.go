package platform_test

import (
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSkillWatchBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SKILL_WATCH_E2E") != "1" {
		t.Skip("设置 AW_RUN_SKILL_WATCH_E2E=1 检查本地技能的更新提醒、确认和回滚")
	}
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	files := map[domain.ID]string{"": "team-notes", f.scope.ProjectID: "project-notes"}
	for _, name := range files {
		writeImportFixture(t, root, name, "第一版资料")
	}
	const copyName = "same-copy"
	dir := filepath.Join(root, copyName)
	writeImportFixture(t, root, copyName, "核对材料")
	_, selection := previewImport(t, f, domain.SkillPreviewInput{
		SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: dir},
	})
	confirmImport(t, f, selection, "original-directory")
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	writeImportFixture(t, root, copyName, "核对材料")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	events, err := f.s.Events().Subscribe(t.Context(), domain.Scope{}, "")
	if err != nil {
		t.Fatal(err)
	}
	changed := make(chan error, 1)
	go func() {
		for event := range events {
			name := files[event.Scope.ProjectID]
			if event.Type != domain.EventSkill || name == "" {
				continue
			}
			item, err := f.s.Skill(f.ctx, event.Scope, event.EntityID)
			if err != nil {
				changed <- err
				return
			}
			if item.Name != name {
				continue
			}
			path := filepath.Join(root, name, "references", "sample.txt")
			info, err := os.Stat(path)
			if err == nil {
				err = os.WriteFile(path, []byte("第二版资料"), 0600)
			}
			if err == nil {
				err = os.Chtimes(path, info.ModTime(), info.ModTime())
			}
			if err != nil {
				changed <- err
				return
			}
			delete(files, event.Scope.ProjectID)
			if len(files) == 0 {
				changed <- nil
				return
			}
		}
		close(changed)
	}()
	runChatBrowser(t, f.s, os.Getenv("AW_SKILL_WATCH_EVIDENCE"), "skill-watch")
	select {
	case err, ok := <-changed:
		if !ok || err != nil {
			t.Fatalf("修改本地技能资源失败 %v", err)
		}
	default:
		t.Fatal("工作区或项目缺少技能导入事件")
	}
}
