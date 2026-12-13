package platform_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestWorkspaceMCPEditBinaryAndCreate(t *testing.T) {
	t.Setenv("HOME", "")
	f := newFixture(t)
	root := t.TempDir()
	owner := f.member(t, "写入成员", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, root)
	other := f.member(t, "其他成员", domain.Permanent)
	foreign, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{
		MemberID: other.ID, Root: t.TempDir(), Scope: domain.ReadWrite,
	}, key("another write scope"))
	if err != nil {
		t.Fatal(err)
	}

	const name = "source.bin"
	original := bytes.Repeat([]byte{0xff, 0, 1}, 27_000)
	if err := os.WriteFile(filepath.Join(root, name), original, 0640); err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(root, "fixture-codex")
	if err := os.Mkdir(protected, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", protected)
	credential := filepath.Join(protected, "auth.json")
	if err := os.WriteFile(credential, []byte("synthetic credential"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(credential, filepath.Join(root, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(credential, filepath.Join(root, "symlink")); err != nil {
		t.Fatal(err)
	}

	run, _ := startWorkspaceMCPWriteRun(t, f, task.ID)
	api := libraryAPI(t, f)
	token := run.request.MCPToken
	call := func(in domain.ToolEditWorkspaceFileInput) (domain.ToolEditWorkspaceFileResult, error) {
		return policyMCP[domain.ToolEditWorkspaceFileResult](t, api, token, domain.ToolEditWorkspaceFile, in)
	}
	denied := func(in domain.ToolEditWorkspaceFileInput, want domain.Code) {
		t.Helper()
		if result, err := call(in); !errors.Is(err, want) || result.OperationID != "" {
			t.Fatalf("denied edit %s = %+v %v, want %v", in.IdempotencyKey, result, err, want)
		}
	}
	encode := base64.StdEncoding.EncodeToString
	block, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile,
		domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: name, Length: 32})
	if err != nil || block.Revision == "" || block.NextOffset == nil {
		t.Fatalf("could not observe version of large file: %+v %v", block, err)
	}

	patch := domain.ToolEditWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "patch"},
		WriteGrantID: grant.ID, Path: name, Revision: block.Revision,
		Base64: encode([]byte{1, 0, 0xff, 0xfe}), Offset: 66_000, DeleteBytes: 3}
	expected := bytes.Join([][]byte{original[:patch.Offset], {1, 0, 0xff, 0xfe}, original[patch.Offset+patch.DeleteBytes:]}, nil)
	patched, err := call(patch)
	if err != nil || patched.OperationID == "" || patched.SHA256 != key(string(expected)).PayloadSHA256 || patched.Size != int64(len(expected)) {
		t.Fatalf("patch receipt = %+v %v", patched, err)
	}
	if actual, err := os.ReadFile(filepath.Join(root, name)); err != nil || !bytes.Equal(actual, expected) {
		t.Fatalf("patch failed to preserve the exact bytes: %v", err)
	}
	stale := patch
	stale.IdempotencyKey = "stale-revision"
	denied(stale, domain.PreconditionFailed)
	stale.IdempotencyKey = "stale-hash"
	stale.Revision, stale.ExpectedHash = "", key(string(original)).PayloadSHA256
	denied(stale, domain.PreconditionFailed)
	forged := patch
	forged.IdempotencyKey, forged.WriteGrantID = "different-member-grant", foreign.ID
	denied(forged, domain.Forbidden)

	create := domain.ToolEditWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "create"},
		WriteGrantID: grant.ID, Path: "new.bin", Base64: encode([]byte{0xff, 0})}
	created, err := call(create)
	if err != nil || created.OperationID == "" || created.SHA256 != key("\xff\x00").PayloadSHA256 || created.Size != 2 {
		t.Fatalf("create receipt = %+v %v", created, err)
	}
	if actual, err := os.ReadFile(filepath.Join(root, "new.bin")); err != nil || !bytes.Equal(actual, []byte{0xff, 0}) {
		t.Fatalf("creation changed binary bytes: %x %v", actual, err)
	}
	create.IdempotencyKey = "would-overwrite"
	denied(create, domain.PreconditionFailed)

	for _, path := range []string{"fixture-codex/auth.json", "hardlink", "symlink"} {
		denied(domain.ToolEditWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "protect-" + path},
			WriteGrantID: grant.ID, Path: path, ExpectedHash: key("synthetic credential").PayloadSHA256,
			Base64: encode([]byte("modified")), DeleteBytes: 10}, domain.Forbidden)
		if got, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile,
			domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: path}); !errors.Is(err, domain.Forbidden) || got.Text != nil || got.Base64 != nil {
			t.Fatalf("protected file exposed through chunk read: %+v %v", got, err)
		}
	}
	if actual, err := os.ReadFile(credential); err != nil || string(actual) != "synthetic credential" {
		t.Fatalf("protected credential altered: %v", err)
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke workspace edit")); err != nil {
		t.Fatal(err)
	}
	replay, err := call(patch)
	if err != nil || replay != patched {
		t.Fatalf("same-key replay changed after revocation: %+v %v", replay, err)
	}
	withdrawn := patch
	withdrawn.IdempotencyKey = "revoked"
	denied(withdrawn, domain.PreconditionFailed)
	runRecord, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
	if err != nil || len(runRecord.Operations) != 2 {
		t.Fatalf("replay or denied edit wrote extra ledger operations: %+v %v", runRecord.Operations, err)
	}
}

type withheldWorkspaceReceiptStore struct {
	domain.Store
	fail atomic.Bool
}

func startWorkspaceMCPWriteRun(t *testing.T, f fixture, task domain.ID) (taskRun, func()) {
	t.Helper()
	ready, failed, finish := make(chan taskRun, 1), make(chan error, 1), make(chan struct{})
	stop := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(stop)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		id, err := nodeBehaviorRun(ctx, f.s, req, emit)
		if err != nil {
			failed <- err
			return domain.ExecutionReceipt{}, err
		}
		ready <- taskRun{request: req, identity: id}
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "已提交"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case run := <-ready:
		if run.identity.TaskID != task {
			t.Fatalf("write reached task %s, want %s", run.identity.TaskID, task)
		}
		return run, stop
	case err := <-failed:
		t.Fatalf("offline write provider failed to accept the turn: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("offline write provider never accepted the turn")
	}
	return taskRun{}, stop
}

func awaitWorkspaceMCPWriteState(t *testing.T, f fixture, turn domain.ID, state domain.RunState) {
	t.Helper()
	var run domain.AgentRun
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
		var err error
		run, err = f.s.AgentRun(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		if run.State == state {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("write turn %s state = %s, want %s", turn, run.State, state)
}

type withheldWorkspaceReceipt struct {
	domain.Transaction
	fail *atomic.Bool
}

func (s *withheldWorkspaceReceiptStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(withheldWorkspaceReceipt{Transaction: tx, fail: &s.fail})
	})
}

func (tx withheldWorkspaceReceipt) SaveOperation(op domain.WorkspaceOperation) (domain.WorkspaceOperation, error) {
	if op.Outcome == domain.OperationDone && tx.fail.CompareAndSwap(true, false) {
		return domain.WorkspaceOperation{}, domain.Unavailable
	}
	return tx.Transaction.SaveOperation(op)
}

func TestWorkspaceMCPBinaryPublicationWithoutReceiptStaysUnknown(t *testing.T) {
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
	owner := f.member(t, "中断写入成员", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, root)

	before := bytes.Repeat([]byte{0xff, 0}, 40_000)
	after := append([]byte{2, 3}, before[2:]...)
	filename := filepath.Join(root, "payload.bin")
	if err := os.WriteFile(filename, before, 0600); err != nil {
		t.Fatal(err)
	}
	run, finish := startWorkspaceMCPWriteRun(t, f, task.ID)
	api := libraryAPI(t, f)
	patch := domain.ToolEditWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "binary-receipt-lost"},
		WriteGrantID: grant.ID, Path: "payload.bin", ExpectedHash: key(string(before)).PayloadSHA256,
		Base64: base64.StdEncoding.EncodeToString([]byte{2, 3}), DeleteBytes: 2}
	receipts.fail.Store(true)
	call := func(want domain.Code) {
		t.Helper()
		if got, err := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolEditWorkspaceFile, patch); !errors.Is(err, want) || got.OperationID != "" {
			t.Fatalf("receipt after terminal commit loss = %+v %v, want %v", got, err, want)
		}
	}
	call(domain.Unavailable)
	preimage := filepath.Join(config.DataDir, "blobs", key(string(before)).PayloadSHA256)
	if saved, err := os.ReadFile(preimage); err != nil || !bytes.Equal(saved, before) {
		t.Fatalf("published edit lost its original bytes: %v", err)
	}
	postimage := filepath.Join(config.DataDir, "blobs", key(string(after)).PayloadSHA256)
	if saved, err := os.ReadFile(postimage); err != nil || !bytes.Equal(saved, after) {
		t.Fatalf("published edit lost its replacement bytes: %v", err)
	}
	if data, err := os.ReadFile(filename); err != nil || !bytes.Equal(data, after) {
		t.Fatalf("expected published file with unknown receipt: %v", err)
	}
	call(domain.PreconditionRequired)
	finish()
	awaitWorkspaceMCPWriteState(t, f, run.identity.TurnID, domain.RunUnknown)
	f.p.inspect.Store(domain.ProcessAbsent)
	attempt := run.identity.AttemptID
	request := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	_, err = f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, attempt, request, key("inspect binary preimage"))
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || len(problem.Writes) != 1 {
		t.Fatalf("binary pending write did not require confirmation: %+v %v", problem, err)
	}
	proof := problem.Writes[0]
	if !proof.PreimageUnverified || proof.PreimageHash != key(string(before)).PayloadSHA256 || proof.ObservedHash != key(string(after)).PayloadSHA256 {
		t.Fatalf("binary evidence was mixed or truncated: %+v", proof)
	}
	if claims := nodeBehaviorClaims(t, f, run.identity.TurnID); len(claims) == 0 {
		t.Fatal("claim was released before reconciliation")
	}
	request.Mode = domain.ReconcileConfirmedWrite
	request.Confirmations = []domain.ReconcileHash{{OperationID: proof.OperationID, PreimageExists: true,
		PreimageHash: proof.PreimageHash, ObservedExists: true, ObservedHash: proof.ObservedHash}}
	if result, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, attempt, request, key("confirm binary evidence")); err != nil || result.AuditID == "" {
		t.Fatalf("confirmed reconciliation = %+v %v", result, err)
	}
	if claims := nodeBehaviorClaims(t, f, run.identity.TurnID); len(claims) != 0 {
		t.Fatalf("verified reconciliation retained claim: %+v", claims)
	}
	settled, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
	if err != nil || len(settled.Operations) != 1 || settled.Operations[0].Outcome != domain.OperationUnknown {
		t.Fatalf("visible bytes were treated as proof of the displaced preimage: %+v %v", settled.Operations, err)
	}
}

func TestWorkspaceWriteReplaysCommittedReceiptAfterAuthorityChanges(t *testing.T) {
	t.Setenv("HOME", "")
	f, owner, active, finish := prepareMemberReplayFixture(t, t.TempDir(), domain.ToolListMembers, domain.ToolPage{Limit: 5})
	f.startLegacyChannel(t)
	grant := writeGrant(t, f, owner.ID, "workspace write replay")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("write policy")); err != nil {
		t.Fatal(err)
	}
	api, channel := libraryAPI(t, f), channelAPI(f.scope)
	setupChat := func(id string, in domain.MessageInput) domain.MessageResult {
		t.Helper()
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", id, "", in), http.StatusCreated)
	}
	scope := setupChat("goal", domain.MessageInput{Content: "目标：修改文件写入结果",
		RecipientMemberIDs: []domain.ID{"unavailable-member"}}).Message.Scope
	work := authorizeReplayWriteTask(t, f, scope, owner, grant, "请按目标修改文件")
	if work.Task == nil || !work.Task.WorkspaceWrite {
		t.Fatalf("chat did not admit write task: %+v", work)
	}

	binding := awaitMemberReplayFixture(t, f, owner.ID, active)
	base := strings.TrimSuffix(binding.Endpoint, domain.MemberMCPPath)
	request := func(method, path, id string, in any) *httptest.ResponseRecorder {
		t.Helper()
		return memberReplayFixtureHTTP(t, method, base+path, id, "", in)
	}
	call := func(in domain.ToolWriteWorkspaceFileInput) *httptest.ResponseRecorder {
		t.Helper()
		return memberReplayFixtureMCP(t, binding, domain.ToolWriteWorkspaceFile, in)
	}

	body := "已写入落盘的初始内容\n"
	args := domain.ToolWriteWorkspaceFileInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "workspace-write"},
		Content:   body, WriteGrantID: grant.ID, Path: "result.txt",
	}
	firstResp := call(args)
	firstResult := libraryResponse[libraryRPCResult](t, firstResp, http.StatusOK)
	if firstResult.Result.IsError {
		t.Fatalf("initial workspace write failed: %s", firstResp.Body)
	}
	written := libraryToolPayload[domain.ToolWriteWorkspaceFileResult](t, firstResult, false)
	if written.OperationID == "" || written.Path != args.Path || written.Size != int64(len(body)) || written.SHA256 != key(body).PayloadSHA256 {
		t.Fatalf("initial workspace write did not commit: %+v", written)
	}
	writtenPath := filepath.Join(grant.ResolvedRoot, "result.txt")
	disk, err := os.ReadFile(writtenPath)
	if err != nil || string(disk) != body {
		t.Fatalf("workspace file = %q (%v), want %q", disk, err, body)
	}

	libraryResponse[domain.TaskWorkInput](t, request(http.MethodPost, channel+"/tasks/"+string(work.Task.ID)+"/work-inputs", "deny-write",
		domain.WorkInput{Content: "只提交方案", Constraint: "只提交方案", DirectoryLimit: domain.WorkNoDirectory}), http.StatusCreated)
	libraryResponse[domain.WorkspaceGrant](t, request(http.MethodDelete, channel+"/workspace-grants/"+string(grant.ID), "revoke-grant", nil), http.StatusOK)

	if got := call(args); got.Code != firstResp.Code || got.Body.String() != firstResp.Body.String() {
		t.Errorf("same-key workspace replay after constraint and grant revocation = HTTP %d %s, want %s", got.Code, got.Body, firstResp.Body)
	}
	expectCode := func(label string, in domain.ToolWriteWorkspaceFileInput, want domain.Code) {
		t.Helper()
		problem := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, call(in), http.StatusOK), true)
		if problem.Code != want {
			t.Errorf("%s = %s, want %s", label, problem.Code, want)
		}
	}
	alt := "篡改后的内容\n"
	changed := args
	changed.Content = alt
	expectCode("same key with changed content", changed, domain.Conflict)
	withoutGrant := domain.ToolWriteWorkspaceFileInput{
		ToolWrite: args.ToolWrite,
		Content:   body, Path: args.Path,
	}
	expectCode("same key without write grant", withoutGrant, domain.Conflict)
	invalidSameKey := domain.ToolWriteWorkspaceFileInput{
		ToolWrite:    args.ToolWrite,
		WriteGrantID: grant.ID,
	}
	expectCode("same key with invalid payload", invalidSameKey, domain.Conflict)

	newKey := args
	newKey.IdempotencyKey = "workspace-write-new"
	newKey.Path = "second.txt"
	expectCode("new key after revocation and constraint", newKey, domain.PreconditionFailed)
	if _, err := os.Stat(filepath.Join(grant.ResolvedRoot, "second.txt")); !os.IsNotExist(err) {
		t.Errorf("second.txt should not exist after authority revocation, err=%v", err)
	}
	diskAfter, err := os.ReadFile(writtenPath)
	if err != nil || string(diskAfter) != body {
		t.Errorf("workspace file changed after replay = %q (%v), want %q", diskAfter, err, body)
	}

	memberPath := channel + "/members/" + string(owner.ID)
	disabled := owner.MemberInput
	disabled.Tools = []domain.ToolName{domain.ToolListMembers}
	libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "disable-write", disabled), http.StatusOK)
	expectCode("replay with tool disabled", args, domain.Forbidden)
	libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "restore-write", owner.MemberInput), http.StatusOK)
	libraryResponse[domain.Member](t, request(http.MethodDelete, memberPath, "leave-member", nil), http.StatusOK)
	expectCode("replay after member left", args, domain.Forbidden)

	finish()
	waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if got := call(args); got.Code != http.StatusUnauthorized {
		t.Errorf("replay after turn ended = HTTP %d, want 401", got.Code)
	}
}

func TestWorkspaceMCPTextWriteUsesFilePermissionsAndReceipts(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	owner := f.member(t, "整文件写入成员", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, root)
	run, _ := startWorkspaceMCPWriteRun(t, f, task.ID)
	api, token := libraryAPI(t, f), run.request.MCPToken
	const name = "note.txt"
	const before = "用户已有内容"
	filename := filepath.Join(root, name)
	if err := os.WriteFile(filename, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	setTools := func(id string, tools ...domain.ToolName) {
		t.Helper()
		in := owner.MemberInput
		in.Tools = tools
		if _, err := f.s.SaveMember(f.ctx, f.scope, owner.ID, in, key(id)); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (domain.ToolReadWorkspaceFileResult, error) {
		return policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile,
			domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: name})
	}
	write := func(id, revision string) (domain.ToolWriteWorkspaceFileResult, error) {
		return policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, token, domain.ToolWriteWorkspaceFile,
			domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: id},
				WriteGrantID: grant.ID, Path: name, Revision: revision, Content: ""})
	}
	setTools("artifact permissions", domain.ToolReadArtifact, domain.ToolPublishArtifact)
	if r, err := read(); !errors.Is(err, domain.Forbidden) || r.Text != nil {
		t.Fatalf("artifact permission exposed a workspace file: %+v %v", r, err)
	}
	if _, err := write("forbidden", ""); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("artifact permission allowed writing a workspace file: %v", err)
	}
	setTools("file permissions", domain.ToolReadWorkspaceFile, domain.ToolWriteWorkspaceFile)
	observed, err := read()
	if err != nil || observed.Revision == "" || observed.Text == nil || *observed.Text != before {
		t.Fatalf("read before replacement: %+v %v", observed, err)
	}
	if _, err := write("no-revision", ""); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("overwrote an existing file without a revision: %v", err)
	}
	written, err := write("replace", observed.Revision)
	if err != nil || written.OperationID == "" || written.Size != 0 || written.SHA256 != key("").PayloadSHA256 {
		t.Fatalf("empty replacement receipt: %+v %v", written, err)
	}
	if _, err := write("stale", observed.Revision); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("accepted a stale file revision: %v", err)
	}
	if data, err := os.ReadFile(filename); err != nil || len(data) != 0 {
		t.Fatalf("expected an empty file: %q %v", data, err)
	}
	record, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
	if err != nil || len(record.Operations) != 1 || record.Operations[0].ID != written.OperationID ||
		record.Operations[0].PreimageHash != key(before).PayloadSHA256 || record.Operations[0].AfterHash != written.SHA256 {
		t.Fatalf("file operation missing its before or after evidence: %+v %v", record.Operations, err)
	}
	if published, err := f.s.Artifacts(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(published.Items) != 0 {
		t.Fatalf("file write published an artifact: %+v %v", published, err)
	}
}
