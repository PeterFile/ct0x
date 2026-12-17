package workspacefs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func applyTestRoot(t *testing.T) NativeInventoryRoot {
	t.Helper()
	root, key, _, err := ResolveRoot(t.TempDir())
	must(t, err)
	return NativeInventoryRoot{Path: root, ResourceKey: key}
}

func projectText(content string) *ProjectFile {
	return &ProjectFile{Data: []byte(content), Mode: 0644}
}

func checkProjectText(t *testing.T, file, want string) {
	t.Helper()
	data, err := os.ReadFile(file)
	must(t, err)
	if string(data) != want {
		t.Fatalf("%q 的内容为 %q，期望 %q", file, data, want)
	}
}

func TestApplyProjectEditMergesAndRetries(t *testing.T) {
	for _, tc := range []struct{ name, base, current, own, want string }{
		{"separate", "1\n2\n3\n", "A\n2\n3\n", "1\n2\nB\n", "A\n2\nB\n"},
		{"insert", "一\n二\n三", "零\n一\n二\n三", "一\n二\n补\n三", "零\n一\n二\n补\n三"},
		{"shared edit", "1\n2\n3\n4\n5\n", "A\n2\nX\n4\n5\n", "1\n2\nX\n4\nB\n", "A\n2\nX\n4\nB\n"},
		{"delete", "a\nb\nc\nd", "a\nb\nc\nD", "b\nc\nd", "b\nc\nD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := applyTestRoot(t)
			recovery := filepath.Join(t.TempDir(), "recovery")
			file := filepath.Join(root.Path, "data")
			must(t, os.WriteFile(file, []byte(tc.current), 0644))
			edit := ProjectEdit{Path: "data", Before: projectText(tc.base), After: projectText(tc.own)}
			result, err := ApplyProjectEdit(t.Context(), root, edit, recovery)
			must(t, err)
			if !result.Applied || string(result.Current.Data) != tc.current || string(result.Result.Data) != tc.want {
				t.Fatalf("落盘版本错误 %+v", result)
			}
			checkProjectText(t, file, tc.want)
			first, err := os.Stat(file)
			must(t, err)
			for _, dir := range []string{recovery, filepath.Join(t.TempDir(), "fresh")} {
				again, err := ApplyProjectEdit(t.Context(), root, edit, dir)
				must(t, err)
				latest, err := os.Stat(file)
				must(t, err)
				if again.Applied || !os.SameFile(first, latest) {
					t.Fatal("重试重复改写")
				}
			}
			must(t, os.WriteFile(file, []byte(tc.current), 0644))
			if _, err := ApplyProjectEdit(t.Context(), root, edit, recovery); !errors.Is(err, ErrConflict) {
				t.Fatalf("重复执行覆盖了用户撤回 %v", err)
			}
			checkProjectText(t, file, tc.current)
		})
	}
}

func TestApplyProjectEditConflictRetainsVersions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		base, own *ProjectFile
		current   string
	}{
		{"add", nil, projectText("agent"), "draft"},
		{"delete", projectText("before"), nil, "draft"},
		{"both replace", projectText("before"), projectText("agent"), "draft"},
		{"both insert", projectText("a\nb\n"), projectText("a\nc\nb\n"), "a\nd\nb\n"},
		{"binary", projectText("a\n\x00\nb"), projectText("z\n\x00\nb"), "a\n\x00\nc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := applyTestRoot(t)
			recovery := filepath.Join(t.TempDir(), "recovery")
			file := filepath.Join(root.Path, "x")
			must(t, os.WriteFile(file, []byte(tc.current), 0644))
			result, err := ApplyProjectEdit(t.Context(), root, ProjectEdit{Path: "x", Before: tc.base, After: tc.own}, recovery)
			if !errors.Is(err, ErrConflict) || result.Applied || result.Current == nil || string(result.Current.Data) != tc.current {
				t.Fatalf("应保留冲突版本 %+v %v", result, err)
			}
			checkProjectText(t, file, tc.current)
			backups, err := filepath.Glob(filepath.Join(recovery, "*", "current"))
			must(t, err)
			if len(backups) != 1 {
				t.Fatalf("缺少恢复版本 %v", backups)
			}
			checkProjectText(t, backups[0], tc.current)
		})
	}
}

func TestApplyProjectEditProtectsNestedRepositories(t *testing.T) {
	for _, kind := range []string{"plain-parent", "untracked", "gitlink", "linked-worktree"} {
		t.Run(kind, func(t *testing.T) {
			root := applyTestRoot(t)
			if kind != "plain-parent" {
				newReviewRepository(t, root.Path)
			}
			module := filepath.Join(root.Path, "packages/module")
			if kind == "linked-worktree" {
				reviewGit(t, root.Path, "worktree", "add", "--detach", module, "HEAD")
			} else {
				must(t, os.MkdirAll(module, 0700))
				newReviewRepository(t, module)
			}
			must(t, os.Mkdir(filepath.Join(module, "docs"), 0700))
			writeWorktreeFile(t, module, "docs/report", "base")
			reviewGit(t, module, "add", "docs/report")
			reviewGit(t, module, "commit", "-m", "report")
			if kind == "gitlink" {
				reviewGit(t, root.Path, "add", "packages/module")
				reviewGit(t, root.Path, "commit", "-m", "module")
			}
			writeWorktreeFile(t, module, "docs/report", "staged")
			reviewGit(t, module, "add", "docs/report")
			writeWorktreeFile(t, module, "docs/report", "draft")
			writeWorktreeFile(t, module, "notes", "untracked")
			recovery := viewDir(t)
			for _, edit := range []ProjectEdit{
				{"packages/module/docs/report", &ProjectFile{[]byte("draft"), 0600}, projectText("replace")},
				{"packages/module/notes", &ProjectFile{[]byte("untracked"), 0600}, nil},
				{"packages/module/new/notes", nil, projectText("add")},
			} {
				result, err := ApplyProjectEdit(t.Context(), root, edit, recovery)
				if !errors.Is(err, ErrConflict) || result.Applied {
					t.Errorf("未保护嵌套仓库中的 %s，结果为 %+v %v", edit.Path, result, err)
				}
			}
			checkProjectText(t, filepath.Join(module, "docs/report"), "draft")
			checkProjectText(t, filepath.Join(module, "notes"), "untracked")
			if reviewGit(t, module, "show", ":docs/report") != "staged" {
				t.Fatal("嵌套仓库的暂存内容发生变化")
			}
			if _, err := os.Stat(filepath.Join(module, "new")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("嵌套仓库中不应创建目录 %v", err)
			}
			sibling := ProjectEdit{"packages/module2/result", nil, projectText("ok")}
			_, err := ApplyProjectEdit(t.Context(), root, sibling, recovery)
			must(t, err)
			checkProjectText(t, filepath.Join(root.Path, sibling.Path), "ok")
		})
	}
}

func TestApplyProjectEditRacingWriters(t *testing.T) {
	for _, same := range []bool{false, true} {
		root := applyTestRoot(t)
		file := filepath.Join(root.Path, "data")
		base := projectText("1\n2\n3\n")
		must(t, os.WriteFile(file, base.Data, 0644))
		second := "1\n2\nB\n"
		if same {
			second = "B\n2\n3\n"
		}
		start := make(chan struct{})
		done := make(chan error, 2)
		for _, update := range []string{"A\n2\n3\n", second} {
			dir := filepath.Join(t.TempDir(), "recovery")
			go func() {
				<-start
				_, err := ApplyProjectEdit(t.Context(), root, ProjectEdit{"data", base, projectText(update)}, dir)
				done <- err
			}()
		}
		close(start)
		x, y := <-done, <-done
		if !same {
			must(t, errors.Join(x, y))
			checkProjectText(t, file, "A\n2\nB\n")
		} else {
			if !errors.Is(errors.Join(x, y), ErrConflict) || (x != nil && y != nil) {
				t.Fatalf("应只写入一版 %v %v", x, y)
			}
			data, err := os.ReadFile(file)
			must(t, err)
			if string(data) != "A\n2\n3\n" && string(data) != second {
				t.Fatalf("文件不完整 %q", data)
			}
		}
	}
}

func TestApplyProjectEditCreateDelete(t *testing.T) {
	root := applyTestRoot(t)
	edit := ProjectEdit{"src/bin/script", nil, &ProjectFile{[]byte("ok"), 0750}}
	for _, change := range []ProjectEdit{edit, {edit.Path, edit.After, nil}} {
		dir := filepath.Join(t.TempDir(), "recovery")
		for _, apply := range []bool{true, false} {
			result, err := ApplyProjectEdit(t.Context(), root, change, dir)
			must(t, err)
			if result.Applied != apply {
				t.Fatalf("重试状态错误 %+v", result)
			}
			path := filepath.Join(root.Path, change.Path)
			stat, err := os.Stat(path)
			if change.After == nil {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("未删除文件 %v", err)
				}
			} else {
				must(t, err)
				if stat.Mode().Perm() != 0750 {
					t.Fatalf("文件权限错误 %v", stat.Mode())
				}
				checkProjectText(t, path, "ok")
			}
		}
	}
	files, err := os.ReadDir(filepath.Join(root.Path, "src/bin"))
	must(t, err)
	if len(files) != 0 {
		t.Fatalf("留下临时文件 %v", files)
	}
}

func TestApplyProjectEditRejectsUnsafeTargets(t *testing.T) {
	root := applyTestRoot(t)
	outside := t.TempDir()
	original := filepath.Join(outside, "data")
	must(t, os.WriteFile(original, []byte("draft"), 0644))
	must(t, os.Symlink(outside, filepath.Join(root.Path, "link")))
	must(t, os.Symlink(original, filepath.Join(root.Path, "symlink")))
	must(t, os.Link(original, filepath.Join(root.Path, "hardlink")))
	for _, name := range []string{"link/data", "hardlink", "symlink", "x/../data", ".git/index", "a/.env"} {
		dir := filepath.Join(t.TempDir(), "recovery")
		_, err := ApplyProjectEdit(t.Context(), root, ProjectEdit{name, projectText("draft"), projectText("bad")}, dir)
		if !errors.Is(err, ErrConflict) && !errors.Is(err, ErrPath) {
			t.Errorf("拒绝写入 %q 的依据错误 %v", name, err)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("不应采集或处理 %q", name)
		}
	}
	checkProjectText(t, original, "draft")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	edit := ProjectEdit{"new", nil, projectText("bad")}
	if _, err := ApplyProjectEdit(ctx, root, edit, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消未生效 %v", err)
	}
	root.ResourceKey += "1"
	if _, err := ApplyProjectEdit(t.Context(), root, edit, t.TempDir()); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("未核对目录身份 %v", err)
	}
	if _, err := os.Stat(filepath.Join(root.Path, edit.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("意外写入 %v", err)
	}
}

func TestProjectApplyPreservesEditBetweenReadAndInstall(t *testing.T) {
	for _, action := range []string{"create", "update", "delete"} {
		t.Run(action, func(t *testing.T) {
			root := applyTestRoot(t)
			parent, err := os.OpenRoot(root.Path)
			must(t, err)
			defer parent.Close()
			dir, err := parent.Open(".")
			must(t, err)
			defer dir.Close()
			result := ProjectApplyResult{}
			var original, candidate os.FileInfo
			if action != "create" {
				result.Current = projectText("before")
				original, err = writeApplyFile(parent, "data", result.Current)
				must(t, err)
			}
			if action != "delete" {
				result.Result = projectText("agent")
				candidate, err = writeApplyFile(parent, "stage", result.Result)
				must(t, err)
			}
			target := filepath.Join(root.Path, "data")
			must(t, os.WriteFile(target, []byte("user draft"), 0644))
			if err := result.install(parent, int(dir.Fd()), "data", "stage", original, candidate); !errors.Is(err, ErrConflict) {
				t.Fatalf("没有识别并发改动 %v", err)
			}
			checkProjectText(t, target, "user draft")
		})
	}
}

func TestApplyProjectEditDoesNotDiscardInterruptedExchange(t *testing.T) {
	root := applyTestRoot(t)
	file := filepath.Join(root.Path, "data")
	must(t, os.WriteFile(file, []byte("before"), 0644))
	recovery := filepath.Join(t.TempDir(), "recovery")
	edit := ProjectEdit{"data", projectText("before"), projectText("own")}
	_, err := ApplyProjectEdit(t.Context(), root, edit, recovery)
	must(t, err)
	items, err := filepath.Glob(filepath.Join(recovery, "*", "intent.json"))
	must(t, err)
	if len(items) != 1 {
		t.Fatalf("缺少写入记录 %v", items)
	}
	data, err := os.ReadFile(items[0])
	must(t, err)
	var saved projectApplyIntent
	must(t, json.Unmarshal(data, &saved))
	if saved.Path != edit.Path || saved.ResourceKey != root.ResourceKey || saved.Stage == "" {
		t.Fatalf("写入记录信息不完整 %+v", saved)
	}
	unresolved := filepath.Join(root.Path, saved.Stage)
	must(t, os.WriteFile(unresolved, []byte("unverified user edit"), 0600))
	if _, err := ApplyProjectEdit(t.Context(), root, edit, recovery); !errors.Is(err, ErrConflict) {
		t.Fatalf("忽略了尚未核对的交换 %v", err)
	}
	checkProjectText(t, unresolved, "unverified user edit")
	checkProjectText(t, file, "own")
}

func TestApplyProjectEditKeepsLineBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, base, left, right, want string }{
		{"append", "count=1\n", "count=2", "count=1\nport=80\n", ""},
		{"append without final newline", "a\r\nb\r\n", "a\r\nc", "a\r\nb\r\nd", ""},
		{"replace multiple", "a\nb\n", "x\ny", "a\nb\nz\n", ""},
		{"keep final newline absent", "a\nb\nc\n", "A\nb\nc\n", "a\nb\nC", "A\nb\nC"},
		{"append after complete line", "one\r\n", "two\r\n", "one\r\nthree", "two\r\nthree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, versions := range [][2]string{{tc.left, tc.right}, {tc.right, tc.left}} {
				root := applyTestRoot(t)
				file := filepath.Join(root.Path, "rules")
				must(t, os.WriteFile(file, []byte(versions[0]), 0644))
				recovery := filepath.Join(t.TempDir(), "recovery")
				edit := ProjectEdit{"rules", projectText(tc.base), projectText(versions[1])}
				result, err := ApplyProjectEdit(t.Context(), root, edit, recovery)
				if tc.want == "" {
					if !errors.Is(err, ErrConflict) || result.Applied {
						t.Errorf("删除末行换行与追加发生冲突，结果 %+v %v", result, err)
					}
					checkProjectText(t, file, versions[0])
				} else {
					must(t, err)
					checkProjectText(t, file, tc.want)
				}
			}
		})
	}
}

func TestApplyProjectEditPreservesExtendedAttributes(t *testing.T) {
	root := applyTestRoot(t)
	file := filepath.Join(root.Path, "data")
	must(t, os.WriteFile(file, []byte("original"), 0644))
	const key = "user.agentworkspace"
	if err := unix.Setxattr(file, key, []byte("label"), 0); err != nil {
		t.Skip(err)
	}
	dir := filepath.Join(t.TempDir(), "recovery")
	result, err := ApplyProjectEdit(t.Context(), root, ProjectEdit{"data", projectText("original"), projectText("own")}, dir)
	if !errors.Is(err, ErrConflict) || result.Applied {
		t.Fatalf("原文件含扩展属性仍被替换 %+v %v", result, err)
	}
	checkProjectText(t, file, "original")
	label := make([]byte, 16)
	n, err := unix.Getxattr(file, key, label)
	must(t, err)
	if string(label[:n]) != "label" {
		t.Fatalf("扩展属性丢失 %q", label[:n])
	}
}

func TestApplyProjectEditChecksParentOnRetry(t *testing.T) {
	for _, edit := range []ProjectEdit{{"docs/item", nil, projectText("agent")}, {"docs/item", projectText("before"), nil}} {
		root := applyTestRoot(t)
		parent := filepath.Join(root.Path, "docs")
		recovery := filepath.Join(t.TempDir(), "recovery")
		if edit.After == nil {
			must(t, os.Mkdir(parent, 0700))
			must(t, os.WriteFile(filepath.Join(parent, "item"), []byte("user"), 0644))
		}
		_, err := ApplyProjectEdit(t.Context(), root, edit, recovery)
		if edit.After == nil && !errors.Is(err, ErrConflict) || edit.After != nil && err != nil {
			t.Fatalf("首次应用结果不符 %v", err)
		}
		must(t, os.Rename(parent, filepath.Join(root.Path, "moved")))
		if _, err := ApplyProjectEdit(t.Context(), root, edit, recovery); !errors.Is(err, ErrConflict) {
			t.Errorf("重试忽略了父目录变化 %v", err)
		}
		if _, err := os.Stat(parent); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("重建了已被用户移走的目录 %v", err)
		}
		must(t, os.Mkdir(parent, 0700))
		must(t, os.WriteFile(filepath.Join(parent, "item"), []byte("agent"), 0644))
		if _, err := ApplyProjectEdit(t.Context(), root, edit, recovery); !errors.Is(err, ErrConflict) {
			t.Fatalf("重试接受了不同身份的父目录 %v", err)
		}
	}
}
