package platform_test

import (
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestWorkspaceToolChanges(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "文件成员", domain.Permanent)
	root := t.TempDir()
	put := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const draft = "用户已有草稿\n"
	put("note.txt", draft)
	put("old.txt", "改名\n")
	put("remove.txt", "待删除\n")
	put("same", "原样\n")
	task, grant := f.authorizeWrite(t, owner, root)
	run, finish := startWorkspaceMCPWriteRun(t, f, task.ID)
	api, token := libraryAPI(t, f), run.request.MCPToken
	path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/changes"
	list := func(filter string) []domain.RunChanges {
		t.Helper()
		return libraryResponse[domain.Page[domain.RunChanges]](t, libraryRequest(t, api, "GET", path+filter, "", "", nil), 200).Items
	}
	read := func(name string) string {
		t.Helper()
		got, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile, domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: name})
		if err != nil || got.Revision == "" {
			t.Fatalf("读入 %s 失败 %v", name, err)
		}
		return got.Revision
	}
	write := func(name, value, id, rev string) domain.ID {
		t.Helper()
		got, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, token, domain.ToolWriteWorkspaceFile, domain.ToolWriteWorkspaceFileInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: id}, WriteGrantID: grant.ID, Path: name, Content: value, Revision: rev})
		if err != nil || got.OperationID == "" {
			t.Fatalf("写入 %s 失败 %v", name, err)
		}
		return got.OperationID
	}
	remove := func(name string) {
		t.Helper()
		_, err := policyMCP[domain.ToolDeleteWorkspaceFileResult](t, api, token, domain.ToolDeleteWorkspaceFile, domain.ToolDeleteWorkspaceFileInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "delete-" + name}, WriteGrantID: grant.ID, Path: name, Revision: read(name)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(list("")) != 0 {
		t.Fatal("写入前出现了变更")
	}
	rev := read("note.txt")
	const first = draft + "第一次添加\n"
	id := write("note.txt", first, "first", rev)
	if again := write("note.txt", first, "first", rev); again != id {
		t.Fatal("重放产生了新写入")
	}
	const external = first + "用户续改\n"
	put("note.txt", external)
	_, err := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, token, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "second"}, WriteGrantID: grant.ID, Path: "note.txt", Revision: read("note.txt"),
		Offset: int64(len(external)), Base64: base64.StdEncoding.EncodeToString([]byte("第二次添加\n"))})
	if err != nil {
		t.Fatal(err)
	}
	write("nested/result.txt", "暂存\n", "create", "")
	write("nested/result.txt", "最终\n", "replace", read("nested/result.txt"))
	write("temp.txt", "临时\n", "temporary", "")
	remove("temp.txt")
	write("same", "改后\n", "changed", read("same"))
	write("same", "原样\n", "restore", read("same"))
	remove("remove.txt")
	_, err = policyMCP[domain.ToolRenameWorkspaceFileResult](t, api, token, domain.ToolRenameWorkspaceFile, domain.ToolRenameWorkspaceFileInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "rename"}, WriteGrantID: grant.ID, Path: "old.txt", Destination: "new.txt", Revision: read("old.txt")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, token, domain.ToolWriteWorkspaceFile, domain.ToolWriteWorkspaceFileInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "rejected"}, WriteGrantID: grant.ID, Path: "note.txt", Revision: rev, Content: "旧版写入"}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("过期修订未被拒绝 %v", err)
	}
	if len(list("")) != 0 {
		t.Fatal("退出前不应发布记录")
	}
	question := consoleQuestion(t, f, run.identity, task.ID, "已有草稿", "ask before reply")
	finish()
	awaitWorkspaceMCPWriteState(t, f, run.identity.TurnID, domain.RunSucceeded)
	rows := list("?task_id=" + string(task.ID))
	if len(rows) != 1 || rows[0].Source != "workspace" || rows[0].Attribution != "confirmed" || rows[0].RunID != run.identity.TurnID || rows[0].MemberID != owner.ID || rows[0].ReplyMessageID == "" || rows[0].TriggerMessageID == "" || rows[0].Partial || rows[0].CreatedAt.IsZero() || len(rows[0].Files) != 4 {
		t.Fatalf("工具变更来源或数量不符 %+v", rows)
	}
	if len(list("?message_ids="+string(rows[0].ReplyMessageID))) != 1 || len(list("?channel_id=other")) != 0 {
		t.Fatal("变更查询范围不符")
	}
	if len(list("?message_ids="+string(question.SourceMessageID))) != 0 {
		t.Fatal("有正式答复时不应在提问下重复显示变更")
	}
	files := map[string]domain.FileChange{}
	for _, file := range rows[0].Files {
		files[file.Path] = file
	}
	note, created := files["note.txt"], files["nested/result.txt"]
	if note.Additions != 2 || note.Deletions != 0 || note.Type != "modify" || !note.Interleaved || created.Additions != 1 || created.Deletions != 0 || created.Type != "add" || files["remove.txt"].Deletions != 1 || files["remove.txt"].Type != "delete" || files["new.txt"].Type != "rename" || files["new.txt"].OldPath != "old.txt" {
		t.Fatalf("增删行或改名不符 %+v", files)
	}
	put("note.txt", "事后修改\n")
	reopenFixture(t, &f)
	api = libraryAPI(t, f)
	if len(list("")) != 1 {
		t.Fatal("重启后丢失历史")
	}
	fileURL := path + "/" + string(run.identity.TurnID) + "/file?key="
	patch := func(file domain.FileChange) string {
		t.Helper()
		page := libraryResponse[domain.WorktreeDiffPage](t, libraryRequest(t, api, "GET", fileURL+file.Key, "", "", nil), 200)
		if page.Partial {
			t.Fatal("测试数据应完整")
		}
		return page.Patch
	}
	changes := patch(note)
	if strings.Count(changes, "+第一次添加\n") != 1 || strings.Count(changes, "+第二次添加\n") != 1 || strings.Contains(changes, "+用户") || strings.Contains(changes, "事后修改") || strings.Contains(changes, "旧版写入") {
		t.Fatalf("混入用户改动或丢失成员改动 %q", changes)
	}
	replay := t.TempDir()
	if err := os.WriteFile(filepath.Join(replay, "old.txt"), []byte("改名\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(replay, "remove.txt"), []byte("待删除\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "apply", "--no-index", "-")
	cmd.Dir, cmd.Stdin = replay, strings.NewReader(patch(created)+patch(files["remove.txt"])+patch(files["new.txt"]))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Git 重放失败 %s %v", out, err)
	}
	for _, name := range []string{"old.txt", "remove.txt"} {
		if _, err := os.Stat(filepath.Join(replay, name)); !os.IsNotExist(err) {
			t.Fatalf("Git 重放后仍有 %s", name)
		}
	}
	for name, want := range map[string]string{"nested/result.txt": "最终\n", "new.txt": "改名\n"} {
		if got, err := os.ReadFile(filepath.Join(replay, name)); err != nil || string(got) != want {
			t.Fatalf("重放 %s 失败 %s %v", name, got, err)
		}
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("撤回历史")); err != nil {
		t.Fatal(err)
	}
	if len(list("")) != 0 || libraryRequest(t, api, "GET", fileURL+note.Key, "", "", nil).Code != 404 {
		t.Fatal("撤权后仍可访问历史差异")
	}
}

func TestWorkspaceToolChangesPreexisting(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "修改草稿", domain.Permanent)
	root := t.TempDir()
	name := filepath.Join(root, "draft.txt")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null"}, args...)...)
		got, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v %s %v", args, got, err)
		}
		return string(got)
	}
	git("init", "-q")
	if err := os.WriteFile(name, []byte("旧版本\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "draft.txt")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	const before = "用户先改\n"
	if err := os.WriteFile(name, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	task, grant := f.authorizeWrite(t, member, root)
	run, finish := startWorkspaceMCPWriteRun(t, f, task.ID)
	api := libraryAPI(t, f)
	write := func(id, prior, next string) {
		t.Helper()
		_, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolWriteWorkspaceFile, domain.ToolWriteWorkspaceFileInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: id}, WriteGrantID: grant.ID, Path: "draft.txt", ExpectedHash: key(prior).PayloadSHA256, Content: next})
		if err != nil {
			t.Fatal(err)
		}
	}
	const first = before + "成员添加\n"
	write("first", before, first)
	const between = first + "用户续改\n"
	if err := os.WriteFile(name, []byte(between), 0600); err != nil {
		t.Fatal(err)
	}
	const final = between + "成员再添加\n"
	write("second", between, final)
	finish()
	awaitWorkspaceMCPWriteState(t, f, run.identity.TurnID, domain.RunSucceeded)
	rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{})
	if err != nil || len(rows.Items) != 1 || len(rows.Items[0].Files) != 1 {
		t.Fatalf("未记录草稿变更 %+v %v", rows, err)
	}
	file := rows.Items[0].Files[0]
	patch, err := f.s.ChangeFile(f.ctx, f.scope.ProjectID, run.identity.TurnID, file.Key)
	if err != nil || !file.Interleaved || file.Preexisting == nil || !*file.Preexisting || file.Additions != 2 || file.Deletions != 0 ||
		!strings.Contains(patch.Patch, "+成员添加\n") || !strings.Contains(patch.Patch, "+成员再添加\n") || strings.Contains(patch.Patch, "+用户") {
		t.Fatalf("原有草稿或两次操作之间的改动被算入成员差异 %+v %q %v", file, patch.Patch, err)
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != final || !strings.Contains(git("diff", "--no-ext-diff", "--no-textconv", "--numstat"), "4\t1\tdraft.txt") {
		t.Fatalf("磁盘内容或 Git 总增删行不符 %q %v", data, err)
	}
	verifyChangesBrowser(t, f.s, "tool-changes")
}
