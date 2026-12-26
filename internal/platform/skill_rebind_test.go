package platform_test

import (
	"os"
	"path/filepath"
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
			_, install := previewImport(t, f, input)
			if enabled {
				install.WatchLocal = &enabled
			}
			first := confirmImport(t, f, install, "install")[0]
			_, old := previewImport(t, f, input)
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
			}
		})
	}
}
