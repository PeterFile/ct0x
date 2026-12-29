package workspacefs

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeFileChangesPatchRoundTrip(t *testing.T) {
	root := nativeTestRoot(t, t.TempDir())
	replay := t.TempDir()
	write := func(dir, name, value string) {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(value), 0600))
	}
	const name = "文档 1\t内容"
	const gap = "1\n2\n3\n4\n5\n6\n7\n8\n9\n"
	const old = "开头\n第一处\n" + gap + "第二处"
	const newText = "开头\n新内容\n插入\n" + gap + "末尾\n"
	for _, dir := range []string{root.Path, replay} {
		write(dir, name, old)
		write(dir, "stale", "old body")
		write(dir, "former-file", "replaced by directory")
		write(dir, "middle", "first\nlast\n")
		write(dir, "consecutive", "first\na\nb\nlast\n")
		write(dir, "move", "rename body")
		write(dir, "unchanged", "private draft")
	}
	var a, b NativeSamples
	before, err := CaptureNativeInventoryWithSamples(t.Context(), nativeTestBinding, []NativeInventoryRoot{root}, &a)
	must(t, err)
	write(root.Path, name, newText)
	write(root.Path, "middle", "first\na\nb\nlast\n")
	write(root.Path, "consecutive", "first\nlast\n")
	write(root.Path, "added", "新文件")
	write(root.Path, "empty", "")
	write(root.Path, "unchanged", "private draft")
	must(t, os.Remove(filepath.Join(root.Path, "stale")))
	must(t, os.Rename(filepath.Join(root.Path, "move"), filepath.Join(root.Path, "改名")))
	must(t, os.Chmod(filepath.Join(root.Path, "改名"), 0700))
	must(t, os.Remove(filepath.Join(root.Path, "former-file")))
	must(t, os.Mkdir(filepath.Join(root.Path, "former-file"), 0700))
	write(root.Path, "former-file/child", "new child")
	after, err := CaptureNativeInventoryWithSamples(t.Context(), nativeTestBinding, []NativeInventoryRoot{root}, &b)
	must(t, err)
	files, partial, _, err := NativeFileChanges(t.Context(), before, after, &a, &b)
	must(t, err)
	if partial || len(files) != 9 {
		t.Fatalf("变更记录不完整 %+v", files)
	}
	var combined strings.Builder
	for _, file := range files {
		if file.Path == name && (file.Additions != 3 || file.Deletions != 2 || strings.Count(file.Patch, "@@ -") != 2) {
			t.Fatalf("多段文本增删错误 %+v", file)
		}
		combined.WriteString(file.Patch)
	}
	if strings.Contains(combined.String(), "private draft") {
		t.Fatal("保留了未更改文件的内容")
	}
	cmd := exec.Command("git", "apply", "--no-index", "-")
	cmd.Dir, cmd.Stdin = replay, strings.NewReader(combined.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("重放失败 %v %s\n%s", err, out, combined.String())
	}
	for path, value := range map[string]string{name: newText, "middle": "first\na\nb\nlast\n", "consecutive": "first\nlast\n", "added": "新文件", "empty": "", "改名": "rename body", "former-file/child": "new child", "unchanged": "private draft"} {
		if body, err := os.ReadFile(filepath.Join(replay, path)); err != nil || string(body) != value {
			t.Fatalf("重放 %q 错误 %q %v", path, body, err)
		}
	}
	if info, err := os.Stat(filepath.Join(replay, "改名")); err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("重命名后缺失执行位 %v", err)
	}
	for _, path := range []string{"move", "stale"} {
		if _, err := os.Lstat(filepath.Join(replay, path)); !os.IsNotExist(err) {
			t.Fatalf("旧路径仍存在 %q", path)
		}
	}
}

func TestNativeFileChangesLimitsAndScope(t *testing.T) {
	roots := []NativeInventoryRoot{nativeTestRoot(t, t.TempDir()), nativeTestRoot(t, t.TempDir())}
	var prior, current NativeSamples
	old, err := CaptureNativeInventoryWithSamples(t.Context(), nativeTestBinding, roots, &prior)
	must(t, err)
	for i, root := range roots {
		must(t, os.WriteFile(filepath.Join(root.Path, "draft"), []byte(fmt.Sprintf("data %d", i)), 0600))
		must(t, os.WriteFile(filepath.Join(root.Path, ".env"), []byte("sensitive"), 0600))
		must(t, os.Mkdir(filepath.Join(root.Path, ".git"), 0700))
		must(t, os.WriteFile(filepath.Join(root.Path, ".git", "config"), []byte("private"), 0600))
	}
	must(t, os.WriteFile(filepath.Join(roots[0].Path, "large"), []byte(strings.Repeat("x", maxSampleBytes+1)), 0600))
	newInventory, err := CaptureNativeInventoryWithSamples(t.Context(), nativeTestBinding, roots, &current)
	must(t, err)
	files, partial, _, err := NativeFileChanges(t.Context(), old, newInventory, &prior, &current)
	must(t, err)
	if !partial || len(files) != 3 {
		t.Fatalf("未隔离私有内容或大文件 %+v", files)
	}
	seen := map[string]bool{}
	for _, f := range files {
		if seen[f.Key] || seen[f.Path] {
			t.Fatalf("同名文件冲突 %+v", f)
		}
		seen[f.Key], seen[f.Path] = true, true
		if strings.HasSuffix(f.Path, "/large") {
			if !f.Partial || f.Patch != "" {
				t.Fatal("不应保留超限文件的正文")
			}
		} else if !strings.Contains(f.Patch, "+data ") || f.Partial {
			t.Fatalf("缺少已核对文件 %+v", f)
		}
	}
	if !seen["目录 1/draft"] || !seen["目录 2/draft"] {
		t.Fatalf("缺少多根来源 %v", seen)
	}
}

func TestNativeFileChangesBoundedDiff(t *testing.T) {
	for _, test := range []struct {
		from, to       string
		added, removed int
		partial        bool
	}{
		{"a\nb\nc\nd\n", "a\nx\nc\nd\n", 1, 1, false},
		{"a\nd\n", "a\nb\nc\nd\n", 2, 0, false},
		{"a\nb\nc\nd\n", "a\nd\n", 0, 2, false},
		{"old\n", "old", 1, 1, false},
		{"a\nb\na\na\n", "b\na\nc\na\n", 1, 1, false},
		{strings.Repeat("a\n", 3000), strings.Repeat("b\n", 3000), 0, 0, true},
	} {
		b := patchBudget{remaining: maxChangePatch, cells: 16 << 20}
		var f domain.FileChange
		f.Path = "a"
		b.textPatch(&f, []byte(test.from), []byte(test.to), "100644", "100644")
		if f.Additions != test.added || f.Deletions != test.removed || f.Partial != test.partial || test.partial && f.Patch != "" {
			t.Fatalf("行统计或计算上限无效 %+v", f)
		}
	}
}
