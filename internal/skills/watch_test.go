package skills

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestLocalWatchReadsOnlyTheConfirmedDirectory(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	source := domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}
	put(t, root, "review/SKILL.md", skill("review", "正文"))
	put(t, root, "review/resources/a.txt", "A")
	preview, err := Preview(t.Context(), source, data, nil)
	if err != nil || len(preview.Items) != 1 {
		t.Fatalf("无法读取原始目录 %v", err)
	}
	selected := preview.Items[0]
	if selected.DirectoryID == "" {
		t.Fatal("未记录已确认目录身份")
	}
	check := func() (ImportPreview, error) {
		return CheckLocal(t.Context(), selected.Source, data, selected.DirectoryID)
	}
	same, err := check()
	if err != nil || len(same.Items) != 1 || same.Items[0].Snapshot.Version() != selected.Snapshot.Version() {
		t.Fatalf("读取原目录失败 %v", err)
	}
	skillDir := filepath.Join(root, "review")
	if err := os.Rename(skillDir, skillDir+"-old"); err != nil {
		t.Fatal(err)
	}
	put(t, root, "review/SKILL.md", skill("review", "替换目录"))
	if err := os.Symlink(data, filepath.Join(skillDir, "escape")); err != nil {
		t.Fatal(err)
	}
	if result, err := check(); !errors.Is(err, ErrChanged) || len(result.Items) != 0 {
		t.Fatalf("未在读取替换目录内容之前停止 %v", err)
	}
	if err := os.Rename(skillDir, skillDir+"-new"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skillDir+"-old", skillDir); err != nil {
		t.Fatal(err)
	}
	if result, err := check(); err == nil || len(result.Items) != 0 {
		t.Fatalf("跟随了符号链接 %v", err)
	}
	if err := os.Remove(skillDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(skillDir+"-old", skillDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	put(t, root, "review/other/SKILL.md", skill("other", "无关内容"))
	if result, err := check(); err == nil || len(result.Items) != 0 {
		t.Fatalf("原文件消失后改为读取子目录 %v", err)
	}
	if _, err := CheckLocal(t.Context(), domain.SkillImportSource{Kind: domain.GitSkillImport, Location: root}, data, selected.DirectoryID); err == nil {
		t.Fatal("监听检查接受了 Git 来源")
	}
}
