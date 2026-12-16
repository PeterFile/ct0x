package workspacefs

import (
	"errors"
	"fmt"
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

func TestProjectSnapshotSiblingChanges(t *testing.T) {
	root, key, _, err := ResolveRoot(t.TempDir())
	must(t, err)
	first := "client/a/src"
	second := "client/b/src"
	for _, dir := range []string{first, second} {
		must(t, os.MkdirAll(filepath.Join(root, dir), 0700))
		for _, name := range []string{"a", "b", "c"} {
			must(t, os.WriteFile(filepath.Join(root, dir, name), []byte(dir+"/old\n"), 0600))
		}
	}
	file := filepath.Join(root, second, "c")
	info, err := os.Stat(file)
	must(t, err)
	snapshot, err := ObserveProject(t.Context(), NativeInventoryRoot{Path: root, ResourceKey: key})
	must(t, err)
	must(t, os.WriteFile(file, []byte(second+"/new\n"), 0600))
	must(t, os.Chtimes(file, info.ModTime(), info.ModTime()))
	changes, partial, err := snapshot.Changes(t.Context(), nil)
	must(t, err)
	if partial || len(changes) != 1 || changes[0].Path != second+"/c" || !strings.Contains(changes[0].Patch, "-client/b/src/old\n+client/b/src/new") {
		t.Fatalf("同名文件或内容基线错误 %+v", changes)
	}
}

func TestProjectReaderRejectsReplacedParent(t *testing.T) {
	root := t.TempDir()
	dir, err := os.OpenRoot(root)
	must(t, err)
	defer dir.Close()
	must(t, dir.Mkdir("nested", 0700))
	reader := projectFileReader{root: dir}
	for _, name := range []string{"nested/a", "nested/b"} {
		must(t, dir.WriteFile(name, []byte(name), 0600))
		f, err := reader.open(name)
		must(t, err)
		must(t, f.Close())
	}
	must(t, dir.Rename("nested", "moved"))
	must(t, dir.Mkdir("nested", 0700))
	if err := reader.closeParent(); !errors.Is(err, ErrConflict) {
		t.Fatalf("目录替换未被发现 %v", err)
	}
}

func BenchmarkObserveProjectSiblings(b *testing.B) {
	path, key, _, err := ResolveRoot(b.TempDir())
	must(b, err)
	root := NativeInventoryRoot{Path: path, ResourceKey: key}
	body := []byte(strings.Repeat("export const item = 0;\n", 200))
	for i := range 1500 {
		file := filepath.Join(path, fmt.Sprintf("client/features/feature%d/components/list/items/item%d.tsx", i/50, i))
		must(b, os.MkdirAll(filepath.Dir(file), 0700))
		must(b, os.WriteFile(file, body, 0600))
	}
	for b.Loop() {
		snapshot, err := ObserveProject(b.Context(), root)
		must(b, err)
		if len(snapshot.entries) != 1500 {
			b.Fatalf("文件数错误 %d", len(snapshot.entries))
		}
	}
}
