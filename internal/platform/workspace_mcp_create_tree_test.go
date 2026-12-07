package platform_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestWorkspaceMCPCreateParentTreeWithUnknownReceipt(t *testing.T) {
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
	owner := f.member(t, "创建多级目录", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, root)
	run, finish := startWorkspaceMCPWriteRun(t, f, task.ID)
	api := libraryAPI(t, f)

	expected := []byte{0xff, 0, 1}
	const name = "first/second/content.bin"
	create := domain.ToolEditWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "create-tree-no-receipt"},
		WriteGrantID: grant.ID, Path: name, Base64: base64.StdEncoding.EncodeToString(expected)}
	receipts.fail.Store(true)
	for _, want := range []domain.Code{domain.Unavailable, domain.PreconditionRequired} {
		result, err := policyMCP[domain.ToolEditWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolEditWorkspaceFile, create)
		if !errors.Is(err, want) || result.OperationID != "" {
			t.Fatalf("parent creation with missing receipt = %+v %v, want %v", result, err, want)
		}
	}
	if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || !bytes.Equal(got, expected) {
		t.Fatalf("created file = %x %v, want %x", got, err, expected)
	}
	finish()
	awaitWorkspaceMCPWriteState(t, f, run.identity.TurnID, domain.RunUnknown)
	f.p.inspect.Store(domain.ProcessAbsent)
	attempt := run.identity.AttemptID
	request := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	_, err = f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, attempt, request, key("inspect created tree"))
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || len(problem.Writes) != 1 {
		t.Fatalf("parent creation lacked grouped evidence: %+v %v", problem, err)
	}
	proof := problem.Writes[0]
	if proof.EffectsRevision == "" || len(proof.Effects) != 3 || proof.PreimageExists || proof.ObservedHash != key(string(expected)).PayloadSHA256 {
		t.Fatalf("invalid grouped proof: %+v", proof)
	}
	for i, path := range []string{"first", "first/second", name} {
		effect := proof.Effects[i]
		if effect.Path != path || effect.Before.Kind != "absent" || effect.Observed == nil || effect.After.Kind != effect.Observed.Kind ||
			effect.After.Inode == 0 || effect.After.Inode != effect.Observed.Inode {
			t.Fatalf("affected path %s is missing exact stage identity: %+v", path, effect)
		}
	}
	request.Mode = domain.ReconcileConfirmedWrite
	request.Confirmations = []domain.ReconcileHash{{OperationID: proof.OperationID, ObservedExists: proof.ObservedExists,
		ObservedHash: proof.ObservedHash, EffectsRevision: proof.EffectsRevision}}
	external := filepath.Join(root, "first", "external")
	if err := os.WriteFile(external, []byte("concurrent member"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, attempt, request, key("stale tree proof"))
	var stale domain.Problem
	if !errors.As(err, &stale) || stale.Code != domain.PreconditionRequired ||
		len(stale.Writes) != 1 || stale.Writes[0].EffectsRevision == proof.EffectsRevision {
		t.Fatalf("stale directory evidence accepted: %v", err)
	}
	if claims := nodeBehaviorClaims(t, f, run.identity.TurnID); len(claims) == 0 {
		t.Fatal("stale directory proof released a claim")
	}
	if err := os.Remove(external); err != nil {
		t.Fatal(err)
	}
	if result, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, attempt, request, key("settle exact tree")); err != nil || result.AuditID == "" {
		t.Fatalf("exact directory evidence failed reconciliation: %+v %v", result, err)
	}
	if claims := nodeBehaviorClaims(t, f, run.identity.TurnID); len(claims) != 0 {
		t.Fatalf("exact directory proof retained claim: %+v", claims)
	}
	settled, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
	if err != nil || len(settled.Operations) != 1 || settled.Operations[0].Outcome != domain.OperationDone ||
		len(settled.Operations[0].Effects) != 3 || settled.Operations[0].Effects[0].Observed == nil {
		t.Fatalf("grouped receipt did not persist in SQLite: %+v %v", settled.Operations, err)
	}
}
