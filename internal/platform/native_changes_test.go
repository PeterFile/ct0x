package platform_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestNativeDirectoryChanges(t *testing.T) {
	for _, mode := range []string{"completed", "mixed", "no-change", "failed", "undrained", "lease-mismatch", "revoked", "corrupt-baseline"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			write := func(name, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const original = "用户已有草稿\n旧行\n尾行\n"
			const final = "用户已有草稿\n改写\n补充\n尾行\n"
			write("note.txt", original)
			write("private.txt", "unrelated-private-content")
			write("remove.txt", "removed\n")
			write("before.txt", "moved\n")
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			worker := f.member(t, "执行成员", domain.Permanent)
			f.executor = &projectProbeProvider{testProvider: f.p, stopped: make(chan string, 1)}
			reopenFixture(t, &f)
			task, grant := f.authorizeWrite(t, worker, root)
			author := make(chan taskRun, 1)
			finish := make(chan struct{})
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				receipt := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}
				if req.NativeScope == nil || len(req.NativeScope.Roots) != 1 || !req.NativeScope.Roots[0].Writable || req.CWD != grant.ResolvedRoot {
					return receipt, errors.New("没有获得原目录写权限")
				}
				if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
					return receipt, err
				}
				lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
					PID: process.PID + 1, BootID: process.BootID, StartedAt: "native", PIDNamespace: "123", NetworkNamespace: "456", LandlockABI: 8}}
				if err := emit(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
					return receipt, err
				}
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{NativeSessionID: "changes", AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return receipt, err
				}
				author <- taskRun{identity: id, request: req}
				select {
				case <-finish:
				case <-ctx.Done():
					return receipt, ctx.Err()
				}
				if mode == "lease-mismatch" {
					lease.Worker.PID++
				}
				receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease, Drained: mode != "undrained"}
				done := time.Now().UTC()
				receipt.State, receipt.AcceptedAt, receipt.FinishedAt, receipt.NativeSessionID, receipt.Text = domain.RunSucceeded, &at, &done, "changes", "已更新"
				if mode == "failed" {
					receipt.State = domain.RunFailed
				}
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			var actor domain.ExecutionIdentity
			var token string
			select {
			case run := <-author:
				actor, token = run.identity, run.request.MCPToken
			case <-time.After(10 * time.Second):
				t.Fatal("原生执行未启动")
			}
			api := libraryAPI(t, f)
			path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/changes"
			read := func(filter string) []domain.RunChanges {
				t.Helper()
				return libraryResponse[domain.Page[domain.RunChanges]](t, libraryRequest(t, api, "GET", path+filter, "", "", nil), 200).Items
			}
			if mode != "no-change" {
				if mode == "mixed" {
					got, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, token, domain.ToolWriteWorkspaceFile, domain.ToolWriteWorkspaceFileInput{
						ToolWrite: domain.ToolWrite{IdempotencyKey: "mixed"}, WriteGrantID: grant.ID, Path: "note.txt", ExpectedHash: key(original).PayloadSHA256, Content: final})
					if err != nil || got.OperationID == "" {
						t.Fatalf("原生轮次的工具写入失败 %v", err)
					}
					write("note.txt", final+"其他进程写入\n")
				} else {
					write("note.txt", final)
				}
				write("added.txt", "新建\n")
				write("binary", "\x00\x01")
				if err := os.Rename(filepath.Join(root, "before.txt"), filepath.Join(root, "新名字.txt")); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(root, "remove.txt")); err != nil {
					t.Fatal(err)
				}
			}
			if len(read("")) != 0 {
				t.Fatal("执行未结束时不能发布变更")
			}
			if mode == "revoked" {
				if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke before exit")); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "corrupt-baseline" {
				files, err := os.ReadDir(filepath.Join(f.serviceConfig.DataDir, "native-inventories"))
				if err != nil || len(files) != 1 {
					t.Fatal("没有找到写入前证据")
				}
				if err := os.WriteFile(filepath.Join(f.serviceConfig.DataDir, "native-inventories", files[0].Name()), []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			close(finish)
			var state domain.RunState
			for deadline := time.Now().Add(15 * time.Second); ; {
				run, err := f.s.AgentRun(f.ctx, actor.TurnID)
				state = run.State
				if err == nil && (state == domain.RunSucceeded || state == domain.RunFailed || state == domain.RunUnknown || state == domain.RunAborted) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("终态未到达 %s %v", state, err)
				}
				time.Sleep(25 * time.Millisecond)
			}
			if mode == "lease-mismatch" || mode == "undrained" {
				if state != domain.RunUnknown {
					t.Fatalf("缺可靠退出回执时不得结束，实际 %s", state)
				}
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					claims, err := r.Claims(actor.TurnID)
					if len(claims) == 0 {
						t.Fatal("未知终态丢失目录锁")
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "completed" && mode != "mixed" && mode != "failed" {
				if len(read("")) != 0 {
					t.Fatal("没有可信差异或已撤权时泄漏了变更")
				}
				return
			}
			rows := read("?task_id=" + string(task.ID))
			if len(rows) != 1 || rows[0].RunID != actor.TurnID || rows[0].MemberID != worker.ID ||
				rows[0].Source != "native" || rows[0].Attribution != "observed" || rows[0].RunState != state || rows[0].WorktreeState != "" || len(rows[0].Files) != 5 {
				t.Fatalf("原目录变更记录错误 %+v", rows)
			}
			if mode == "completed" && (rows[0].ReplyMessageID == "" || len(read("?message_ids="+string(rows[0].ReplyMessageID))) != 1) {
				t.Fatal("未关联原回复")
			}
			files := map[string]domain.FileChange{}
			for _, file := range rows[0].Files {
				files[file.Path] = file
			}
			note := files["note.txt"]
			if mode == "mixed" && (note.Attribution != "confirmed" || files["added.txt"].Attribution == "confirmed") {
				t.Fatalf("未区分工具写入和观察到的变化 %+v", files)
			}
			if note.Type != "modify" || note.Additions != 2 || note.Deletions != 1 || files["added.txt"].Additions != 1 ||
				files["新名字.txt"].Type != "rename" || files["新名字.txt"].OldPath != "before.txt" || !files["binary"].Binary || files["remove.txt"].Deletions != 1 {
				t.Fatalf("原目录变更不符 %+v", files)
			}
			if mode == "failed" {
				return
			}
			write("note.txt", "执行后另行修改")
			reopenFixture(t, &f)
			api = libraryAPI(t, f)
			fileURL := path + "/" + string(actor.TurnID) + "/file?key=" + note.Key
			patch := libraryResponse[domain.WorktreeDiffPage](t, libraryRequest(t, api, "GET", fileURL, "", "", nil), 200)
			if patch.Partial || !strings.Contains(patch.Patch, "-旧行\n+改写\n+补充\n") || strings.Contains(patch.Patch, "+用户已有草稿") || strings.Contains(patch.Patch, "执行后另行修改") || strings.Contains(patch.Patch, "其他进程写入") {
				t.Fatalf("未保留执行结束时相对草稿的差异 %q", patch.Patch)
			}
			replay := t.TempDir()
			if err := os.WriteFile(filepath.Join(replay, "note.txt"), []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("git", "apply", "--no-index", "-")
			cmd.Dir, cmd.Stdin = replay, strings.NewReader(patch.Patch)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("Git 无法重放差异 %v %s", err, out)
			}
			if data, err := os.ReadFile(filepath.Join(replay, "note.txt")); err != nil || string(data) != final {
				t.Fatalf("重放内容不符 %q %v", data, err)
			}
			if mode == "mixed" {
				verifyChangesBrowser(t, f.s, "mixed-changes")
			} else {
				verifyChangesBrowser(t, f.s, "native-changes")
			}
			if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("withdraw history")); err != nil {
				t.Fatal(err)
			}
			if len(read("")) != 0 || libraryRequest(t, api, "GET", fileURL, "", "", nil).Code != 404 {
				t.Fatal("原授权撤销后仍能读取变更")
			}
		})
	}
}
