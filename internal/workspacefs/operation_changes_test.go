package workspacefs

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestOperationChangesScopeAndLimits(t *testing.T) {
	roots := map[string]OperationRoot{"a": {Prefix: "目录 1/"}, "b": {Prefix: "目录 2/"}}
	blobs := map[string]string{}
	create := func(root, name, body string) domain.WorkspaceOperation {
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		blobs[digest] = body
		return domain.WorkspaceOperation{Kind: "create", ResourceKey: root, Outcome: domain.OperationDone, Effects: []domain.WorkspaceOperationEffect{
			{Path: name, Before: domain.WorkspacePathState{Kind: "absent"}, After: domain.WorkspacePathState{Kind: "file", SHA256: digest, Size: int64(len(body))}},
		}}
	}
	open := func(hash string) (io.ReadCloser, error) {
		s, ok := blobs[hash]
		if !ok {
			return nil, os.ErrNotExist
		}
		return io.NopCloser(strings.NewReader(s)), nil
	}
	corrupt := create("a", "corrupt", "不应出现")
	blobs[corrupt.Effects[0].After.SHA256] = "损坏内容"
	ops := []domain.WorkspaceOperation{
		create("a", "same", "第一份\n"),
		create("b", "same", "第二份\n"),
		create("c", "forbidden", "其他目录\n"),
		create("a", ".env.local", "私有配置"),
		create("b", "dir/.ssh/id", "私有文件"),
		create("a", "bin", "\x00\xff"),
		create("b", "large", strings.Repeat("x", maxSampleBytes+1)), corrupt,
	}
	for _, state := range []domain.OperationOutcome{domain.OperationPending, domain.OperationUnchanged, domain.OperationUnknown, domain.OperationSyncError} {
		op := create("a", string(state), "未确认\n")
		op.Outcome = state
		ops = append(ops, op)
	}
	files, partial, err := OperationChanges(t.Context(), ops, roots, open, nil)
	if err != nil || !partial || len(files) != 5 {
		t.Fatalf("目录隔离、私有路径或未完成操作错误 %+v %v", files, err)
	}
	if files[0].Key == files[1].Key || !strings.Contains(files[0].Patch, "+第一份\n") || !strings.Contains(files[1].Patch, "+第二份\n") || !files[2].Binary || files[2].Patch != "" {
		t.Fatalf("目录或二进制展示错误 %+v", files)
	}
	for _, file := range files[3:] {
		if file.Patch != "" || !file.Partial {
			t.Fatalf("缺损或超限数据被展示 %+v", file)
		}
	}
	ops = nil
	for i := 0; i < maxChangeFiles+1; i++ {
		ops = append(ops, create("a", fmt.Sprint(i), "x"))
	}
	files, partial, err = OperationChanges(t.Context(), ops, roots, open, nil)
	if err != nil || !partial || len(files) != maxChangeFiles {
		t.Fatalf("文件数上限未生效 %d %t %v", len(files), partial, err)
	}
}

func TestOperationChangesRenameChain(t *testing.T) {
	blobs := map[string]string{}
	file := func(body string) domain.WorkspacePathState {
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		blobs[digest] = body
		return domain.WorkspacePathState{Kind: "file", SHA256: digest, Size: int64(len(body))}
	}
	open := func(hash string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(blobs[hash])), nil }
	absent := domain.WorkspacePathState{Kind: "absent"}
	rename := func(src, dst string, state domain.WorkspacePathState) domain.WorkspaceOperation {
		return domain.WorkspaceOperation{Kind: "rename", Outcome: domain.OperationDone, ResourceKey: "root", Effects: []domain.WorkspaceOperationEffect{
			{Path: src, Before: state, After: absent},
			{Path: dst, Before: absent, After: state},
		}}
	}
	before, after := file("草稿\n"), file("草稿\n新增\n")
	ops := []domain.WorkspaceOperation{
		rename("a", "b", before),
		{Kind: "replace", Outcome: domain.OperationDone, ResourceKey: "root", Effects: []domain.WorkspaceOperationEffect{{Path: "b", Before: before, After: after}}},
		rename("b", "c", after),
	}
	roots := map[string]OperationRoot{"root": {Existing: map[string]bool{"a": true}}}
	files, partial, err := OperationChanges(t.Context(), ops, roots, open, nil)
	if err != nil || partial || len(files) != 1 || files[0].Type != "rename" || files[0].Path != "c" || files[0].OldPath != "a" || files[0].Preexisting == nil || !*files[0].Preexisting || files[0].Additions != 1 || files[0].Deletions != 0 {
		t.Fatalf("重命名与连续编辑未正确合并 %+v %v", files, err)
	}
	replay := t.TempDir()
	must(t, os.WriteFile(filepath.Join(replay, "a"), []byte("草稿\n"), 0600))
	cmd := exec.Command("git", "apply", "--no-index", "-")
	cmd.Dir, cmd.Stdin = replay, strings.NewReader(files[0].Patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("重命名差异未能重放 %v %s", err, out)
	}
	if data, err := os.ReadFile(filepath.Join(replay, "c")); err != nil || string(data) != "草稿\n新增\n" {
		t.Fatalf("重放后内容不符 %s %v", data, err)
	}
	secret := file("私有内容\n")
	invisible, _, err := OperationChanges(t.Context(), []domain.WorkspaceOperation{
		rename(".env", "public", secret),
		{Kind: "replace", Outcome: domain.OperationDone, ResourceKey: "root", Effects: []domain.WorkspaceOperationEffect{{Path: "public", Before: secret, After: after}}},
	}, roots, open, []domain.FileChange{{WorktreeDiffFile: domain.WorktreeDiffFile{Path: "public"}, Patch: "+私有内容"}})
	if err != nil || len(invisible) != 0 {
		t.Fatalf("改名暴露了私有文件 %+v %v", invisible, err)
	}
	external := file("其他人写入\n")
	files, partial, err = OperationChanges(t.Context(), []domain.WorkspaceOperation{rename("a", "b", before), rename("b", "c", external)}, roots, open, nil)
	if err != nil || partial || len(files) != 1 || !files[0].Interleaved || files[0].Additions != 0 || files[0].Deletions != 0 || strings.Contains(files[0].Patch, "其他人写入") {
		t.Fatalf("错误计入外部改动 %+v %v", files, err)
	}
}
