package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type rpcErrorReply struct {
	Result struct {
		Content []struct{ Text string } `json:"content"`
		IsError bool                    `json:"isError"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func callMCPRaw(t *testing.T, f collaborationFixture, run taskRun, name string, args any) rpcErrorReply {
	t.Helper()
	w := f.tool(run, domain.MemberMCPPath, name, delegationBody(t, args))
	return response[rpcErrorReply](t, w, http.StatusOK)
}

func extractTaskArtifactsFromPrompt(t *testing.T, prompt string) (readDir, writeDir string, files []map[string]any) {
	t.Helper()
	body := prompt
	if !strings.HasPrefix(strings.TrimSpace(prompt), "{") {
		_, rest, ok := strings.Cut(prompt, "\n")
		if !ok {
			t.Fatalf("unexpected task-local prompt format: %q", prompt)
		}
		body = rest
	}
	var packet map[string]any
	if err := json.Unmarshal([]byte(body), &packet); err != nil {
		t.Fatalf("unmarshal prompt JSON: %v\n%s", err, body)
	}
	raw, ok := packet["task_artifacts"].(map[string]any)
	if !ok {
		t.Fatalf("prompt missing task_artifacts object: %s", body)
	}
	readDir, _ = raw["read_dir"].(string)
	writeDir, _ = raw["write_dir"].(string)
	if list, ok := raw["files"].([]any); ok {
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				files = append(files, m)
			}
		}
	}
	return readDir, writeDir, files
}

func TestHandbackWorkUTF8ByteBoundaryAndSelfCorrection(t *testing.T) {
	f := collaborationSetup(t, false)
	childB := f.member(t, "协作成员二", domain.Permanent)
	owner := f.next(t)
	defer close(owner.release)

	d1 := response[domain.WorkDelegation](t, f.request(http.MethodPost, f.path()+"/delegations",
		delegationBody(t, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "边界 8191"}), "d1", ""), http.StatusCreated)
	child1 := f.next(t)
	r8191 := strings.Repeat("a", 8191)
	got1 := toolResponse[domain.WorkReport](t, f.tool(child1, domain.MemberMCPPath, "handback_work", delegationBody(t, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "ok-8191"},
		TaskID:        f.task.ID,
		DelegationID:  d1.ID,
		HandbackInput: domain.HandbackInput{Report: r8191},
	})))
	if len(got1.Report) != 8191 {
		t.Fatalf("8191-byte report length = %d", len(got1.Report))
	}
	close(child1.release)
	f.waitForSettled(t, child1.identity.TurnID)

	d2 := response[domain.WorkDelegation](t, f.request(http.MethodPost, f.path()+"/delegations",
		delegationBody(t, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "边界 8192"}), "d2", ""), http.StatusCreated)
	child2 := f.next(t)
	r8192 := strings.Repeat("b", 8192)
	got2 := toolResponse[domain.WorkReport](t, f.tool(child2, domain.MemberMCPPath, "handback_work", delegationBody(t, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "ok-8192"},
		TaskID:        f.task.ID,
		DelegationID:  d2.ID,
		HandbackInput: domain.HandbackInput{Report: r8192},
	})))
	if len(got2.Report) != 8192 {
		t.Fatalf("8192-byte report length = %d", len(got2.Report))
	}
	close(child2.release)
	f.waitForSettled(t, child2.identity.TurnID)

	d3 := response[domain.WorkDelegation](t, f.request(http.MethodPost, f.path()+"/delegations",
		delegationBody(t, domain.DelegationInput{DelegateMemberID: childB.ID, Question: "超限与自纠"}), "d3", ""), http.StatusCreated)
	child3 := f.next(t)
	defer close(child3.release)

	checkInvalid := func(run taskRun, args any, wants ...string) string {
		t.Helper()
		rpc := callMCPRaw(t, f, run, "handback_work", args)
		if rpc.Error == nil || rpc.Error.Code != -32602 {
			t.Fatalf("expected JSON-RPC -32602, got %+v", rpc)
		}
		if rpc.Error.Message == "请求参数有误" || rpc.Error.Message == "工具参数无效" {
			t.Fatalf("got generic error %q", rpc.Error.Message)
		}
		for _, want := range wants {
			if !strings.Contains(rpc.Error.Message, want) {
				t.Errorf("error %q missing %q", rpc.Error.Message, want)
			}
		}
		return rpc.Error.Message
	}

	checkInvalid(child3, map[string]any{
		"idempotency_key": "empty-report",
		"task_id":         f.task.ID,
		"delegation_id":   d3.ID,
		"report":          "   ",
	}, "report")

	checkInvalid(child3, map[string]any{
		"idempotency_key": "delegate-outcome",
		"task_id":         f.task.ID,
		"delegation_id":   d3.ID,
		"outcome":         "completed",
		"report":          "已完成",
	}, "outcome")

	checkInvalid(child3, map[string]any{
		"idempotency_key": "removed-artifacts",
		"task_id":         f.task.ID,
		"delegation_id":   d3.ID,
		"report":          "已完成",
		"artifacts":       []any{},
	}, "artifacts")

	r8193 := strings.Repeat("c", 8193)
	checkInvalid(child3, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "over-8193"},
		TaskID:        f.task.ID,
		DelegationID:  d3.ID,
		HandbackInput: domain.HandbackInput{Report: r8193},
	}, "report", "8193", "8192", "write_dir")

	multibyte := strings.Repeat("测", 2730) + "😀"
	if len(multibyte) != 8194 || utf8.RuneCountInString(multibyte) != 2731 {
		t.Fatalf("unexpected multibyte fixture len=%d runes=%d", len(multibyte), utf8.RuneCountInString(multibyte))
	}
	checkInvalid(child3, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "over-multibyte"},
		TaskID:        f.task.ID,
		DelegationID:  d3.ID,
		HandbackInput: domain.HandbackInput{Report: multibyte},
	}, "report", "8194", "2731", "8192", "write_dir")

	r25Report := strings.Repeat("架构评审与接口核对结论。", 500)
	if len(r25Report) != 18000 || utf8.RuneCountInString(r25Report) != 6000 {
		t.Fatalf("unexpected R25 fixture len=%d runes=%d", len(r25Report), utf8.RuneCountInString(r25Report))
	}
	checkInvalid(child3, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "over-r25"},
		TaskID:        f.task.ID,
		DelegationID:  d3.ID,
		HandbackInput: domain.HandbackInput{Report: r25Report},
	}, "report", "18000", "6000", "8192", "write_dir")

	readDir, writeDir, _ := extractTaskArtifactsFromPrompt(t, child3.request.Prompt)
	if readDir == "" || writeDir == "" {
		t.Fatalf("delegate prompt missing artifact dirs: read=%q write=%q", readDir, writeDir)
	}
	artifactPath := filepath.Join(writeDir, "r25-full-report.md")
	if err := os.WriteFile(artifactPath, []byte(r25Report), 0o600); err != nil {
		t.Fatalf("write artifact file into write_dir: %v", err)
	}
	relPath := "delegation-" + string(d3.ID) + "/r25-full-report.md"
	retryPayload, err := policyMCP[map[string]any](t, f.server, child3.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "retry-r25-concise"},
		TaskID:        f.task.ID,
		DelegationID:  d3.ID,
		HandbackInput: domain.HandbackInput{Report: "已完成 R25 全量核对，详见产物 " + relPath},
	})
	if err != nil {
		t.Fatalf("single-retry self-correction failed: %v", err)
	}
	rawArtifacts, ok := retryPayload["artifacts"].([]any)
	if !ok || len(rawArtifacts) != 1 {
		t.Fatalf("WorkReport missing discovered artifacts: %+v", retryPayload)
	}
	firstFile, _ := rawArtifacts[0].(map[string]any)
	if firstFile["path"] != relPath || int(firstFile["size_bytes"].(float64)) != len(r25Report) {
		t.Fatalf("unexpected artifact metadata: %+v", firstFile)
	}
	readBack, err := os.ReadFile(filepath.Join(readDir, relPath))
	if err != nil || string(readBack) != r25Report {
		t.Fatalf("artifact not readable via read_dir: %v", err)
	}
}

func TestNativeTaskArtifactSpaceIsolationAndPersistence(t *testing.T) {
	f := collaborationSetup(t, true)
	proj, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	projectRoot := proj.RootPath
	peer := f.member(t, "协作成员二", domain.Permanent)
	owner := f.next(t)

	ownerReadDir, ownerWriteDir, _ := extractTaskArtifactsFromPrompt(t, owner.request.Prompt)
	wantReadDir := filepath.Join(f.serviceConfig.DataDir, "task-artifacts", string(f.scope.ProjectID), string(f.task.ID))
	if ownerReadDir != wantReadDir || ownerWriteDir != filepath.Join(wantReadDir, "owner-"+string(owner.identity.AssignmentID)) {
		t.Fatalf("owner artifact space = (read=%q, write=%q), want (%q, %q)", ownerReadDir, ownerWriteDir, wantReadDir, filepath.Join(wantReadDir, "owner-"+string(owner.identity.AssignmentID)))
	}
	if owner.request.TaskArtifacts == nil || owner.request.TaskArtifacts.ReadDir != wantReadDir || owner.request.TaskArtifacts.WriteDir != ownerWriteDir {
		t.Fatalf("owner RunRequest.TaskArtifacts = %+v", owner.request.TaskArtifacts)
	}
	if strings.HasPrefix(ownerReadDir, projectRoot) || (owner.request.CWD != "" && strings.HasPrefix(ownerReadDir, owner.request.CWD)) {
		t.Fatalf("artifact dir %q must live under DataDir, never inside project repo %q or CWD %q", ownerReadDir, projectRoot, owner.request.CWD)
	}

	d1 := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", delegationBody(t, domain.ToolDelegateInput{
		ToolWrite:       domain.ToolWrite{IdempotencyKey: "del-1"},
		TaskID:          f.task.ID,
		DelegationInput: domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "分析模块 A"},
	})))
	child1 := f.next(t)
	d2 := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", delegationBody(t, domain.ToolDelegateInput{
		ToolWrite:       domain.ToolWrite{IdempotencyKey: "del-2"},
		TaskID:          f.task.ID,
		DelegationInput: domain.DelegationInput{DelegateMemberID: peer.ID, Question: "分析模块 B"},
	})))
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	child2 := f.next(t)

	r1, w1, _ := extractTaskArtifactsFromPrompt(t, child1.request.Prompt)
	r2, w2, _ := extractTaskArtifactsFromPrompt(t, child2.request.Prompt)
	if r1 != wantReadDir || r2 != wantReadDir {
		t.Fatalf("delegates must share task read_dir %q, got %q and %q", wantReadDir, r1, r2)
	}
	if w1 != filepath.Join(wantReadDir, "delegation-"+string(d1.ID)) || w2 != filepath.Join(wantReadDir, "delegation-"+string(d2.ID)) || w1 == w2 {
		t.Fatalf("delegates must have isolated write_dirs, got %q and %q", w1, w2)
	}
	if child1.request.TaskArtifacts == nil || child1.request.TaskArtifacts.ReadDir != wantReadDir || child1.request.TaskArtifacts.WriteDir != w1 ||
		child2.request.TaskArtifacts == nil || child2.request.TaskArtifacts.ReadDir != wantReadDir || child2.request.TaskArtifacts.WriteDir != w2 {
		t.Fatalf("delegate RunRequest.TaskArtifacts mismatch: %+v / %+v", child1.request.TaskArtifacts, child2.request.TaskArtifacts)
	}

	if err := os.WriteFile(filepath.Join(ownerWriteDir, "notes.md"), []byte("owner-notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w1, "notes.md"), []byte("delegate-1-notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w1, ".hidden.md"), []byte("secret-dotfile"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(w1, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w2, "notes.md"), []byte("delegate-2-notes"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, check := range []struct{ path, want string }{
		{filepath.Join(ownerWriteDir, "notes.md"), "owner-notes"},
		{filepath.Join(w1, "notes.md"), "delegate-1-notes"},
		{filepath.Join(w2, "notes.md"), "delegate-2-notes"},
	} {
		data, err := os.ReadFile(check.path)
		if err != nil || string(data) != check.want {
			t.Fatalf("clobbered or missing %s: got %q (%v)", check.path, string(data), err)
		}
	}

	rep1, err := policyMCP[map[string]any](t, f.server, child1.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "rep-1"},
		TaskID:        f.task.ID,
		DelegationID:  d1.ID,
		HandbackInput: domain.HandbackInput{Report: "模块 A 完成，详见 delegation-" + string(d1.ID) + "/notes.md"},
	})
	if err != nil {
		t.Fatal(err)
	}
	files1, _ := rep1["artifacts"].([]any)
	if len(files1) != 1 || files1[0].(map[string]any)["path"] != "delegation-"+string(d1.ID)+"/notes.md" {
		t.Fatalf("child1 artifacts should only contain notes.md (excluding hidden/symlink), got %+v", files1)
	}
	close(child1.release)
	f.waitForSettled(t, child1.identity.TurnID)

	_, err = policyMCP[map[string]any](t, f.server, child2.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
		ToolWrite:     domain.ToolWrite{IdempotencyKey: "rep-2"},
		TaskID:        f.task.ID,
		DelegationID:  d2.ID,
		HandbackInput: domain.HandbackInput{Report: "模块 B 完成，详见 delegation-" + string(d2.ID) + "/notes.md"},
	})
	if err != nil {
		t.Fatal(err)
	}
	close(child2.release)
	f.waitForSettled(t, child2.identity.TurnID)

	ownerNext := f.next(t)
	if ownerNext.identity.MemberID != f.owner.ID || ownerNext.identity.TaskID != f.task.ID {
		t.Fatalf("expected owner wakeup after delegations, got %+v", ownerNext.identity)
	}
	nextReadDir, _, nextFiles := extractTaskArtifactsFromPrompt(t, ownerNext.request.Prompt)
	if nextReadDir != wantReadDir || len(nextFiles) != 3 {
		t.Fatalf("owner followup should see all 3 task artifacts in %q, got readDir=%q files=%+v", wantReadDir, nextReadDir, nextFiles)
	}

	gitStatus, err := exec.Command("git", "-C", projectRoot, "status", "--porcelain").CombinedOutput()
	if err != nil || strings.TrimSpace(string(gitStatus)) != "" {
		t.Fatalf("project repo polluted by process docs: %q (%v)", string(gitStatus), err)
	}

	close(ownerNext.release)
	f.waitForSettled(t, ownerNext.identity.TurnID)

	reopenFixture(t, &f.fixture)
	reopenedAPI := libraryAPI(t, f.fixture)
	reopenedRuns := make(chan taskRun, 4)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "reopened-native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "reopened-native", AcceptedAt: &at, FinishedAt: &at}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		run := taskRun{request: req, identity: id, release: make(chan struct{}), outcome: make(chan domain.RunState, 1)}
		reopenedRuns <- run
		select {
		case receipt.State = <-run.outcome:
		case <-run.release:
		case <-ctx.Done():
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"owner-" + string(owner.identity.AssignmentID) + "/notes.md",
		"delegation-" + string(d1.ID) + "/notes.md",
		"delegation-" + string(d2.ID) + "/notes.md",
	} {
		if _, err := os.Stat(filepath.Join(wantReadDir, rel)); err != nil {
			t.Fatalf("artifact %s did not persist across restart: %v", rel, err)
		}
	}

	otherTask, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{
		Title:            "独立不相关任务",
		AssigneeMemberID: peer.ID,
	}, key("unrelated-task"))
	if err != nil {
		t.Fatal(err)
	}
	var otherRun taskRun
	select {
	case otherRun = <-reopenedRuns:
	case <-time.After(8 * time.Second):
		t.Fatal("未启动重启后的独立任务执行轮次")
	}
	defer close(otherRun.release)
	otherReadDir, _, otherFiles := extractTaskArtifactsFromPrompt(t, otherRun.request.Prompt)
	if otherReadDir == wantReadDir || len(otherFiles) != 0 {
		t.Fatalf("unrelated task %s saw task A artifacts: dir=%q files=%+v", otherTask.ID, otherReadDir, otherFiles)
	}
	_, err = policyMCP[map[string]any](t, reopenedAPI, otherRun.request.MCPToken, domain.ToolReadTaskProgress, domain.ToolReadTaskProgressInput{TaskID: f.task.ID})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("unrelated task run read task A progress: %v", err)
	}
	f.message(t, domain.MessageInput{Content: "重启后检查任务一产物", RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key("reopened-check"))
	var reopenedCoord taskRun
	select {
	case reopenedCoord = <-reopenedRuns:
	case <-time.After(8 * time.Second):
		t.Fatal("未启动重启后的协调员轮次")
	}
	defer close(reopenedCoord.release)
	afterRestart, err := policyMCP[map[string]any](t, reopenedAPI, reopenedCoord.request.MCPToken, domain.ToolReadTaskProgress, domain.ToolReadTaskProgressInput{TaskID: f.task.ID})
	if err != nil {
		t.Fatalf("coordinator read_task_progress after restart failed: %v", err)
	}
	afterFiles, _ := afterRestart["artifacts"].([]any)
	if afterRestart["artifact_read_dir"] != wantReadDir || len(afterFiles) != 3 {
		t.Fatalf("expected 3 persisted artifacts after restart, got %+v", afterRestart)
	}
}

func TestCoordinatorAndOwnerDelegationVisibility(t *testing.T) {
	f := collaborationSetup(t, false)
	mReported := f.member(t, "汇报成员", domain.Permanent)
	mRunning := f.member(t, "执行成员", domain.Permanent)
	mFailed := f.member(t, "失败成员", domain.Permanent)
	mMissing := f.member(t, "漏交成员", domain.Permanent)

	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Enabled:             true,
		AllowPreparation:    true,
		CoordinatorMemberID: f.coordinator.ID,
		DiscussionBudget:    4,
		MaxMembers:          16,
	}, key("wide-policy")); err != nil {
		t.Fatal(err)
	}

	owner := f.next(t)
	ownerTurnID := owner.identity.TurnID
	ownerAttemptID := owner.identity.AttemptID

	var taskDetails domain.TaskDetails
	if err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
		taskDetails, err = r.Task(f.scope, f.task.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	readDir := filepath.Join(f.serviceConfig.DataDir, "task-artifacts", string(f.scope.ProjectID), string(f.task.ID))
	at := time.Now().UTC().Add(-time.Minute)
	var reportedDelID, reportedReportID, runningDelID, failedDelID, missingDelID, unknownDelID, queuedDelID, suppressedDelID domain.ID

	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		makeDelegation := func(tag string, member domain.ID, wakeState domain.WakeupState, turnState domain.RunState, turnReason string, withReport bool, reportText string) (domain.ID, domain.ID) {
			delID := domain.ID("del-" + tag)
			msg, err := tx.InsertMessage(domain.Message{
				ID: domain.ID("msg-" + tag), Scope: f.scope, SubareaID: f.task.ID, TaskID: f.task.ID,
				SenderID: f.owner.ID, SourceKind: domain.SourceMember, Content: "请处理 " + tag,
				CreatedAt: at, Background: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			deliveryID := domain.ID("dlv-" + tag)
			if err := tx.InsertDelivery(domain.Delivery{
				ID: deliveryID, Scope: f.scope, MessageID: msg.ID, RecipientMemberID: member,
				State: domain.DeliveryQueued, CreatedAt: at,
			}); err != nil {
				t.Fatal(err)
			}
			wakeID := domain.ID("wk-" + tag)
			if err := tx.SaveWakeup(domain.Wakeup{
				ID: wakeID, Scope: f.scope, DeliveryID: deliveryID, MemberID: member,
				TaskID: f.task.ID, AssignmentID: taskDetails.Assignment.ID,
				Reason: "delegation:" + string(delID), State: wakeState,
				CreatedAt: at, UpdatedAt: at,
			}); err != nil {
				t.Fatal(err)
			}
			if err := tx.InsertDelegation(domain.WorkDelegation{
				ID: delID, Scope: f.scope, TaskID: f.task.ID, TaskRevision: taskDetails.Revision,
				AssignmentID: taskDetails.Assignment.ID, MandateID: taskDetails.Mandate.ID,
				AuthorityGeneration: taskDetails.Mandate.AuthorityGeneration,
				OwnerMemberID:       f.owner.ID, DelegatorMemberID: f.owner.ID, Depth: 1,
				AuthorID: f.owner.ID, AuthorTurnID: ownerTurnID, AuthorAttemptID: ownerAttemptID,
				DelegateMemberID: member, Question: "问题-" + tag,
				NoticeMessageID: msg.ID, DeliveryID: deliveryID, MaxDelegations: 4, CreatedAt: at,
			}); err != nil {
				t.Fatal(err)
			}
			var repID domain.ID
			if turnState != "" {
				turnID := domain.ID("turn-" + tag)
				finished := at.Add(10 * time.Second)
				var receipt *domain.ExecutionReceipt
				if turnState != domain.RunRunning && turnState != domain.RunStarting {
					receipt = &domain.ExecutionReceipt{State: turnState, Reason: turnReason, AcceptedAt: &at, FinishedAt: &finished}
				}
				if err := tx.InsertTurn(domain.Turn{
					ID: turnID, Scope: f.scope, TaskID: f.task.ID, MemberID: member,
					DeliveryID: deliveryID, WakeupID: wakeID,
					ClaimToken: strings.Repeat("a", 60) + fmt.Sprintf("%04d", len(tag)),
					State:      turnState, Reason: turnReason, Receipt: receipt,
					AcceptedAt: &at, CreatedAt: at, UpdatedAt: finished,
				}); err != nil {
					t.Fatal(err)
				}
				if withReport {
					repMsg, err := tx.InsertMessage(domain.Message{
						ID: domain.ID("rmsg-" + tag), Scope: f.scope, SubareaID: f.task.ID, TaskID: f.task.ID,
						SenderID: member, SourceKind: domain.SourceMember, Content: "成员已交回工作报告",
						CreatedAt: finished, Background: true,
					})
					if err != nil {
						t.Fatal(err)
					}
					repDlvID := domain.ID("rdlv-" + tag)
					if err := tx.InsertDelivery(domain.Delivery{
						ID: repDlvID, Scope: f.scope, MessageID: repMsg.ID, RecipientMemberID: f.owner.ID,
						State: domain.DeliveryQueued, CreatedAt: finished,
					}); err != nil {
						t.Fatal(err)
					}
					repID = domain.ID("rep-" + tag)
					if err := tx.InsertWorkReport(domain.WorkReport{
						ID: repID, Scope: f.scope, TaskID: f.task.ID, TaskRevision: taskDetails.Revision,
						DelegationID: delID, AssignmentID: taskDetails.Assignment.ID, MandateID: taskDetails.Mandate.ID,
						AuthorityGeneration: taskDetails.Mandate.AuthorityGeneration,
						MemberID:            member, AuthorID: member, AuthorTurnID: turnID,
						Kind: "delivered", Report: reportText, NoticeMessageID: repMsg.ID,
						DeliveryID: repDlvID, CreatedAt: finished,
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			return delID, repID
		}

		if err := tx.SaveTask(taskDetails.Task); err != nil {
			return err
		}
		reportedDelID, reportedReportID = makeDelegation("rep", mReported.ID, domain.WakeupSettled, domain.RunSucceeded, "", true, "受托人已核对并产出设计稿")
		runningDelID, _ = makeDelegation("run", mRunning.ID, domain.WakeupClaimed, domain.RunRunning, "", false, "")
		failedDelID, _ = makeDelegation("fail", mFailed.ID, domain.WakeupSettled, domain.RunFailed, "模型调用超时", false, "")
		missingDelID, _ = makeDelegation("miss", mMissing.ID, domain.WakeupSettled, domain.RunSucceeded, "", false, "")
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(readDir, "delegation-"+string(reportedDelID)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readDir, "delegation-"+string(reportedDelID), "design.md"), []byte("# design"), 0o600); err != nil {
		t.Fatal(err)
	}
	close(owner.release)
	f.waitForSettled(t, ownerTurnID)
	followup := f.next(t)
	close(followup.release)
	f.waitForSettled(t, followup.identity.TurnID)

	f2 := collaborationSetup(t, false)
	m2Unknown := f2.member(t, "待对账成员二", domain.Permanent)
	m2Queued := f2.member(t, "排队成员二", domain.Permanent)
	m2Suppressed := f2.member(t, "抑制成员二", domain.Permanent)
	owner2 := f2.next(t)
	owner2TurnID := owner2.identity.TurnID
	owner2AttemptID := owner2.identity.AttemptID
	var td2 domain.TaskDetails
	if err := f2.db.View(f2.ctx, func(r domain.Reader) (err error) {
		td2, err = r.Task(f2.scope, f2.task.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	future := time.Now().UTC().Add(time.Hour)
	if err := f2.db.Update(f2.ctx, func(tx domain.Transaction) error {
		seed := func(tag string, member domain.ID, wakeState domain.WakeupState, notBefore *time.Time, turnState domain.RunState, reason string) domain.ID {
			delID := domain.ID("del2-" + tag)
			msg, err := tx.InsertMessage(domain.Message{
				ID: domain.ID("msg2-" + tag), Scope: f2.scope, SubareaID: f2.task.ID, TaskID: f2.task.ID,
				SenderID: f2.owner.ID, SourceKind: domain.SourceMember, Content: "请处理 " + tag,
				CreatedAt: at, Background: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			dlvID := domain.ID("dlv2-" + tag)
			if err := tx.InsertDelivery(domain.Delivery{
				ID: dlvID, Scope: f2.scope, MessageID: msg.ID, RecipientMemberID: member,
				State: domain.DeliveryQueued, CreatedAt: at,
			}); err != nil {
				t.Fatal(err)
			}
			wkID := domain.ID("wk2-" + tag)
			if err := tx.SaveWakeup(domain.Wakeup{
				ID: wkID, Scope: f2.scope, DeliveryID: dlvID, MemberID: member,
				TaskID: f2.task.ID, AssignmentID: td2.Assignment.ID,
				Reason: "delegation:" + string(delID), State: wakeState, NotBefore: notBefore,
				CreatedAt: at, UpdatedAt: at,
			}); err != nil {
				t.Fatal(err)
			}
			if err := tx.InsertDelegation(domain.WorkDelegation{
				ID: delID, Scope: f2.scope, TaskID: f2.task.ID, TaskRevision: td2.Revision,
				AssignmentID: td2.Assignment.ID, MandateID: td2.Mandate.ID,
				AuthorityGeneration: td2.Mandate.AuthorityGeneration,
				OwnerMemberID:       f2.owner.ID, DelegatorMemberID: f2.owner.ID, Depth: 1,
				AuthorID: f2.owner.ID, AuthorTurnID: owner2TurnID, AuthorAttemptID: owner2AttemptID,
				DelegateMemberID: member, Question: "问题-" + tag,
				NoticeMessageID: msg.ID, DeliveryID: dlvID, MaxDelegations: 4, CreatedAt: at,
			}); err != nil {
				t.Fatal(err)
			}
			if turnState != "" {
				turnID := domain.ID("turn2-" + tag)
				if err := tx.InsertTurn(domain.Turn{
					ID: turnID, Scope: f2.scope, TaskID: f2.task.ID, MemberID: member,
					DeliveryID: dlvID, WakeupID: wkID,
					ClaimToken: strings.Repeat("b", 60) + fmt.Sprintf("%04d", len(tag)),
					State:      turnState, Reason: reason, AcceptedAt: &at, CreatedAt: at, UpdatedAt: at,
				}); err != nil {
					t.Fatal(err)
				}
			}
			return delID
		}
		unknownDelID = seed("unk", m2Unknown.ID, domain.WakeupClaimed, nil, domain.RunUnknown, "进程退出状态未知，待对账")
		queuedDelID = seed("que", m2Queued.ID, domain.WakeupPending, &future, "", "")
		suppressedDelID = seed("sup", m2Suppressed.ID, domain.WakeupSuppressed, nil, "", "")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	close(owner2.release)
	f2.waitForSettled(t, owner2TurnID)
	followup2 := f2.next(t)
	close(followup2.release)
	f2.waitForSettled(t, followup2.identity.TurnID)

	verifySet1 := func(t *testing.T, label string, run taskRun) {
		t.Helper()
		res, err := policyMCP[map[string]any](t, f.server, run.request.MCPToken, domain.ToolReadTaskProgress,
			domain.ToolReadTaskProgressInput{TaskID: f.task.ID})
		if err != nil {
			t.Fatalf("%s read_task_progress failed: %v", label, err)
		}
		if res["latest_report"] != "受托人已核对并产出设计稿" || res["report_id"] != string(reportedReportID) {
			t.Fatalf("%s did not see delivered delegation report as latest: %+v", label, res)
		}
		if res["attempt_state"] == nil || res["attempt_state"] == "" {
			t.Fatalf("%s missing attempt_state: %+v", label, res)
		}
		taskArtifacts, _ := res["artifacts"].([]any)
		if len(taskArtifacts) != 1 {
			t.Fatalf("%s missing task-level artifacts: %+v", label, res)
		}
		rawDels, ok := res["delegations"].([]any)
		if !ok || len(rawDels) != 4 {
			t.Fatalf("%s expected 4 delegations, got %+v", label, res["delegations"])
		}
		byID := make(map[string]map[string]any)
		for _, item := range rawDels {
			m := item.(map[string]any)
			byID[m["id"].(string)] = m
		}
		if got := byID[string(reportedDelID)]; got["state"] != "reported" || got["report_id"] != string(reportedReportID) || len(got["artifacts"].([]any)) != 1 {
			t.Fatalf("%s reported delegation mismatch: %+v", label, got)
		}
		if got := byID[string(runningDelID)]; got["state"] != "running" || got["turn_id"] == "" {
			t.Fatalf("%s running delegation mismatch: %+v", label, got)
		}
		if got := byID[string(failedDelID)]; got["state"] != "failed" || got["execution_reason"] != "模型调用超时" || got["needs_attention"] != true {
			t.Fatalf("%s failed delegation mismatch: %+v", label, got)
		}
		if got := byID[string(missingDelID)]; got["state"] != "missing_handback" || got["needs_attention"] != true {
			t.Fatalf("%s missing_handback delegation mismatch: %+v", label, got)
		}

		byReport, err := policyMCP[map[string]any](t, f.server, run.request.MCPToken, domain.ToolReadTaskProgress,
			domain.ToolReadTaskProgressInput{TaskID: f.task.ID, ReportID: reportedReportID})
		if err != nil || byReport["latest_report"] != "受托人已核对并产出设计稿" {
			t.Fatalf("%s explicit report_id lookup failed: %+v %v", label, byReport, err)
		}
	}

	coordChat := teamChat(t, f, "请汇报当前委派状态")
	verifySet1(t, "coordinator", coordChat)
	if !strings.Contains(coordChat.request.Prompt, `"delegations":{`) {
		t.Errorf("coordinator task_board should surface concise non-zero delegation counts: %s", coordChat.request.Prompt)
	}
	close(coordChat.release)
	f.waitForSettled(t, coordChat.identity.TurnID)

	f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "现在各委派进展如何？"}, key("owner-subarea-progress"))
	ownerSubarea := f.next(t)
	if ownerSubarea.identity.MemberID != f.owner.ID || ownerSubarea.identity.TaskID != "" {
		t.Fatalf("expected owner subarea discussion turn (TaskID==\"\"), got %+v", ownerSubarea.identity)
	}
	verifySet1(t, "owner-subarea-discussion", ownerSubarea)
	close(ownerSubarea.release)
	f.waitForSettled(t, ownerSubarea.identity.TurnID)

	f.message(t, domain.MessageInput{Content: "帮我看一眼进度", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("ordinary-member"))
	ordinary := f.next(t)
	defer close(ordinary.release)
	ordRes, err := policyMCP[map[string]any](t, f.server, ordinary.request.MCPToken, domain.ToolReadTaskProgress,
		domain.ToolReadTaskProgressInput{TaskID: f.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if ordRes["delegations"] != nil || ordRes["latest_report"] != nil || ordRes["artifacts"] != nil {
		t.Fatalf("ordinary member must not inspect delegations/reports/artifacts: %+v", ordRes)
	}
	if _, err := policyMCP[map[string]any](t, f.server, ordinary.request.MCPToken, domain.ToolReadTaskProgress,
		domain.ToolReadTaskProgressInput{TaskID: f.task.ID, ReportID: reportedReportID}); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("ordinary member reading delivered report by ID got %v, want Forbidden", err)
	}

	coord2 := teamChat(t, f2, "核对异常委派状态")
	defer close(coord2.release)
	res2, err := policyMCP[map[string]any](t, f2.server, coord2.request.MCPToken, domain.ToolReadTaskProgress,
		domain.ToolReadTaskProgressInput{TaskID: f2.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if res2["needs_reconciliation"] != true {
		t.Fatalf("task with unknown delegation must report needs_reconciliation=true: %+v", res2)
	}
	byID2 := make(map[string]map[string]any)
	for _, item := range res2["delegations"].([]any) {
		m := item.(map[string]any)
		byID2[m["id"].(string)] = m
	}
	if got := byID2[string(unknownDelID)]; got["state"] != "awaiting_reconciliation" || got["needs_attention"] != true || got["execution_reason"] != "进程退出状态未知，待对账" {
		t.Fatalf("unknown delegation mismatch: %+v", got)
	}
	if got := byID2[string(queuedDelID)]; got["state"] != "queued" || got["wakeup_state"] != string(domain.WakeupPending) {
		t.Fatalf("queued delegation mismatch: %+v", got)
	}
	if got := byID2[string(suppressedDelID)]; got["state"] != "suppressed" || got["needs_attention"] != true {
		t.Fatalf("suppressed delegation mismatch: %+v", got)
	}
}

func TestOtherMCPToolsFieldLevelChineseErrors(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	admin := teamChat(t, f, "请检查参数校验")
	defer close(admin.release)

	expectFieldErr := func(t *testing.T, run taskRun, tool string, args any, wants ...string) {
		t.Helper()
		rpc := callMCPRaw(t, f, run, tool, args)
		if rpc.Error == nil || rpc.Error.Code != -32602 {
			t.Fatalf("%s expected -32602, got %+v", tool, rpc)
		}
		if rpc.Error.Message == "请求参数有误" || rpc.Error.Message == "工具参数无效" {
			t.Fatalf("%s returned generic error %q", tool, rpc.Error.Message)
		}
		for _, want := range wants {
			if !strings.Contains(rpc.Error.Message, want) {
				t.Errorf("%s error %q missing %q", tool, rpc.Error.Message, want)
			}
		}
	}

	t.Run("delegate_work empty question", func(t *testing.T) {
		expectFieldErr(t, owner, "delegate_work", map[string]any{
			"idempotency_key": "d-empty", "task_id": f.task.ID, "delegate_member_id": f.child.ID, "question": "   ",
		}, "question")
	})
	t.Run("delegate_work question > 4096 bytes", func(t *testing.T) {
		expectFieldErr(t, owner, "delegate_work", map[string]any{
			"idempotency_key": "d-long", "task_id": f.task.ID, "delegate_member_id": f.child.ID, "question": strings.Repeat("问", 1400),
		}, "question", "4096", "4200")
	})
	t.Run("create_task empty title", func(t *testing.T) {
		expectFieldErr(t, admin, "create_task", map[string]any{
			"idempotency_key": "ct-empty", "title": "  ",
		}, "title")
	})
	t.Run("create_task requirement_message_id without quote", func(t *testing.T) {
		expectFieldErr(t, admin, "create_task", map[string]any{
			"idempotency_key": "ct-req", "title": "核对", "requirement_message_id": "m1",
		}, "requirement_message_id", "requirement_quote")
	})
	t.Run("send_message empty content", func(t *testing.T) {
		expectFieldErr(t, admin, "send_message", map[string]any{
			"idempotency_key": "sm-empty", "content": "   ",
		}, "content")
	})
	t.Run("coordinate_task empty task_id", func(t *testing.T) {
		expectFieldErr(t, admin, "coordinate_task", map[string]any{
			"idempotency_key": "coord-empty", "task_id": "", "action": "pause",
		}, "task_id")
	})
	t.Run("coordinate_task correction with resume", func(t *testing.T) {
		expectFieldErr(t, admin, "coordinate_task", map[string]any{
			"idempotency_key": "coord-corr", "task_id": f.task.ID, "action": "resume", "correction": "顺带修正",
		}, "correction", "pause")
	})
	t.Run("read_task_progress empty task_id", func(t *testing.T) {
		expectFieldErr(t, admin, "read_task_progress", map[string]any{
			"task_id": "",
		}, "task_id")
	})
	t.Run("channel_todos list with title", func(t *testing.T) {
		expectFieldErr(t, admin, "channel_todos", map[string]any{
			"action": "list", "title": "不应传入",
		}, "list")
	})
	t.Run("channel_todos add without idempotency_key", func(t *testing.T) {
		expectFieldErr(t, admin, "channel_todos", map[string]any{
			"action": "add", "title": "新建待办",
		}, "idempotency_key")
	})
	t.Run("channel_todos update without todo_id", func(t *testing.T) {
		expectFieldErr(t, admin, "channel_todos", map[string]any{
			"action": "update", "idempotency_key": "todo-u1", "title": "更新",
		}, "todo_id")
	})
	t.Run("propose_task_decision items with top-level options", func(t *testing.T) {
		expectFieldErr(t, owner, "propose_task_decision", map[string]any{
			"idempotency_key": "pd-mix",
			"task_id":         f.task.ID,
			"question":        "确认方案",
			"options":         []map[string]string{{"label": "A"}, {"label": "B"}},
			"items": []map[string]any{{
				"id": "q1", "kind": "yes_no", "text": "继续？",
				"options": []map[string]string{{"id": "y", "label": "是"}, {"id": "n", "label": "否"}},
			}},
		}, "items", "options")
	})
}

func TestProgressShowsReconciliationAfterHandback(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	d := response[domain.WorkDelegation](t, f.request(http.MethodPost, f.path()+"/delegations", delegationBody(t, domain.DelegationInput{
		DelegateMemberID: f.child.ID, Question: "核对交回后的运行状态",
	}), "inspect", ""), http.StatusCreated)
	child := f.next(t)
	bad, err := policyMCP[domain.WorkReport](t, f.server, child.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "missing-id"}, TaskID: f.task.ID,
		HandbackInput: domain.HandbackInput{Report: "缺少委派编号"},
	})
	if !errors.Is(err, domain.Forbidden) || bad.ID != "" {
		t.Fatalf("handback without delegation_id accepted: %+v %v", bad, err)
	}
	report, err := policyMCP[domain.WorkReport](t, f.server, child.request.MCPToken, domain.ToolHandbackWork, domain.ToolHandbackInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "delivered"}, TaskID: f.task.ID,
		DelegationID: d.ID, HandbackInput: domain.HandbackInput{Report: "需要核对外部操作"},
	})
	if err != nil {
		t.Fatal(err)
	}
	child.outcome <- domain.RunUnknown
	awaitWorkspaceMCPWriteState(t, f.fixture, child.identity.TurnID, domain.RunUnknown)
	result, err := policyMCP[domain.ToolReadTaskProgressResult](t, f.server, owner.request.MCPToken, domain.ToolReadTaskProgress, domain.ToolReadTaskProgressInput{TaskID: f.task.ID})
	if err != nil || !result.NeedsReconciliation || len(result.Delegations) != 1 ||
		result.Delegations[0].State != "awaiting_reconciliation" || result.Delegations[0].ReportID != report.ID {
		t.Fatalf("report hid unknown execution: %+v, %v", result, err)
	}
}
