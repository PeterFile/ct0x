package platform_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func localSkillInput(project domain.ID, root string) domain.SkillPreviewInput {
	return domain.SkillPreviewInput{ProjectID: project, SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}}
}

func changeWatch(t *testing.T, f fixture, record domain.SkillSnapshot, enabled bool, k string, code int) domain.SkillSnapshot {
	t.Helper()
	response := libraryRequest(t, libraryAPI(t, f), "PUT", "/api/v1/skills/"+string(record.ID)+"/local-watch", k, "", domain.SkillWatchInput{ProjectID: record.ProjectID, Enabled: &enabled})
	if code != 200 {
		if response.Code != code {
			t.Fatalf("监听开关返回 HTTP %d，期望 %d，%s", response.Code, code, response.Body.String())
		}
		return domain.SkillSnapshot{}
	}
	return libraryResponse[domain.SkillSnapshot](t, response, code)
}

func TestSkillLocalWatchOffersResourceUpdatesAndKeepsRollback(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	const name = "local-review"
	writeImportFixture(t, root, name, "A")
	dir := filepath.Join(root, name)
	marker := filepath.Join(t.TempDir(), "marker")
	if err := os.WriteFile(filepath.Join(dir, "hook.sh"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	_, initial := previewImport(t, f, localSkillInput(f.scope.ProjectID, root))
	enabled := true
	initial.WatchLocal = &enabled
	first := confirmImport(t, f, initial, "first")[0]
	if first.LocalWatch != domain.SkillWatching {
		t.Fatalf("首次监听状态 %q", first.LocalWatch)
	}
	reopenFixture(t, &f)
	events, err := f.s.Events().Subscribe(t.Context(), domain.Scope{ProjectID: first.ProjectID}, "")
	if err != nil {
		t.Fatal(err)
	}
	resource := filepath.Join(dir, "references", "sample.txt")
	rewrite := func(content string) {
		t.Helper()
		original, err := os.Stat(resource)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(resource, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(resource, original.ModTime(), original.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(state domain.SkillWatchState) {
		t.Helper()
		waitForSkillRefreshEvent(t, events, func(e domain.Event) bool { return e.EntityID == first.ID && e.ProjectID == first.ProjectID })
		page, err := f.s.Skills(f.ctx, f.scope, name, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != first.ID || page.Items[0].LocalWatch != state || page.Items[0].SourceMissing {
			t.Fatalf("检查改变了所选快照或状态不符，期望 %q，得到 %+v %v", state, page, err)
		}
		response := libraryRequest(t, libraryAPI(t, f), "GET", "/api/v1/skills/"+string(first.ID)+"?project_id="+string(first.ProjectID), "", "", nil)
		detail := libraryResponse[domain.SkillSnapshot](t, response, 200)
		if strings.Contains(response.Body.String(), root) || detail.LocalWatch != state || detail.ContentSHA256 != first.ContentSHA256 || detail.Content != first.Content || len(detail.Resources) != 2 {
			t.Fatalf("内容、来源隐私或状态不符 %q", detail.LocalWatch)
		}
	}
	rewrite("B")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	expect(domain.SkillUpdate)
	input := domain.SkillPreviewInput{ProjectID: first.ProjectID, SnapshotID: first.ID}
	_, stale := previewImport(t, f, input)
	rewrite("A")
	expect(domain.SkillWatching)
	if res := libraryRequest(t, libraryAPI(t, f), "POST", importsPath, "stale", "", stale); res.Code != 412 {
		t.Fatalf("过期确认返回 %d", res.Code)
	}
	if err := os.Rename(dir, dir+"-saved"); err != nil {
		t.Fatal(err)
	}
	writeImportFixture(t, root, name, "C")
	expect(domain.SkillUnavailable)
	if res := libraryRequest(t, libraryAPI(t, f), "POST", importsPath+"/preview", "replaced", "", input); res.Code != 412 || strings.Contains(res.Body.String(), root) {
		t.Fatalf("替换目录仍能读取 %d", res.Code)
	}
	if err := os.Rename(dir, dir+"-replaced"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+"-saved", dir); err != nil {
		t.Fatal(err)
	}
	rewrite("B")
	expect(domain.SkillUpdate)
	_, next := previewImport(t, f, input)
	second := confirmImport(t, f, next, "second")[0]
	if second.ID == first.ID || second.LocalWatch != domain.SkillWatching {
		t.Fatalf("确认后状态 %q", second.LocalWatch)
	}
	if replay := confirmImport(t, f, initial, "first")[0]; replay.ID != first.ID || replay.LocalWatch != "" {
		t.Fatalf("旧导入回执仍显示监听 %q", replay.LocalWatch)
	}
	prior, err := f.s.Skill(f.ctx, f.scope, first.ID)
	if err != nil || prior.LocalWatch != "" {
		t.Fatalf("旧版本仍能监听 %q %v", prior.LocalWatch, err)
	}
	changeWatch(t, f, first, false, "old", 412)
	back, err := f.s.RollbackSkill(f.ctx, first.ID, domain.SkillRollbackInput{ProjectID: first.ProjectID, CurrentID: second.ID}, key("back"))
	if err != nil || back.LocalWatch != domain.SkillUpdate || back.ID != first.ID {
		t.Fatalf("回滚未恢复原版本，状态 %q %v", back.LocalWatch, err)
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	history, err := f.s.SkillVersions(f.ctx, first.ProjectID, first.ID, domain.PageQuery{})
	if err != nil || history.CurrentID != first.ID || len(history.Items) != 2 {
		t.Fatalf("重启后自动跟随了来源 %v", err)
	}
	for _, version := range history.Items {
		if version.ID == first.ID && version.LocalWatch != domain.SkillUpdate || version.ID == second.ID && version.LocalWatch != "" {
			t.Fatalf("历史状态错误 %q", version.LocalWatch)
		}
	}
	events, err = f.s.Events().Subscribe(t.Context(), domain.Scope{ProjectID: first.ProjectID}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(marker, filepath.Join(dir, "private")); err != nil {
		t.Fatal(err)
	}
	expect(domain.SkillUnavailable)
	if err := os.Rename(dir, dir+"-missing"); err != nil {
		t.Fatal(err)
	}
	restored, err := f.s.RollbackSkill(f.ctx, second.ID, domain.SkillRollbackInput{ProjectID: first.ProjectID, CurrentID: first.ID}, key("offline-rollback"))
	if err != nil || restored.ID != second.ID || restored.LocalWatch != domain.SkillUnavailable {
		t.Fatalf("来源异常妨碍了手动回滚 %q %v", restored.LocalWatch, err)
	}
	if got := changeWatch(t, f, restored, false, "disable-offline", 200); got.LocalWatch != "" {
		t.Fatalf("来源异常时未能关闭监听 %q", got.LocalWatch)
	}
	replay, err := f.s.RollbackSkill(f.ctx, first.ID, domain.SkillRollbackInput{ProjectID: first.ProjectID, CurrentID: second.ID}, key("back"))
	if err != nil || replay.ID != first.ID || replay.LocalWatch != "" {
		t.Fatalf("旧回滚回执仍显示监听 %q %v", replay.LocalWatch, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("检查触发了脚本 %v", err)
	}
}

func TestSkillLocalWatchIsExplicitAndScoped(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	writeImportFixture(t, root, "check-links", "A")
	input := localSkillInput("", root)
	_, initial := previewImport(t, f, input)
	first := confirmImport(t, f, initial, "global")[0]
	if first.LocalWatch != "" {
		t.Fatalf("默认开启了监听 %q", first.LocalWatch)
	}
	server := libraryAPI(t, f)
	path := "/api/v1/skills/" + string(first.ID) + "/local-watch"
	for _, tc := range []struct {
		key, token string
		body       any
		code       int
	}{
		{"member", "member", map[string]any{"enabled": true}, 403},
		{"", "", map[string]any{"enabled": true}, 400},
		{"missing", "", map[string]any{}, 400},
		{"scope", "", map[string]any{"enabled": true, "project_id": f.scope.ProjectID}, 404},
		{"location", "", map[string]any{"enabled": true, "location": root}, 400},
	} {
		if res := libraryRequest(t, server, "PUT", path, tc.key, tc.token, tc.body); res.Code != tc.code || strings.Contains(res.Body.String(), root) {
			t.Fatalf("开关权限验证失败 %s HTTP %d", tc.key, res.Code)
		}
	}
	enabled := true
	initial.WatchLocal = &enabled
	initial.Kind = domain.GitSkillImport
	if res := libraryRequest(t, server, "POST", importsPath, "git-watch", "", initial); res.Code != 400 {
		t.Fatalf("Git 监听返回 %d", res.Code)
	}
	writeImportFixture(t, root, "second-skill", "A")
	_, mixed := previewImport(t, f, input)
	mixed.WatchLocal = &enabled
	if res := libraryRequest(t, server, "POST", importsPath, "mixed", "", mixed); res.Code != 400 {
		t.Fatalf("混合批次监听返回 %d", res.Code)
	}
	input.ProjectID = f.scope.ProjectID
	_, project := previewImport(t, f, input)
	project.WatchLocal = &enabled
	items := confirmImport(t, f, project, "project")
	if len(items) != 2 || items[0].LocalWatch != domain.SkillWatching || items[1].LocalWatch != domain.SkillWatching {
		t.Fatal("项目批次未按所选技能开启")
	}
	writeImportFixture(t, root, "check-links", "B")
	if got := changeWatch(t, f, first, true, "enable", 200); got.ID != first.ID || got.LocalWatch != domain.SkillUpdate {
		t.Fatalf("开启时擅自更新或未提示 %q", got.LocalWatch)
	}
	changeWatch(t, f, first, false, "enable", 409)
	changeWatch(t, f, first, true, "stale-enable", 412)
	_, next := previewImport(t, f, domain.SkillPreviewInput{SnapshotID: first.ID})
	second := confirmImport(t, f, next, "update")[0]
	changeWatch(t, f, first, true, "enable", 412)
	back, err := f.s.RollbackSkill(f.ctx, first.ID, domain.SkillRollbackInput{CurrentID: second.ID}, key("undo"))
	if err != nil || back.LocalWatch != domain.SkillUpdate {
		t.Fatalf("回滚后的状态 %q %v", back.LocalWatch, err)
	}
	changeWatch(t, f, first, true, "enable", 412)
	if err := os.Rename(root, root+"-missing"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(root+"-missing", root) })
	for range 2 {
		if got := changeWatch(t, f, first, false, "off", 200); got.LocalWatch != "" {
			t.Fatalf("目录缺失时无法停用 %q", got.LocalWatch)
		}
	}
	changeWatch(t, f, first, true, "retry", 412)
	if got, err := f.s.Skill(f.ctx, f.scope, items[0].ID); err != nil || got.LocalWatch != domain.SkillWatching {
		t.Fatalf("停用影响了其他项目 %q %v", got.LocalWatch, err)
	}
}

func TestSkillLocalWatchAcceptsExistingR25Source(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	writeImportFixture(t, root, "old-skill", "A")
	_, request := previewImport(t, f, localSkillInput("", root))
	first := confirmImport(t, f, request, "existing")[0]
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TABLE skill_local_watches"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f)
	writeImportFixture(t, root, "old-skill", "B")
	got := changeWatch(t, f, first, true, "watch-old", 200)
	if got.ID != first.ID || got.LocalWatch != domain.SkillUpdate {
		t.Fatalf("旧记录开启后未保留原版本 %q", got.LocalWatch)
	}
	if retry := changeWatch(t, f, first, true, "watch-old", 200); retry.ID != got.ID || retry.LocalWatch != got.LocalWatch {
		t.Fatal("重复请求未返回已有状态")
	}
}

func TestSkillLocalWatchScansPastUnavailableSources(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	for _, name := range []string{"apples", "berries", "carrots", "dates", "eggs", "figs", "grapes", "herbs", "ice"} {
		writeImportFixture(t, root, name, "A")
	}
	_, request := previewImport(t, f, localSkillInput("", root))
	enabled := true
	request.WatchLocal = &enabled
	items := confirmImport(t, f, request, "page")
	slices.SortFunc(items, func(a, b domain.SkillSnapshot) int { return strings.Compare(a.SourceURI, b.SourceURI) })
	first, last := items[0], items[len(items)-1]
	if err := os.Remove(filepath.Join(root, first.Name, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	writeImportFixture(t, root, last.Name, "B")
	events, err := f.s.Events().Subscribe(t.Context(), domain.Scope{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitForSkillRefreshEvent(t, events, func(event domain.Event) bool { return event.EntityID == last.ID })
	for _, want := range []struct {
		id    domain.ID
		state domain.SkillWatchState
	}{{first.ID, domain.SkillUnavailable}, {last.ID, domain.SkillUpdate}} {
		got, err := f.s.Skill(f.ctx, domain.Scope{}, want.id)
		if err != nil || got.LocalWatch != want.state || got.SourceMissing {
			t.Fatalf("前面的异常来源影响后续检查，预期 %q，得到 %q %v", want.state, got.LocalWatch, err)
		}
	}
}
