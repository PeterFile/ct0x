package platform_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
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
	block, err := policyMCP[domain.ToolReadArtifactResult](t, api, token, domain.ToolReadArtifact,
		domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: name, Length: 32})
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
		if got, err := policyMCP[domain.ToolReadArtifactResult](t, api, token, domain.ToolReadArtifact,
			domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: path}); !errors.Is(err, domain.Forbidden) || got.Text != nil || got.Base64 != nil {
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
