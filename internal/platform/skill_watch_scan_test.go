package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestSkillLocalWatchDiscardsLateResultsAndSkipsArchivedProjects(t *testing.T) {
	ctx := t.Context()
	registry := provider.NewDriverRegistry()
	t.Cleanup(func() { _ = registry.Close() })
	s := newSkillScanService(t, t.TempDir(), registry)
	mutation := func(k string) domain.Mutation { return domain.Mutation{Key: k, PayloadSHA256: hash(k)} }
	project, err := s.CreateProject(ctx, domain.ProjectInput{Name: "测试"}, mutation("project"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID}
	dir := t.TempDir()
	writeScannedSkill(t, dir, "inspect")
	input := domain.SkillPreviewInput{ProjectID: project.ID, SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: dir}}
	preview, err := s.PreviewSkills(ctx, input)
	if err != nil || len(preview.Items) != 1 {
		t.Fatalf("预览 %v", err)
	}
	selected := preview.Items[0].Skill
	_, err = s.ImportSkills(ctx, domain.SkillImportInput{SkillPreviewInput: input, Items: []domain.SkillImportSelection{
		{SnapshotID: selected.ID, Name: selected.Name, ContentSHA256: selected.ContentSHA256},
	}}, mutation("import"))
	if err != nil {
		t.Fatal(err)
	}
	jobs := func(want int) []domain.WatchedSkill {
		t.Helper()
		page, err := view(ctx, s, func(r domain.Reader) ([]domain.WatchedSkill, error) { return r.WatchedSkills("", 8) })
		if err != nil || len(page) != want {
			t.Fatalf("预期 %d 项待检查，得到 %d 项 %v", want, len(page), err)
		}
		return page
	}
	toggle := func(enabled bool, k string) {
		t.Helper()
		if _, err := s.SetSkillLocalWatch(ctx, selected.ID, domain.SkillWatchInput{ProjectID: project.ID, Enabled: &enabled}, mutation(k)); err != nil {
			t.Fatal(err)
		}
	}
	deliver := func(item domain.WatchedSkill, want domain.SkillWatchState) {
		t.Helper()
		if err := s.recordLocalObservation(ctx, item, ""); err != nil {
			t.Fatal(err)
		}
		record, err := s.Skill(ctx, scope, selected.ID)
		if err != nil || record.LocalWatch != want || record.SourceMissing || record.ContentSHA256 != selected.ContentSHA256 {
			t.Fatalf("迟到的检查结果干扰了新选择，预期 %q，得到 %q %v", want, record.LocalWatch, err)
		}
	}
	jobs(0)
	toggle(true, "enable")
	old := jobs(1)[0]
	toggle(false, "disable")
	jobs(0)
	deliver(old, "")
	toggle(true, "enable-again")
	deliver(old, domain.SkillWatching)
	current := jobs(1)[0]
	archive := func(archived bool) {
		t.Helper()
		if _, err := s.UpdateProject(ctx, project.ID, domain.ScopeUpdate{Archived: &archived}, mutation(fmt.Sprint("archive-", archived))); err != nil {
			t.Fatal(err)
		}
	}
	archive(true)
	jobs(0)
	deliver(current, domain.SkillWatching)
	archive(false)
	deliver(jobs(1)[0], domain.SkillUnavailable)
	toggle(false, "disable-again")
	if err := os.Rename(filepath.Join(dir, "inspect"), filepath.Join(dir, "saved")); err != nil {
		t.Fatal(err)
	}
	writeScannedSkill(t, dir, "inspect")
	enabled := true
	if _, err := s.SetSkillLocalWatch(ctx, selected.ID, domain.SkillWatchInput{ProjectID: project.ID, Enabled: &enabled}, mutation("replaced")); err == nil {
		t.Fatal("重新授权了被替换的目录")
	}
	jobs(0)
}
