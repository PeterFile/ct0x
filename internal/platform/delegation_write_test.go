package platform_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func setupDelegationWriteFixture(t *testing.T, root string) (fixture, domain.Member, domain.Member, chan taskRun) {
	t.Helper()
	f := newFixture(t)
	owner := f.member(t, "主负责人", domain.Permanent)
	coord := f.member(t, "协调员", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Tier:                  domain.AuthorizedWrite,
		Enabled:               true,
		AllowPreparation:      true,
		AllowAutoText:         true,
		AllowWorkspaceChanges: true,
		DiscussionBudget:      4,
		MaxInviteHops:         2,
		MaxAdmissions:         4,
		MaxMembers:            10,
	}, key("delegation-write-policy-"+root)); err != nil {
		t.Fatal(err)
	}
	runs := make(chan taskRun, 16)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		id, err := nodeBehaviorRun(ctx, f.s, req, emit)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		r := taskRun{
			request:  req,
			identity: id,
			release:  make(chan struct{}),
			outcome:  make(chan domain.RunState, 1),
		}
		runs <- r
		state := domain.RunSucceeded
		select {
		case s := <-r.outcome:
			state = s
		case <-r.release:
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
		finished := time.Now().UTC()
		rec := domain.ExecutionReceipt{State: state, Process: process, AcceptedAt: &at}
		if state != domain.RunUnknown {
			rec.FinishedAt = &finished
			if state == domain.RunSucceeded {
				rec.Text = "完成"
			} else {
				rec.Reason = "失败"
			}
		}
		return rec, nil
	}
	return f, owner, coord, runs
}

func nextTaskRun(t *testing.T, runs <-chan taskRun) taskRun {
	t.Helper()
	select {
	case r := <-runs:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for task run")
		return taskRun{}
	}
}

func assertNoTaskRun(t *testing.T, runs <-chan taskRun, wait time.Duration) {
	t.Helper()
	select {
	case r := <-runs:
		close(r.release)
		t.Fatalf("unexpected run launched prematurely: member=%s reason=%s", r.identity.MemberID, r.identity.TurnID)
	case <-time.After(wait):
	}
}

func TestDelegatedDirectoryWriteWaitsForParentSettlementAndPreservesRootActiveAttempt(t *testing.T) {
	t.Run("blocked_while_running_and_resumes_after_parent_succeeded", func(t *testing.T) {
		root := t.TempDir()
		apiDir := filepath.Join(root, "services", "api")
		otherDir := filepath.Join(root, "services", "other")
		if err := os.MkdirAll(apiDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(otherDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(apiDir, "handler.go"), []byte("package api\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherDir, "keep.txt"), []byte("keep"), 0644); err != nil {
			t.Fatal(err)
		}

		f, owner, coordinator, runs := setupDelegationWriteFixture(t, root)
		child := f.member(t, "子目录写入员", domain.Permanent)
		task, grant := f.authorizeWrite(t, owner, root)
		setChatDefault(t, f, coordinator.ID, "assign coordinator after authorization")
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		ownerRun := nextTaskRun(t, runs)
		rootAttemptID := ownerRun.identity.AttemptID
		if rootAttemptID == "" {
			t.Fatal("root owner attempt ID was empty")
		}

		api := libraryAPI(t, f)
		del, err := policyMCP[domain.WorkDelegation](t, api, ownerRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "delegate-api-write"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: child.ID,
				Question:         "请修改 services/api 目录",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "services/api"},
			},
		})
		if err != nil {
			t.Fatalf("delegate_work directory_write failed: %v", err)
		}
		if del.DirectoryWrite == nil || del.DirectoryRead != nil || del.Notice != "已登记，等待当前写入结束" ||
			del.OwnerMemberID != owner.ID || del.DelegatorMemberID != owner.ID || del.Depth != 1 {
			t.Fatalf("unexpected write delegation metadata: %+v", del)
		}

		// Must not wake child while parent turn is still running.
		assertNoTaskRun(t, runs, 300*time.Millisecond)

		// Finish parent turn cleanly; child should wake immediately.
		close(ownerRun.release)
		awaitWorkspaceMCPWriteState(t, f, ownerRun.identity.TurnID, domain.RunSucceeded)

		childRun := nextTaskRun(t, runs)
		if childRun.identity.MemberID != child.ID || childRun.identity.AttemptID == "" || childRun.identity.AttemptID == rootAttemptID {
			t.Fatalf("unexpected child run identity: %+v (root attempt=%s)", childRun.identity, rootAttemptID)
		}

		// Task active_attempt_id must remain root attempt while child write runs.
		midTask, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || midTask.ActiveAttemptID != rootAttemptID {
			t.Fatalf("child write overwrote root ActiveAttemptID: got %s want %s (err=%v)", midTask.ActiveAttemptID, rootAttemptID, err)
		}

		// Verify child prompt exposes directory_write grant ID.
		_, body, _ := strings.Cut(childRun.request.Prompt, "\n")
		var packet struct {
			DirectoryWrite *struct {
				WriteGrantID domain.ID `json:"write_grant_id"`
				ReadGrantID  domain.ID `json:"read_grant_id"`
				Path         string    `json:"path"`
			} `json:"directory_write"`
			DirectoryRead json.RawMessage `json:"directory_read"`
		}
		if err := json.Unmarshal([]byte(body), &packet); err != nil {
			t.Fatalf("decode child prompt: %v", err)
		}
		if packet.DirectoryWrite == nil || packet.DirectoryWrite.WriteGrantID != del.ID ||
			packet.DirectoryWrite.ReadGrantID != del.ID || packet.DirectoryWrite.Path != "." || len(packet.DirectoryRead) != 0 {
			t.Fatalf("unexpected prompt directory payload: write=%+v read=%s", packet.DirectoryWrite, string(packet.DirectoryRead))
		}

		// Child cannot use root grant ID or escape subtree.
		if _, err := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
			ToolWrite:    domain.ToolWrite{IdempotencyKey: "use-root-grant"},
			WriteGrantID: grant.ID,
			Path:         "services/api/unauth.txt",
			Base64:       base64.StdEncoding.EncodeToString([]byte("nope")),
		}); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("child using root grant returned %v, want Forbidden", err)
		}
		escRes := libraryRequest(t, api, http.MethodPost, domain.MemberMCPPath, "", childRun.request.MCPToken, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{
				"name": domain.ToolEditWorkspaceFile,
				"arguments": domain.ToolEditWorkspaceFileInput{
					ToolWrite:    domain.ToolWrite{IdempotencyKey: "escape-parent"},
					WriteGrantID: del.ID,
					Path:         "../other/keep.txt",
					Base64:       base64.StdEncoding.EncodeToString([]byte("pwn")),
				},
			},
		})
		if !strings.Contains(escRes.Body.String(), `"code":-32602`) && !strings.Contains(escRes.Body.String(), `"isError":true`) {
			t.Fatalf("child escaping subtree was not rejected: %d %s", escRes.Code, escRes.Body.String())
		}

		// Child can edit, create, rename, and delete files strictly inside services/api.
		if res, err := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
			ToolWrite:    domain.ToolWrite{IdempotencyKey: "create-note"},
			WriteGrantID: del.ID,
			Path:         "note.txt",
			Base64:       base64.StdEncoding.EncodeToString([]byte("ok\n")),
		}); err != nil || res.OperationID == "" {
			t.Fatalf("child create file failed: %+v %v", res, err)
		}
		readRes, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolReadWorkspaceFile, domain.ToolReadWorkspaceFileInput{
			ReadGrantID: del.ID,
			Path:        "handler.go",
		})
		if err != nil {
			t.Fatalf("child read handler.go failed: %v", err)
		}
		if _, err := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
			ToolWrite:    domain.ToolWrite{IdempotencyKey: "patch-handler"},
			WriteGrantID: del.ID,
			Path:         "handler.go",
			Revision:     readRes.Revision,
			DeleteBytes:  int64(len("package api\n")),
			Base64:       base64.StdEncoding.EncodeToString([]byte("package api // updated\n")),
		}); err != nil {
			t.Fatalf("child patch handler.go failed: %v", err)
		}
		noteCreated, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolReadWorkspaceFile, domain.ToolReadWorkspaceFileInput{
			ReadGrantID: del.ID,
			Path:        "note.txt",
		})
		if err != nil {
			t.Fatalf("child read note.txt failed: %v", err)
		}
		if _, err := policyMCP[domain.ToolRenameWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolRenameWorkspaceFile, domain.ToolRenameWorkspaceFileInput{
			ToolWrite:    domain.ToolWrite{IdempotencyKey: "rename-note"},
			WriteGrantID: del.ID,
			Path:         "note.txt",
			Revision:     noteCreated.Revision,
			Destination:  "renamed.txt",
		}); err != nil {
			t.Fatalf("child rename failed: %v", err)
		}
		noteInfo, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolReadWorkspaceFile, domain.ToolReadWorkspaceFileInput{
			ReadGrantID: del.ID,
			Path:        "renamed.txt",
		})
		if err != nil {
			t.Fatalf("child read renamed.txt failed: %v", err)
		}
		if _, err := policyMCP[domain.ToolDeleteWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolDeleteWorkspaceFile, domain.ToolDeleteWorkspaceFileInput{
			ToolWrite:    domain.ToolWrite{IdempotencyKey: "delete-renamed"},
			WriteGrantID: del.ID,
			Path:         "renamed.txt",
			Revision:     noteInfo.Revision,
		}); err != nil {
			t.Fatalf("child delete failed: %v", err)
		}

		f.message(t, domain.MessageInput{Content: "先讨论测试范围", RecipientMemberIDs: []domain.ID{coordinator.ID}}, key("hold discussion"))
		discussion := nextTaskRun(t, runs)
		defer close(discussion.release)
		if discussion.identity.MemberID != coordinator.ID || discussion.identity.TaskID != "" {
			t.Fatal("协调员未在聊天泳道接话")
		}
		queued := f.message(t, domain.MessageInput{Content: "进度如何？", RecipientMemberIDs: []domain.ID{owner.ID}}, key("queue before followup")).Message
		waitFor(t, func() bool {
			page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: queued.ID})
			if err != nil {
				t.Fatal(err)
			}
			return len(page.Items) == 1 && page.Items[0].Route != nil && page.Items[0].Route.QueueState == "queued"
		})
		close(childRun.release)
		awaitWorkspaceMCPWriteState(t, f, childRun.identity.TurnID, domain.RunSucceeded)
		changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: childRun.identity.TurnID})
		if err != nil || len(changes.Items) != 1 || changes.Items[0].MemberID != child.ID || len(changes.Items[0].Files) != 1 || changes.Items[0].Files[0].Path != "handler.go" {
			t.Fatalf("受托变更没有限定到成员实际写入的文件 %+v %v", changes, err)
		}
		progress := nextTaskRun(t, runs)
		if progress.identity.MemberID != owner.ID || progress.identity.TaskID != "" {
			t.Fatal("已排队的进度查询未先接话")
		}

		if got, err := os.ReadFile(filepath.Join(apiDir, "handler.go")); err != nil || string(got) != "package api // updated\n" {
			t.Fatalf("updated handler.go = %q err=%v", string(got), err)
		}
		if _, err := os.Stat(filepath.Join(apiDir, "renamed.txt")); !os.IsNotExist(err) {
			t.Fatalf("deleted file still present: err=%v", err)
		}
		if keep, err := os.ReadFile(filepath.Join(otherDir, "keep.txt")); err != nil || string(keep) != "keep" {
			t.Fatalf("sibling keep.txt changed: %q %v", string(keep), err)
		}
		endTask, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || endTask.ActiveAttemptID != rootAttemptID {
			t.Fatalf("task.ActiveAttemptID after child completion = %s, want %s (err=%v)", endTask.ActiveAttemptID, rootAttemptID, err)
		}
		close(progress.release)
		followup := nextTaskRun(t, runs)
		defer close(followup.release)
		resumed, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || followup.identity.MemberID != owner.ID || followup.identity.TaskID != task.ID ||
			followup.identity.AttemptID == "" || followup.identity.AttemptID == rootAttemptID || resumed.ActiveAttemptID != followup.identity.AttemptID ||
			!strings.Contains(followup.request.Prompt, "缺少正式交回") {
			t.Fatalf("负责人续办未单独登记新尝试 %v", err)
		}
	})

	t.Run("parent_unknown_keeps_child_write_pending", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "services", "api"), 0755); err != nil {
			t.Fatal(err)
		}
		f, owner, coord, runs := setupDelegationWriteFixture(t, root)
		child := f.member(t, "冻结等待成员", domain.Permanent)
		task, grant := f.authorizeWrite(t, owner, root)
		setChatDefault(t, f, coord.ID, "assign coordinator after authorization")
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		ownerRun := nextTaskRun(t, runs)
		api := libraryAPI(t, f)
		if _, err := policyMCP[domain.WorkDelegation](t, api, ownerRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "delegate-unknown-parent"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: child.ID,
				Question:         "等待父轮结算",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "services/api"},
			},
		}); err != nil {
			t.Fatal(err)
		}
		ownerRun.outcome <- domain.RunUnknown
		awaitWorkspaceMCPWriteState(t, f, ownerRun.identity.TurnID, domain.RunUnknown)
		assertNoTaskRun(t, runs, 300*time.Millisecond)
	})

	t.Run("parent_failed_suppresses_child_write_wakeup", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "services", "api"), 0755); err != nil {
			t.Fatal(err)
		}
		f, owner, coord, runs := setupDelegationWriteFixture(t, root)
		child := f.member(t, "失败抑制成员", domain.Permanent)
		task, grant := f.authorizeWrite(t, owner, root)
		setChatDefault(t, f, coord.ID, "assign coordinator after authorization")
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		ownerRun := nextTaskRun(t, runs)
		api := libraryAPI(t, f)
		if _, err := policyMCP[domain.WorkDelegation](t, api, ownerRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "delegate-failed-parent"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: child.ID,
				Question:         "父失败后应抑制子写唤醒",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "services/api"},
			},
		}); err != nil {
			t.Fatal(err)
		}
		ownerRun.outcome <- domain.RunFailed
		awaitWorkspaceMCPWriteState(t, f, ownerRun.identity.TurnID, domain.RunFailed)
		waitFor(t, func() bool {
			var pending bool
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				queue, err := r.WakeupQueue(100, domain.Wakeup{})
				if err != nil {
					return err
				}
				for _, w := range queue {
					if w.TaskID == task.ID && w.MemberID == child.ID {
						pending = true
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			return !pending
		})
		assertNoTaskRun(t, runs, 250*time.Millisecond)
	})
}

func TestDelegatedDirectoryWriteUnknownAndCrashReconciliationAfterGrantRevocation(t *testing.T) {
	f := newFixture(t)
	receipts := &withheldWorkspaceReceiptStore{Store: f.db}
	config := f.serviceConfig
	config.DataDir = t.TempDir()
	service, err := platform.New(config, receipts, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service

	root := t.TempDir()
	apiDir := filepath.Join(root, "services", "api")
	if err := os.MkdirAll(apiDir, 0755); err != nil {
		t.Fatal(err)
	}
	before := []byte("original-payload")
	filename := filepath.Join(apiDir, "app.bin")
	if err := os.WriteFile(filename, before, 0600); err != nil {
		t.Fatal(err)
	}

	owner := f.member(t, "主负责人", domain.Permanent)
	child := f.member(t, "子恢复成员", domain.Permanent)
	coord := f.member(t, "协调员", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Tier:                  domain.AuthorizedWrite,
		Enabled:               true,
		AllowPreparation:      true,
		AllowAutoText:         true,
		AllowWorkspaceChanges: true,
		DiscussionBudget:      4,
		MaxInviteHops:         2,
		MaxAdmissions:         4,
		MaxMembers:            10,
	}, key("reconcile-policy")); err != nil {
		t.Fatal(err)
	}
	runs := make(chan taskRun, 8)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		id, err := nodeBehaviorRun(ctx, f.s, req, emit)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		r := taskRun{request: req, identity: id, release: make(chan struct{})}
		runs <- r
		select {
		case <-r.release:
		case <-ctx.Done():
		}
		finished := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &finished, Text: "完成"}, nil
	}

	task, grant := f.authorizeWrite(t, owner, root)
	setChatDefault(t, f, coord.ID, "assign coordinator after authorization")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	ownerRun := nextTaskRun(t, runs)
	api := libraryAPI(t, f)
	del, err := policyMCP[domain.WorkDelegation](t, api, ownerRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "del-reconcile"},
		TaskID:    task.ID,
		DelegationInput: domain.DelegationInput{
			DelegateMemberID: child.ID,
			Question:         "修改 app.bin",
			DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "services/api"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	close(ownerRun.release)
	awaitWorkspaceMCPWriteState(t, f, ownerRun.identity.TurnID, domain.RunSucceeded)

	childRun := nextTaskRun(t, runs)
	receipts.fail.Store(true)
	_, editErr := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, childRun.request.MCPToken, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
		ToolWrite:    domain.ToolWrite{IdempotencyKey: "child-write-lost"},
		WriteGrantID: del.ID,
		Path:         "app.bin",
		ExpectedHash: key(string(before)).PayloadSHA256,
		DeleteBytes:  int64(len("original")),
		Base64:       base64.StdEncoding.EncodeToString([]byte("mutated!")),
	})
	if !errors.Is(editErr, domain.Unavailable) {
		t.Fatalf("expected Unavailable on withheld receipt commit, got %v", editErr)
	}
	close(childRun.release)
	awaitWorkspaceMCPWriteState(t, f, childRun.identity.TurnID, domain.RunUnknown)

	if claims := nodeBehaviorClaims(t, f, childRun.identity.TurnID); len(claims) == 0 {
		t.Fatal("child claim released before reconciliation")
	}

	// Revoke root owner workspace grant before reconciling child attempt.
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke-root-before-reconcile")); err != nil {
		t.Fatal(err)
	}

	f.p.inspect.Store(domain.ProcessAbsent)
	request := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	_, recErr := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, childRun.identity.AttemptID, request, key("reconcile-inspect"))
	var problem domain.Problem
	if !errors.As(recErr, &problem) || problem.Code != domain.PreconditionRequired || len(problem.Writes) != 1 {
		t.Fatalf("expected PreconditionRequired with 1 pending child write, got %+v err=%v", problem, recErr)
	}
	proof := problem.Writes[0]
	if claims := nodeBehaviorClaims(t, f, childRun.identity.TurnID); len(claims) == 0 {
		t.Fatal("child claim released before confirmation")
	}

	request.Mode = domain.ReconcileConfirmedWrite
	request.Confirmations = []domain.ReconcileHash{{
		OperationID:    proof.OperationID,
		PreimageExists: true,
		PreimageHash:   proof.PreimageHash,
		ObservedExists: true,
		ObservedHash:   proof.ObservedHash,
	}}
	res, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, childRun.identity.AttemptID, request, key("reconcile-confirm"))
	if err != nil || res.AuditID == "" {
		t.Fatalf("confirmed child reconciliation failed: %+v %v", res, err)
	}
	if claims := nodeBehaviorClaims(t, f, childRun.identity.TurnID); len(claims) != 0 {
		t.Fatalf("child claim retained after terminal reconciliation: %+v", claims)
	}
}

func TestDelegatedDirectoryWriteOverlapSerializesAndDisjointSiblingsRunConcurrently(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"svc-a/sub", "svc-b"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	f, owner, coord, runs := setupDelegationWriteFixture(t, root)
	wA := f.member(t, "成员A", domain.Permanent)
	wB := f.member(t, "成员B", domain.Permanent)
	wSub := f.member(t, "成员Sub", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, root)
	setChatDefault(t, f, coord.ID, "assign coordinator after authorization")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	ownerRun := nextTaskRun(t, runs)
	api := libraryAPI(t, f)

	delegations := make(map[domain.ID]domain.ID, 3)
	for _, spec := range []struct {
		key    string
		member domain.ID
		path   string
	}{
		{"del-a", wA.ID, "svc-a"},
		{"del-b", wB.ID, "svc-b"},
		{"del-sub", wSub.ID, "svc-a/sub"},
	} {
		del, err := policyMCP[domain.WorkDelegation](t, api, ownerRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: spec.key},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: spec.member,
				Question:         "修改 " + spec.path,
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: spec.path},
			},
		})
		if err != nil {
			t.Fatalf("delegate %s failed: %v", spec.key, err)
		}
		delegations[spec.member] = del.ID
	}
	close(ownerRun.release)
	awaitWorkspaceMCPWriteState(t, f, ownerRun.identity.TurnID, domain.RunSucceeded)

	// Disjoint siblings run concurrently, while overlapping svc-a and svc-a/sub never run simultaneously.
	active := make(map[domain.ID]taskRun)
	var firstOverlap domain.ID
	for len(active) < 2 {
		r := nextTaskRun(t, runs)
		if r.identity.MemberID == wA.ID || r.identity.MemberID == wSub.ID {
			if firstOverlap != "" {
				close(r.release)
				t.Fatalf("overlapping %s ran concurrently with %s!", r.identity.MemberID, firstOverlap)
			}
			firstOverlap = r.identity.MemberID
		}
		active[r.identity.MemberID] = r
	}
	if active[wB.ID].identity.TurnID == "" || firstOverlap == "" {
		t.Fatalf("disjoint sibling wB did not run concurrently with %v: %+v", firstOverlap, active)
	}
	assertNoTaskRun(t, runs, 300*time.Millisecond)

	// Finish first overlapping worker -> second overlapping worker unlocks immediately while wB stays active.
	secondOverlap := wSub.ID
	if firstOverlap == wSub.ID {
		secondOverlap = wA.ID
	}
	close(active[firstOverlap].release)
	awaitWorkspaceMCPWriteState(t, f, active[firstOverlap].identity.TurnID, domain.RunSucceeded)
	secondRun := nextTaskRun(t, runs)
	if secondRun.identity.MemberID != secondOverlap {
		t.Fatalf("expected %s after %s released, got member %s", secondOverlap, firstOverlap, secondRun.identity.MemberID)
	}

	// Second overlapping worker reports back before closing its turn -> root owner follow-up cannot overlap active child writes!
	if _, err := policyMCP[domain.WorkReport](t, api, secondRun.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "overlap-report"},
		TaskID:        task.ID,
		DelegationID:  delegations[secondOverlap],
		HandbackInput: domain.HandbackInput{Report: "重叠测试写入完成"},
	}); err != nil {
		t.Fatalf("%s handback failed: %v", secondOverlap, err)
	}
	assertNoTaskRun(t, runs, 300*time.Millisecond)

	close(secondRun.release)
	awaitWorkspaceMCPWriteState(t, f, secondRun.identity.TurnID, domain.RunSucceeded)
	// Root write claim requires wB (svc-b) to finish too.
	assertNoTaskRun(t, runs, 300*time.Millisecond)

	close(active[wB.ID].release)
	awaitWorkspaceMCPWriteState(t, f, active[wB.ID].identity.TurnID, domain.RunSucceeded)

	ownerFollowup := nextTaskRun(t, runs)
	if ownerFollowup.identity.MemberID != owner.ID {
		t.Fatalf("expected root owner wakeup after child writes released, got %s", ownerFollowup.identity.MemberID)
	}
	close(ownerFollowup.release)
}

func TestBoundedRedelegationDirectHandbackDepthBudgetCycleAndZeroEscalation(t *testing.T) {
	t.Run("zero_escalation_from_readonly_delegation", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "services", "api"), 0755); err != nil {
			t.Fatal(err)
		}
		f, owner, coord, runs := setupDelegationWriteFixture(t, root)
		ro := f.member(t, "只读协作者", domain.Permanent)
		target := f.member(t, "提权目标", domain.Permanent)
		task, grant := f.authorizeWrite(t, owner, root)
		setChatDefault(t, f, coord.ID, "assign coordinator after authorization")
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		ownerRun := nextTaskRun(t, runs)
		api := libraryAPI(t, f)
		dRead, err := policyMCP[domain.WorkDelegation](t, api, ownerRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "ro-del"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: ro.ID,
				Question:         "只读查看 services",
				DirectoryRead:    &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "services"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		roRun := nextTaskRun(t, runs)
		if _, err := policyMCP[domain.WorkDelegation](t, api, roRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "escalate-write"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: target.ID,
				Question:         "尝试越权写入",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: dRead.ID, Path: "api"},
			},
		}); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("read-only delegate escalating to directory_write got %v, want Forbidden", err)
		}
		close(roRun.release)
		close(ownerRun.release)
	})

	t.Run("depth2_direct_handback_cycle_budget_and_containment", func(t *testing.T) {
		root := t.TempDir()
		for _, dir := range []string{"services/api", "services/other"} {
			if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "services", "api", "v1.txt"), []byte("v1"), 0644); err != nil {
			t.Fatal(err)
		}
		f, owner, coord, runs := setupDelegationWriteFixture(t, root)
		b := f.member(t, "一级协作者B", domain.Permanent)
		c := f.member(t, "二级协作者C", domain.Permanent)
		d4 := f.member(t, "三级协作者D", domain.Permanent)
		extra1 := f.member(t, "预算占用者1", domain.Permanent)
		extra2 := f.member(t, "预算占用者2", domain.Permanent)
		task, grant := f.authorizeWrite(t, owner, root)
		setChatDefault(t, f, coord.ID, "assign coordinator after authorization")
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		ownerRun1 := nextTaskRun(t, runs)
		api := libraryAPI(t, f)

		// Depth 1: owner -> B on "services".
		d1, err := policyMCP[domain.WorkDelegation](t, api, ownerRun1.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "d1-services"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: b.ID,
				Question:         "负责 services 目录",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "services"},
			},
		})
		if err != nil {
			t.Fatalf("d1 delegate failed: %v", err)
		}
		close(ownerRun1.release)
		awaitWorkspaceMCPWriteState(t, f, ownerRun1.identity.TurnID, domain.RunSucceeded)

		bRun1 := nextTaskRun(t, runs)
		if bRun1.identity.MemberID != b.ID {
			t.Fatalf("expected B on d1, got %s", bRun1.identity.MemberID)
		}

		// Cycle check: B -> owner must fail.
		if _, err := policyMCP[domain.WorkDelegation](t, api, bRun1.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "cycle-owner"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: owner.ID,
				Question:         "循环给负责人",
			},
		}); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("cycle B->owner returned %v, want Forbidden", err)
		}

		// Widen path check: B trying to widen outside services fails.
		if _, err := policyMCP[domain.WorkDelegation](t, api, bRun1.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "widen-path"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: c.ID,
				Question:         "越界目录",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: d1.ID, Path: "../outside"},
			},
		}); !errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.Invalid) && !errors.Is(err, domain.Forbidden) {
			t.Fatalf("widen path returned %v, want rejection", err)
		}

		// Depth 2: B -> C on "api" (stored relative path "services/api").
		d2, err := policyMCP[domain.WorkDelegation](t, api, bRun1.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "d2-api"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: c.ID,
				Question:         "在 services/api 下更新 v1.txt",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: d1.ID, Path: "api"},
			},
		})
		if err != nil {
			t.Fatalf("d2 re-delegate failed: %v", err)
		}
		if d2.ParentDelegationID != d1.ID || d2.DelegatorMemberID != b.ID || d2.OwnerMemberID != owner.ID || d2.Depth != 2 {
			t.Fatalf("unexpected d2 lineage metadata: %+v", d2)
		}
		assertNoTaskRun(t, runs, 250*time.Millisecond)
		close(bRun1.release)
		awaitWorkspaceMCPWriteState(t, f, bRun1.identity.TurnID, domain.RunSucceeded)

		cRun := nextTaskRun(t, runs)
		if cRun.identity.MemberID != c.ID {
			t.Fatalf("expected C on d2, got %s", cRun.identity.MemberID)
		}

		// Depth > 2 limit check: C -> d4 rejected (MaxInviteHops == 2 -> max depth 2).
		if _, err := policyMCP[domain.WorkDelegation](t, api, cRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "depth-exceed"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: d4.ID,
				Question:         "深度超限",
				DirectoryWrite:   &domain.DelegationDirectoryInput{GrantID: d2.ID, Path: "."},
			},
		}); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("depth 3 delegation returned %v, want Forbidden", err)
		}

		// Cycle check: C -> B rejected.
		if _, err := policyMCP[domain.WorkDelegation](t, api, cRun.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "cycle-b"},
			TaskID:    task.ID,
			DelegationInput: domain.DelegationInput{
				DelegateMemberID: b.ID,
				Question:         "回指直接委派人",
			},
		}); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("cycle C->B returned %v, want Forbidden", err)
		}

		// C edits services/api/v1.txt, publishes artifact, and hands back directly to B!
		readV1, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, cRun.request.MCPToken, domain.ToolReadWorkspaceFile, domain.ToolReadWorkspaceFileInput{
			ReadGrantID: d2.ID,
			Path:        "v1.txt",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, cRun.request.MCPToken, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
			ToolWrite:    domain.ToolWrite{IdempotencyKey: "c-edit-v1"},
			WriteGrantID: d2.ID,
			Path:         "v1.txt",
			Revision:     readV1.Revision,
			DeleteBytes:  2,
			Base64:       base64.StdEncoding.EncodeToString([]byte("v2")),
		}); err != nil {
			t.Fatalf("C edit v1.txt failed: %v", err)
		}
		artBody := "API 更新说明"
		artC, err := policyMCP[domain.ArtifactVersion](t, api, cRun.request.MCPToken, domain.ToolPublishArtifact, domain.ToolPublishInput{
			ToolWrite:    domain.ToolWrite{IdempotencyKey: "c-publish"},
			PublishInput: domain.PublishInput{Name: "api-report", Content: &artBody, SourceTaskID: task.ID},
		})
		if err != nil {
			t.Fatalf("C publish artifact failed: %v", err)
		}
		artRef := domain.ArtifactRef{ArtifactID: artC.ArtifactID, VersionID: artC.ID}
		if _, err := policyMCP[domain.WorkReport](t, api, cRun.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
			ToolWrite:     domain.ToolWrite{IdempotencyKey: "c-handback"},
			TaskID:        task.ID,
			DelegationID:  d2.ID,
			HandbackInput: domain.HandbackInput{Report: "v1 已更新为 v2", Artifacts: []domain.ArtifactRef{artRef}},
		}); err != nil {
			t.Fatalf("C handback failed: %v", err)
		}
		close(cRun.release)
		awaitWorkspaceMCPWriteState(t, f, cRun.identity.TurnID, domain.RunSucceeded)

		// Direct delegator B must wake with delegation_report:<d1.ID>, NOT root owner!
		bRun2 := nextTaskRun(t, runs)
		if bRun2.identity.MemberID != b.ID {
			t.Fatalf("C handback woke %s instead of direct delegator B (%s)", bRun2.identity.MemberID, b.ID)
		}
		_, bBody, _ := strings.Cut(bRun2.request.Prompt, "\n")
		var reportPacket struct {
			ChildReports []struct {
				DelegationID domain.ID            `json:"delegation_id"`
				MemberID     domain.ID            `json:"member_id"`
				Report       string               `json:"report"`
				Artifacts    []domain.ArtifactRef `json:"artifacts"`
			} `json:"child_reports"`
		}
		if err := json.Unmarshal([]byte(bBody), &reportPacket); err != nil {
			t.Fatalf("decode B followup prompt: %v", err)
		}
		if len(reportPacket.ChildReports) != 1 || reportPacket.ChildReports[0].DelegationID != d2.ID ||
			reportPacket.ChildReports[0].MemberID != c.ID || reportPacket.ChildReports[0].Report != "v1 已更新为 v2" {
			t.Fatalf("B wakeup missing child_reports: %+v", reportPacket.ChildReports)
		}

		// B can read C's handed-back artifact.
		if _, err := policyMCP[domain.ToolReadArtifactResult](t, api, bRun2.request.MCPToken, domain.ToolReadArtifact, domain.ToolReadArtifactInput{
			ArtifactRef: artRef,
		}); err != nil {
			t.Fatalf("B reading child artifact failed: %v", err)
		}

		// Whole-tree budget limit: already have 2 delegations (d1, d2), max is 4 -> 3rd & 4th succeed, 5th hits Conflict!
		if item, err := policyMCP[domain.WorkDelegation](t, api, bRun2.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite:       domain.ToolWrite{IdempotencyKey: "d3-budget"},
			TaskID:          task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: d4.ID, Question: "预算 3"},
		}); err != nil || item.ID == "" {
			t.Fatalf("3rd delegation failed: %+v, %v", item, err)
		}
		if item, err := policyMCP[domain.WorkDelegation](t, api, bRun2.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite:       domain.ToolWrite{IdempotencyKey: "d4-budget"},
			TaskID:          task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: extra1.ID, Question: "预算 4"},
		}); err != nil || item.ID == "" {
			t.Fatalf("4th delegation failed: %+v, %v", item, err)
		}
		if _, err := policyMCP[domain.WorkDelegation](t, api, bRun2.request.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
			ToolWrite:       domain.ToolWrite{IdempotencyKey: "d5-over-budget"},
			TaskID:          task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: extra2.ID, Question: "超出预算"},
		}); !errors.Is(err, domain.Conflict) {
			t.Fatalf("5th delegation exceeding tree budget returned %v, want Conflict", err)
		}

		// B forwards artifact in its handback to root owner A.
		if _, err := policyMCP[domain.WorkReport](t, api, bRun2.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
			ToolWrite:     domain.ToolWrite{IdempotencyKey: "b-handback"},
			TaskID:        task.ID,
			DelegationID:  d1.ID,
			HandbackInput: domain.HandbackInput{Report: "services 与 api 全部完成", Artifacts: []domain.ArtifactRef{artRef}},
		}); err != nil {
			t.Fatalf("B handback failed: %v", err)
		}
		close(bRun2.release)
		awaitWorkspaceMCPWriteState(t, f, bRun2.identity.TurnID, domain.RunSucceeded)

		// Drain d3/d4 runs or verify owner wakes up directly from B's handback.
		var sawOwner bool
		var lock sync.Mutex
		var cleanup []taskRun
		for !sawOwner {
			r := nextTaskRun(t, runs)
			lock.Lock()
			cleanup = append(cleanup, r)
			lock.Unlock()
			if r.identity.MemberID == owner.ID {
				sawOwner = true
			} else {
				close(r.release)
			}
		}
		for _, r := range cleanup {
			if r.identity.MemberID == owner.ID {
				close(r.release)
			}
		}
	})
}
