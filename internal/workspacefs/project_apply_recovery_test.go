package workspacefs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestApplyProjectEditRejectsOverlappingRecovery(t *testing.T) {
	outer := viewDir(t)
	child := filepath.Join(outer, "project")
	must(t, os.Mkdir(child, 0700))
	source := viewRoot(t, child)
	file := filepath.Join(source.Path, "report")
	must(t, os.WriteFile(file, []byte("draft"), 0644))
	alias := filepath.Join(outer, "alias")
	must(t, os.Symlink(source.Path, alias))
	edit := ProjectEdit{"report", projectText("draft"), projectText("agent")}
	for _, dir := range []string{source.Path, outer, filepath.Join(source.Path, "recovery"), filepath.Join(alias, "new", "proof")} {
		if _, err := ApplyProjectEdit(t.Context(), source, edit, dir); !errors.Is(err, ErrConflict) {
			t.Fatalf("恢复目录与项目重叠 %s %v", dir, err)
		}
		checkProjectText(t, file, "draft")
	}
	items, err := os.ReadDir(source.Path)
	must(t, err)
	if len(items) != 1 {
		t.Fatalf("在项目里创建了恢复文件 %v", items)
	}
}

func TestInspectProjectApplyIncludesInterruptedExchange(t *testing.T) {
	source, work, recovery := applyTestRoot(t), viewRoot(t, viewDir(t)), viewDir(t)
	must(t, os.WriteFile(filepath.Join(source.Path, "draft"), []byte("before"), 0644))
	_, err := PrepareProjectView(t.Context(), source, work, recovery)
	must(t, err)
	must(t, os.Remove(filepath.Join(work.Path, "draft")))
	must(t, os.Mkdir(filepath.Join(work.Path, "docs"), 0700))
	must(t, os.WriteFile(filepath.Join(work.Path, "docs/new"), []byte("agent"), 0644))
	for _, edit := range []ProjectEdit{{"draft", projectText("before"), nil}, {"docs/new", nil, projectText("agent")}} {
		_, err := ApplyProjectEdit(t.Context(), source, edit, recovery)
		must(t, err)
	}
	first, err := InspectProjectApply(t.Context(), source, work, recovery)
	must(t, err)
	if first == nil || first.Count != 2 || !slices.Equal(first.Paths, []string{"docs/new", "draft"}) {
		t.Fatalf("缺少新增或删除的路径 %+v", first)
	}
	var intent projectApplyIntent
	data, err := os.ReadFile(filepath.Join(recovery, projectApplyKey("draft"), "intent.json"))
	must(t, err)
	must(t, json.Unmarshal(data, &intent))
	stage := filepath.Join(source.Path, intent.Stage)
	must(t, os.WriteFile(stage, []byte("concurrent user edit"), 0600))
	second, err := InspectProjectApply(t.Context(), source, work, recovery)
	must(t, err)
	if second == nil || second.Revision == first.Revision || second.Count != 3 || !slices.Contains(second.Paths, intent.Stage) {
		t.Fatalf("未核对中断交换的暂存文件 %+v", second)
	}
	must(t, os.Chmod(stage, 0644))
	third, err := InspectProjectApply(t.Context(), source, work, recovery)
	must(t, err)
	if third == nil || third.Revision == second.Revision {
		t.Fatal("暂存文件权限变化未使旧版本失效")
	}
	checkProjectText(t, stage, "concurrent user edit")
	if _, err := os.Lstat(filepath.Join(source.Path, "draft")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("恢复检查重写了项目 %v", err)
	}
	must(t, os.Rename(filepath.Join(source.Path, "docs"), filepath.Join(source.Path, "moved")))
	must(t, os.Mkdir(filepath.Join(source.Path, "docs"), 0700))
	must(t, os.WriteFile(filepath.Join(source.Path, "docs/new"), []byte("agent"), 0644))
	if _, err := InspectProjectApply(t.Context(), source, work, recovery); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("父目录替换后仍可确认 %v", err)
	}
}

func TestApplyProjectEditRetryKeepsMissingJournalAndParent(t *testing.T) {
	source, work, recovery := applyTestRoot(t), viewRoot(t, viewDir(t)), viewDir(t)
	_, err := PrepareProjectView(t.Context(), source, work, recovery)
	must(t, err)
	edit := ProjectEdit{"docs/new", nil, projectText("agent")}
	must(t, os.Mkdir(filepath.Join(work.Path, "docs"), 0700))
	must(t, os.WriteFile(filepath.Join(work.Path, edit.Path), edit.After.Data, 0644))
	_, err = ApplyProjectEdit(t.Context(), source, edit, recovery)
	must(t, err)
	record := filepath.Join(recovery, projectApplyKey(edit.Path))
	must(t, os.Rename(record, filepath.Join(t.TempDir(), "missing")))
	parent := filepath.Join(source.Path, "docs")
	must(t, os.Rename(parent, filepath.Join(source.Path, "moved")))
	if _, err := ApplyProjectEdit(t.Context(), source, edit, recovery); !errors.Is(err, ErrConflict) {
		t.Fatalf("缺少整条写入记录，多次执行仍可写入 %v", err)
	}
	for _, name := range []string{record, parent} {
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("重试重建了 %s %v", name, err)
		}
	}
	checkProjectText(t, filepath.Join(source.Path, "moved/new"), "agent")
}
