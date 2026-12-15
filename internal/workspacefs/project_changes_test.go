package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectSnapshotFiltersAndRootIdentity(t *testing.T) {
	path, key, _, err := ResolveRoot(t.TempDir())
	must(t, err)
	root := NativeInventoryRoot{Path: path, ResourceKey: key}
	write := func(name, body string) {
		t.Helper()
		target := filepath.Join(path, name)
		must(t, os.MkdirAll(filepath.Dir(target), 0700))
		must(t, os.WriteFile(target, []byte(body), 0600))
	}
	write("copy.txt", "old\n")
	write(".env", "before\n")
	before, err := ObserveProject(t.Context(), root)
	must(t, err)
	write("copy.txt", "new\n")
	write(".env", "after\n")
	write(".git/index", "private")
	write("a/.env.local", "private")
	write("a/.claude/settings.json", "private")
	write("credentials.json", "private")
	write("node_modules/test/index.js", "ignored")
	must(t, os.Symlink(".env", filepath.Join(path, "secret")))
	must(t, os.Link(filepath.Join(path, ".env"), filepath.Join(path, "hardlink")))
	write("large.txt", strings.Repeat("x", maxSampleBytes+1))
	files, partial, err := before.Changes(t.Context(), map[string]bool{"copy.txt": true})
	must(t, err)
	if len(files) != 2 || !partial || files[0].Path != "copy.txt" || files[0].Attribution != "observed" || files[0].Preexisting == nil || !*files[0].Preexisting || files[1].Path != "large.txt" || !files[1].Partial || files[1].Patch != "" {
		t.Fatalf("文件过滤或截断错误 %+v", files)
	}
	moved := filepath.Join(t.TempDir(), "moved")
	must(t, os.Rename(path, moved))
	must(t, os.Mkdir(path, 0700))
	if _, _, err := before.Changes(t.Context(), nil); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("目录已被替换 %v", err)
	}
}

func TestProjectSnapshotUsesDraftAsBaseline(t *testing.T) {
	path, key, _, err := ResolveRoot(t.TempDir())
	must(t, err)
	file := filepath.Join(path, "copy.txt")
	must(t, os.WriteFile(file, []byte("draft\nold\n"), 0600))
	before, err := ObserveProject(t.Context(), NativeInventoryRoot{Path: path, ResourceKey: key})
	must(t, err)
	files, _, err := before.Changes(t.Context(), nil)
	must(t, err)
	if len(files) != 0 {
		t.Fatalf("已有草稿被计为本轮修改 %+v", files)
	}
	must(t, os.WriteFile(file, []byte("draft\nnew\nconcurrent\n"), 0600))
	files, _, err = before.Changes(t.Context(), map[string]bool{"copy.txt": true})
	must(t, err)
	if len(files) != 1 || files[0].Attribution != "observed" || files[0].Additions != 2 || files[0].Deletions != 1 ||
		!strings.Contains(files[0].Patch, "-old\n+new\n+concurrent") || strings.Contains(files[0].Patch, "+draft") {
		t.Fatalf("原目录差异未按运行前状态记录 %+v", files)
	}
}
