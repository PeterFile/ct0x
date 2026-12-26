package platform_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSkillImportBlocksUnreviewedDirectoryReplacement(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "snapshot"
		if enabled {
			name = "watching"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			root := t.TempDir()
			writeImportFixture(t, root, name, "A")
			dir := filepath.Join(root, name)
			input := localSkillInput("", dir)
			initial, install := previewImport(t, f, input)
			if initial.Items[0].DirectoryRevision != "" {
				t.Fatal("首次导入要求确认目录更换")
			}
			if enabled {
				install.WatchLocal = &enabled
			}
			first := confirmImport(t, f, install, "install")[0]
			unchanged, old := previewImport(t, f, input)
			if unchanged.Items[0].DirectoryRevision != "" {
				t.Fatal("原目录被误判为已更换")
			}
			if err := os.Rename(dir, dir+"-old"); err != nil {
				t.Fatal(err)
			}
			writeImportFixture(t, root, name, "A")
			server := libraryAPI(t, f)
			if response := libraryRequest(t, server, "POST", importsPath, "old-confirmation", "", old); response.Code != 412 {
				t.Fatalf("未确认的同名目录替换应返回 412，实际 %d", response.Code)
			}
			check := domain.SkillPreviewInput{SnapshotID: first.ID}
			if res := libraryRequest(t, server, "POST", importsPath+"/preview", "blocked-preview", "", check); res.Code != 412 {
				t.Fatalf("旧快照仍能读取替换目录，收到 %d", res.Code)
			}
			if !enabled {
				changeWatch(t, f, first, true, "blocked", 412)
			} else {
				events, err := f.s.Events().Subscribe(t.Context(), domain.Scope{}, "")
				if err != nil {
					t.Fatal(err)
				}
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				waitForSkillRefreshEvent(t, events, func(event domain.Event) bool { return event.EntityID == first.ID })
				if current, err := f.s.Skill(f.ctx, domain.Scope{}, first.ID); err != nil || current.LocalWatch != domain.SkillUnavailable {
					t.Fatalf("后台检查擅自接受了新目录 %q %v", current.LocalWatch, err)
				}
			}
			preview, pending := previewImport(t, f, input)
			item := preview.Items[0]
			if item.CurrentID != first.ID || item.Skill.ID != first.ID || item.Skill.Conflict ||
				len(item.DirectoryRevision) != 64 || strings.Trim(item.DirectoryRevision, "0123456789abcdef") != "" {
				t.Fatal("更换目录的预览应保留原快照并包含不透明的目录标识")
			}
			if err := os.Rename(dir, dir+"-pending"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dir+"-pending", dir); err != nil {
				t.Fatal(err)
			}
			if res := libraryRequest(t, server, "POST", importsPath, "linked", "", pending); res.Code != 412 || strings.Contains(res.Body.String(), root) {
				t.Fatalf("预览后替换为链接应拒绝且不暴露路径，收到 %d", res.Code)
			}
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			writeImportFixture(t, root, name, "A")
			if res := libraryRequest(t, server, "POST", importsPath, "changed-again", "", pending); res.Code != 412 {
				t.Fatalf("旧预览允许确认再次更换的目录，收到 %d", res.Code)
			}
			next, fresh := previewImport(t, f, input)
			if next.Items[0].DirectoryRevision == "" || next.Items[0].DirectoryRevision == item.DirectoryRevision {
				t.Fatal("第二次更换目录后未要求重新确认")
			}
			got := confirmImport(t, f, fresh, "replace")[0]
			if got.ID != first.ID || got.LocalWatch != first.LocalWatch || !got.CreatedAt.Equal(first.CreatedAt) {
				t.Fatalf("确认更换目录改变了原快照或监听设置 %q", got.LocalWatch)
			}
			history, err := f.s.SkillVersions(f.ctx, "", first.ID, domain.PageQuery{})
			if err != nil || history.CurrentID != first.ID || len(history.Items) != 1 {
				t.Fatalf("目录更换产生了重复快照 %v", err)
			}
			restored, update := previewImport(t, f, check)
			if restored.Items[0].DirectoryRevision != "" || restored.Items[0].CurrentID != first.ID {
				t.Fatal("确认后没有恢复原技能的来源检查")
			}
			update.Items[0].DirectoryRevision = &item.DirectoryRevision
			if res := libraryRequest(t, server, "POST", importsPath, "extra-snapshot", "", update); res.Code != 412 {
				t.Fatalf("快照更新接受了多余的目录标识，收到 %d", res.Code)
			}
			if res := libraryRequest(t, server, "POST", importsPath, "extra-path", "", fresh); res.Code != 412 {
				t.Fatalf("原路径接受了已失效的目录标识，收到 %d", res.Code)
			}
			if !enabled {
				if got := changeWatch(t, f, first, true, "enable-restored", 200); got.LocalWatch != domain.SkillWatching {
					t.Fatal("确认新目录后仍无法开启监听")
				}
			}
		})
	}
}

func TestSkillImportDirectoryRevisionBindsScopeAndWatchGeneration(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	const name = "reselect"
	writeImportFixture(t, root, name, "A")
	project := localSkillInput(f.scope.ProjectID, root)
	workspace := localSkillInput("", root)
	_, install := previewImport(t, f, project)
	enabled := true
	install.WatchLocal = &enabled
	first := confirmImport(t, f, install, "project")[0]
	_, other := previewImport(t, f, workspace)
	global := confirmImport(t, f, other, "workspace")[0]
	dir := filepath.Join(root, name)
	if err := os.Rename(dir, filepath.Join(t.TempDir(), "saved")); err != nil {
		t.Fatal(err)
	}
	writeImportFixture(t, root, name, "B")
	preview, pending := previewImport(t, f, project)
	shared, _ := previewImport(t, f, workspace)
	revision := preview.Items[0].DirectoryRevision
	if revision == "" || shared.Items[0].DirectoryRevision == "" || revision == shared.Items[0].DirectoryRevision || preview.Items[0].Skill.ID == first.ID {
		t.Fatal("目录和内容同时改变时未按来源隔离目录标识")
	}
	server := libraryAPI(t, f)
	reject := func(key, value string) {
		t.Helper()
		pending.Items[0].DirectoryRevision = nil
		if value != "" {
			pending.Items[0].DirectoryRevision = &value
		}
		if response := libraryRequest(t, server, "POST", importsPath, key, "", pending); response.Code != 412 {
			t.Fatalf("%s 不应通过目录确认，收到 %d", key, response.Code)
		}
	}
	reject("missing", "")
	reject("scope", shared.Items[0].DirectoryRevision)
	changeWatch(t, f, first, false, "disable", 200)
	reject("generation", revision)
	changeWatch(t, f, first, true, "not-confirmed", 412)
	latest, fresh := previewImport(t, f, project)
	if latest.Items[0].DirectoryRevision == revision || latest.Items[0].DirectoryRevision == "" {
		t.Fatal("停用监听后旧的目录标识仍有效")
	}
	got := confirmImport(t, f, fresh, "reselect")[0]
	if got.ID != preview.Items[0].Skill.ID || got.LocalWatch != "" {
		t.Fatalf("重新确认后未切换到所选内容或重新开启了监听 %q", got.LocalWatch)
	}
	changeWatch(t, f, global, true, "unrelated", 412)
}

func TestSkillImportRejectsUnexpectedDirectoryRevision(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	writeImportFixture(t, root, "new-source", "A")
	preview, _ := previewImport(t, f, localSkillInput("", root))
	skill := preview.Items[0].Skill
	for _, revision := range []string{"", strings.Repeat("0", 64)} {
		request := map[string]any{
			"kind": "local", "location": root,
			"items": []map[string]any{{
				"snapshot_id": skill.ID, "name": skill.Name, "content_sha256": skill.ContentSHA256,
				"directory_revision": revision,
			}},
		}
		if response := libraryRequest(t, libraryAPI(t, f), "POST", importsPath, "extra"+revision, "", request); response.Code != 412 {
			t.Fatalf("首次导入接受了多余的目录标识，收到 %d", response.Code)
		}
	}
}
