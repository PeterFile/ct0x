package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func viewRoot(t *testing.T, dir string) NativeInventoryRoot {
	t.Helper()
	path, key, _, err := ResolveRoot(dir)
	must(t, err)
	return NativeInventoryRoot{Path: path, ResourceKey: key}
}

func viewDir(t *testing.T) string {
	t.Helper()
	dir := worktreeTempDir(t)
	must(t, os.Chmod(dir, 0700))
	return dir
}

func TestProjectViewSeparatesConcurrentEdits(t *testing.T) {
	for _, useGit := range []bool{false, true} {
		t.Run(fmt.Sprintf("git=%t", useGit), func(t *testing.T) {
			source := viewRoot(t, worktreeTempDir(t))
			shared := "source/main.go"
			must(t, os.Mkdir(filepath.Join(source.Path, "source"), 0700))
			writeWorktreeFile(t, source.Path, shared, "index\n")
			var index []byte
			if useGit {
				newReviewRepository(t, source.Path)
				reviewGit(t, source.Path, "add", shared)
				var err error
				index, err = os.ReadFile(filepath.Join(source.Path, ".git/index"))
				must(t, err)
			}
			writeWorktreeFile(t, source.Path, shared, "draft\n")
			writeWorktreeFile(t, source.Path, "C", "untracked\n")
			var views [2]*ProjectView
			var roots [2]NativeInventoryRoot
			for i := range roots {
				roots[i] = viewRoot(t, viewDir(t))
				view, err := PrepareProjectView(t.Context(), source, roots[i], viewDir(t))
				must(t, err)
				views[i] = view
				if data, err := os.ReadFile(filepath.Join(roots[i].Path, "C")); err != nil || string(data) != "untracked\n" {
					t.Fatalf("未带入当前草稿 %q %v", data, err)
				}
				if _, err := os.Lstat(filepath.Join(roots[i].Path, ".git")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("副本含有原项目的 Git 元数据")
				}
			}
			t.Run("concurrent", func(t *testing.T) {
				for i, name := range []string{"A", "B"} {
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						writeWorktreeFile(t, roots[i].Path, name, name+"\n")
						writeWorktreeFile(t, roots[i].Path, shared, name+" edit\n")
					})
				}
				t.Run("user", func(t *testing.T) {
					t.Parallel()
					writeWorktreeFile(t, source.Path, "C", "user\n")
				})
			})
			for i, name := range []string{"A", "B"} {
				files, partial, err := views[i].Changes(t.Context(), map[string]bool{shared: true})
				must(t, err)
				if partial || len(files) != 2 || files[0].Path != name || files[0].Type != "add" || files[1].Path != shared ||
					files[1].Preexisting == nil || !*files[1].Preexisting || files[0].Attribution != "isolated" || files[1].Attribution != "isolated" ||
					!strings.Contains(files[1].Patch, "-draft\n+"+name+" edit\n") {
					t.Fatalf("变更混入其他版本 %+v", files)
				}
				old, next, err := views[i].Read(t.Context(), shared)
				must(t, err)
				if old == nil || next == nil || string(old.Data) != "draft\n" || string(next.Data) != name+" edit\n" {
					t.Fatalf("无法独立读取 %v %v", old, next)
				}
				if _, _, err := views[i].Read(t.Context(), "C"); err == nil {
					t.Fatal("读取了不属于本轮的变更")
				}
			}
			for name, expected := range map[string]string{"C": "user\n", shared: "draft\n"} {
				data, err := os.ReadFile(filepath.Join(source.Path, name))
				must(t, err)
				if string(data) != expected {
					t.Fatalf("原文件 %s 被改写 %q", name, data)
				}
			}
			if useGit {
				data, err := os.ReadFile(filepath.Join(source.Path, ".git/index"))
				must(t, err)
				if !bytes.Equal(index, data) {
					t.Fatal("暂存区被改写")
				}
			}
		})
	}
}

func TestProjectViewExcludesLinksAndPrivateFiles(t *testing.T) {
	source := viewRoot(t, worktreeTempDir(t))
	source.Protected = []string{"external"}
	for _, name := range []string{".agent-workspace-apply-other", "credentials.json", ".env.test", ".cache", ".local", ".git", ".codex", "node_modules", "External", "linked", ".pypirc", "id_ecdsa", "token.pem", ".docker"} {
		writeWorktreeFile(t, source.Path, name, "secret")
	}
	must(t, os.Link(filepath.Join(source.Path, "linked"), filepath.Join(source.Path, "alias")))
	must(t, os.Symlink("linked", filepath.Join(source.Path, "symbolic")))
	must(t, os.Mkdir(filepath.Join(source.Path, "empty"), 0700))
	work := viewRoot(t, viewDir(t))
	recovery := viewDir(t)
	view, err := PrepareProjectView(t.Context(), source, work, recovery)
	must(t, err)
	for _, dir := range []string{work.Path, filepath.Join(recovery, "base")} {
		entries, err := os.ReadDir(dir)
		must(t, err)
		if len(entries) != 1 || entries[0].Name() != "empty" || !entries[0].IsDir() {
			t.Fatalf("副本包含不可共享的文件 %v", entries)
		}
	}
	must(t, os.Symlink(filepath.Join(source.Path, "linked"), filepath.Join(work.Path, "copy")))
	if _, _, err := view.Changes(t.Context(), nil); err == nil {
		t.Fatal("副本中的符号链接未阻止归属")
	}
}

func TestProjectViewRejectsUnobservedWrites(t *testing.T) {
	for _, name := range []string{".local/notes", "src/.env", ".agent-workspace-apply-interim", ".git/index", "node_modules/tool", "Protected/entry", "alias", ".docker/config.json", "config/token.pem", "id_ecdsa", ".pypirc"} {
		t.Run(name, func(t *testing.T) {
			source, work := viewRoot(t, viewDir(t)), viewRoot(t, viewDir(t))
			source.Protected = []string{"protected"}
			writeWorktreeFile(t, source.Path, "notes", "draft")
			must(t, os.Symlink("notes", filepath.Join(source.Path, "alias")))
			view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
			must(t, err)
			target := filepath.Join(work.Path, name)
			must(t, os.MkdirAll(filepath.Dir(target), 0700))
			writeWorktreeFile(t, work.Path, name, "private")
			files, partial, err := view.Changes(t.Context(), nil)
			if !errors.Is(err, ErrNativeInventoryIncomplete) || !partial || len(files) != 0 {
				t.Fatalf("未核实的写入被忽略或公开 %+v %v %v", files, partial, err)
			}
			if _, _, err := view.Read(t.Context(), name); err == nil {
				t.Fatal("读取了未纳入副本的路径")
			}
			must(t, os.Rename(filepath.Join(work.Path, "notes"), target))
			writeWorktreeFile(t, work.Path, "clean", "update")
			files, partial, err = view.Changes(t.Context(), nil)
			if !errors.Is(err, ErrNativeInventoryIncomplete) || !partial || len(files) != 2 ||
				files[0].Path != "clean" || files[0].Attribution != "isolated" || files[1].Path != "notes" || files[1].Attribution != "conflict" {
				t.Fatalf("移出可核对范围时归属错误 %+v %v %v", files, partial, err)
			}
			if _, _, err := view.Read(t.Context(), "notes"); !errors.Is(err, ErrConflict) {
				t.Fatalf("未阻止误删 %v", err)
			}
			if _, next, err := view.Read(t.Context(), "clean"); err != nil || next == nil || string(next.Data) != "update" {
				t.Fatalf("未保留无关改动 %v %v", next, err)
			}
		})
	}
}

func TestProjectViewShowsPermissionChanges(t *testing.T) {
	source, work := viewRoot(t, viewDir(t)), viewRoot(t, viewDir(t))
	writeWorktreeFile(t, source.Path, "memo", "draft")
	writeWorktreeFile(t, source.Path, "image", "\x00")
	view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
	must(t, err)
	for _, name := range []string{"memo", "image"} {
		must(t, os.Chmod(filepath.Join(work.Path, name), 0644))
	}
	files, partial, err := view.Changes(t.Context(), nil)
	must(t, err)
	if partial || len(files) != 2 || !files[0].Binary || files[1].Binary {
		t.Fatalf("权限变更记录错误 %+v", files)
	}
	for _, file := range files {
		if !strings.Contains(file.Patch, "old mode 100600\nnew mode 100644\n") || file.Additions != 0 || file.Deletions != 0 {
			t.Fatalf("未记录实际权限变化 %+v", file)
		}
	}
}

func TestProjectViewRejectsDeleteBeforeRenameDestination(t *testing.T) {
	source, work := viewRoot(t, viewDir(t)), viewRoot(t, viewDir(t))
	writeWorktreeFile(t, source.Path, "a", "draft")
	view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
	must(t, err)
	must(t, os.Rename(filepath.Join(work.Path, "a"), filepath.Join(work.Path, "b")))
	writeWorktreeFile(t, source.Path, "b", "other")
	writeWorktreeFile(t, work.Path, "clean", "update")
	files, _, err := view.Changes(t.Context(), nil)
	must(t, err)
	if len(files) != 3 || files[2].Path != "a" {
		t.Fatalf("缺少逐文件证据 %+v", files)
	}
	if _, _, err := view.Read(t.Context(), "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("目标冲突时仍可删除原文件 %v", err)
	}
	for name, want := range map[string]string{"b": "draft", "clean": "update"} {
		_, next, err := view.Read(t.Context(), name)
		if err != nil || next == nil || string(next.Data) != want {
			t.Fatalf("无法核对 %s %v %v", name, next, err)
		}
	}
	writeWorktreeFile(t, source.Path, "b", "draft")
	if old, next, err := view.Read(t.Context(), "a"); err != nil || old == nil || string(old.Data) != "draft" || next != nil {
		t.Fatalf("核实移动后不能读取原文件 %v %v %v", old, next, err)
	}
	writeWorktreeFile(t, source.Path, "b", "other")
	if _, _, err := view.Read(t.Context(), "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("重试时未复核移动目标 %v", err)
	}
}

func TestProjectViewDoesNotGuessRenameByContent(t *testing.T) {
	source, work := viewRoot(t, viewDir(t)), viewRoot(t, viewDir(t))
	writeWorktreeFile(t, source.Path, "a", "draft")
	view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
	must(t, err)
	must(t, os.Rename(filepath.Join(work.Path, "a"), filepath.Join(work.Path, "b")))
	writeWorktreeFile(t, work.Path, "b", "edited")
	writeWorktreeFile(t, source.Path, "b", "other")
	for _, root := range []NativeInventoryRoot{source, work} {
		writeWorktreeFile(t, root.Path, "unrelated", "draft")
	}
	files, _, err := view.Changes(t.Context(), nil)
	must(t, err)
	if len(files) != 3 || files[2].Attribution != "conflict" {
		t.Fatalf("误把内容相同的其他文件当成移动目标 %+v", files)
	}
	if _, _, err := view.Read(t.Context(), "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("移动后又编辑时仍可删除原文件 %v", err)
	}
}

func TestProjectViewMoveOverUnchangedDestination(t *testing.T) {
	source, work := viewRoot(t, viewDir(t)), viewRoot(t, viewDir(t))
	for _, name := range []string{"a", "b"} {
		writeWorktreeFile(t, source.Path, name, "draft")
	}
	view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
	must(t, err)
	must(t, os.Rename(filepath.Join(work.Path, "a"), filepath.Join(work.Path, "b")))
	writeWorktreeFile(t, source.Path, "b", "other")
	_, _, err = view.Changes(t.Context(), nil)
	must(t, err)
	if _, _, err := view.Read(t.Context(), "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("移动目标不在差异中时仍可删除原文件 %v", err)
	}
}

func TestProjectViewDeletionNeedsCompleteEvidence(t *testing.T) {
	source, work := viewRoot(t, viewDir(t)), viewRoot(t, viewDir(t))
	writeWorktreeFile(t, source.Path, "notes", "draft")
	view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
	must(t, err)
	must(t, os.Remove(filepath.Join(work.Path, "notes")))
	files, partial, err := view.Changes(t.Context(), nil)
	must(t, err)
	if partial || len(files) != 1 || files[0].Attribution != "isolated" {
		t.Fatalf("单独删除的证据错误 %+v", files)
	}
	if before, after, err := view.Read(t.Context(), "notes"); err != nil || before == nil || string(before.Data) != "draft" || after != nil {
		t.Fatalf("无法核实单独删除 %v %v %v", before, after, err)
	}
	writeWorktreeFile(t, work.Path, ".env", "unobserved")
	if _, _, err := view.Changes(t.Context(), nil); !errors.Is(err, ErrNativeInventoryIncomplete) {
		t.Fatalf("误报完整证据 %v", err)
	}
	if _, _, err := view.Read(t.Context(), "notes"); !errors.Is(err, ErrConflict) {
		t.Fatalf("沿用了之前的删除证据 %v", err)
	}
}

func TestProjectViewRejectsUnverifiedVersions(t *testing.T) {
	for _, path := range []string{"base", "work", "source-root", "base-root", "work-root", "hardlink", "symlink", "parent"} {
		t.Run(path, func(t *testing.T) {
			source := viewRoot(t, worktreeTempDir(t))
			work := viewRoot(t, viewDir(t))
			recovery := viewDir(t)
			base := filepath.Join(recovery, "base")
			file := "src/note"
			must(t, os.Mkdir(filepath.Join(source.Path, "src"), 0700))
			writeWorktreeFile(t, source.Path, file, "old")
			view, err := PrepareProjectView(t.Context(), source, work, recovery)
			must(t, err)
			writeWorktreeFile(t, work.Path, file, "new")
			_, _, err = view.Changes(t.Context(), nil)
			must(t, err)
			target := filepath.Join(work.Path, file)
			switch path {
			case "base", "work":
				dir := map[string]string{"base": base, "work": work.Path}[path]
				info, err := os.Stat(filepath.Join(dir, file))
				must(t, err)
				writeWorktreeFile(t, dir, file, "bad")
				must(t, os.Chtimes(filepath.Join(dir, file), info.ModTime(), info.ModTime()))
			case "source-root", "base-root", "work-root":
				dir := map[string]string{"source-root": source.Path, "base-root": base, "work-root": work.Path}[path]
				must(t, os.Rename(dir, filepath.Join(worktreeTempDir(t), "old")))
				must(t, os.Mkdir(dir, 0700))
			case "hardlink":
				must(t, os.Link(target, filepath.Join(work.Path, "other")))
			case "symlink":
				must(t, os.Rename(target, filepath.Join(work.Path, "other")))
				must(t, os.Symlink("../other", target))
			case "parent":
				must(t, os.Rename(filepath.Dir(target), filepath.Join(work.Path, "other")))
				must(t, os.Symlink("other", filepath.Dir(target)))
			}
			if _, _, err := view.Read(t.Context(), file); err == nil {
				t.Fatal("读取了已被替换的版本")
			}
		})
	}
}

func TestProjectViewDistinguishesEmptyFromAbsent(t *testing.T) {
	source := viewRoot(t, worktreeTempDir(t))
	work := viewRoot(t, viewDir(t))
	writeWorktreeFile(t, source.Path, "old", "")
	must(t, os.Chmod(filepath.Join(source.Path, "old"), 0755))
	view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
	must(t, err)
	must(t, os.Rename(filepath.Join(work.Path, "old"), filepath.Join(work.Path, "new")))
	files, partial, err := view.Changes(t.Context(), nil)
	must(t, err)
	if partial || len(files) != 2 || files[0].Path != "new" || files[0].Type != "add" || files[1].Path != "old" || files[1].Type != "delete" {
		t.Fatalf("缺少逐路径证据 %+v", files)
	}
	before, after, err := view.Read(t.Context(), "new")
	must(t, err)
	if before != nil || after == nil || len(after.Data) != 0 || after.Mode != 0755 {
		t.Fatalf("新增空文件 %v %v", before, after)
	}
	if _, _, err := view.Read(t.Context(), "old"); !errors.Is(err, ErrConflict) {
		t.Fatalf("目标缺失时仍可删除原文件 %v", err)
	}
	must(t, os.WriteFile(filepath.Join(source.Path, "new"), after.Data, after.Mode))
	before, after, err = view.Read(t.Context(), "old")
	must(t, err)
	if before == nil || len(before.Data) != 0 || before.Mode != 0755 || after != nil {
		t.Fatalf("删除空文件 %v %v", before, after)
	}
	writeWorktreeFile(t, work.Path, "old", "")
	if _, _, err := view.Read(t.Context(), "old"); err == nil {
		t.Fatal("已删除路径重现后仍能合入")
	}
}

func TestProjectViewPreparationChecksRoots(t *testing.T) {
	source := viewRoot(t, viewDir(t))
	work := viewRoot(t, viewDir(t))
	nested := filepath.Join(source.Path, "nested")
	must(t, os.Mkdir(nested, 0700))
	for _, dirs := range []struct {
		source, work NativeInventoryRoot
		recovery     string
	}{
		{source, source, viewDir(t)}, {source, viewRoot(t, nested), viewDir(t)}, {source, work, nested}, {source, work, work.Path},
		{NativeInventoryRoot{Path: source.Path, ResourceKey: work.ResourceKey}, work, viewDir(t)},
	} {
		if _, err := PrepareProjectView(t.Context(), dirs.source, dirs.work, dirs.recovery); err == nil {
			t.Fatalf("未拒绝重叠或错误根目录 %+v", dirs)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := PrepareProjectView(ctx, source, work, viewDir(t)); !errors.Is(err, context.Canceled) {
		t.Fatalf("未响应取消 %v", err)
	}
	writeWorktreeFile(t, work.Path, "existing", "other")
	if _, err := PrepareProjectView(t.Context(), source, work, viewDir(t)); err == nil {
		t.Fatal("接受了非空工作目录")
	}
}

func TestProjectViewChecksLimitsBeforeUse(t *testing.T) {
	source := viewRoot(t, worktreeTempDir(t))
	work := viewRoot(t, viewDir(t))
	view, err := PrepareProjectView(t.Context(), source, work, viewDir(t))
	must(t, err)
	writeWorktreeFile(t, work.Path, ".agent-workspace-note", "\x00")
	writeWorktreeFile(t, work.Path, "large", "")
	file := filepath.Join(work.Path, "large")
	must(t, os.Truncate(file, maxSampleBytes+1))
	files, partial, err := view.Changes(t.Context(), nil)
	must(t, err)
	if !partial || len(files) != 2 || files[0].Path != ".agent-workspace-note" || !files[0].Binary || files[1].Path != "large" || !files[1].Partial || files[1].Patch != "" {
		t.Fatalf("二进制、临时文件或截断错误 %+v", files)
	}
	must(t, os.Truncate(file, maxSamplesBytes+1))
	files, _, err = view.Changes(t.Context(), nil)
	if !errors.Is(err, ErrNativeInventoryLimit) || len(files) != 0 {
		t.Fatalf("超限未中止 %v %+v", err, files)
	}
	if _, _, err := view.Read(t.Context(), ".agent-workspace-note"); err == nil {
		t.Fatal("核验失败后仍可沿用旧记录")
	}
}
