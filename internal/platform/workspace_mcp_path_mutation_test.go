package platform_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestWorkspaceMCPRenameReconcilesBothEndpointsAndOriginalInode(t *testing.T) {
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
	owner := f.member(t, "移动工作区文件", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, root)
	run, finish := startWorkspaceMCPWriteRun(t, f, task.ID)
	api := libraryAPI(t, f)
	token := run.request.MCPToken

	original := []byte{0xff, 1, 0, 2}
	const source, target = "source.bin", "nested/target.bin"
	if err := os.Mkdir(filepath.Join(root, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, source), original, 0640); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(filepath.Join(root, source))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "occupied"), []byte("occupant"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "ungranted")); err != nil {
		t.Fatal(err)
	}
	readRevision := func(name string) string {
		t.Helper()
		chunk, err := policyMCP[domain.ToolReadArtifactResult](t, api, token, domain.ToolReadArtifact,
			domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: name})
		if err != nil || chunk.Revision == "" {
			t.Fatalf("could not read revision of %s: %v", name, err)
		}
		return chunk.Revision
	}
	move := domain.ToolRenameWorkspaceFileInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "move-original"}, WriteGrantID: grant.ID, Path: source, Revision: readRevision(source),
		Destination: target}
	callMove := func(in domain.ToolRenameWorkspaceFileInput) (domain.ToolRenameWorkspaceFileResult, error) {
		return policyMCP[domain.ToolRenameWorkspaceFileResult](t, api, token, domain.ToolRenameWorkspaceFile, in)
	}
	for _, tc := range []struct {
		path string
		want domain.Code
	}{{"occupied", domain.Conflict}, {"ungranted/copy.bin", domain.Forbidden}} {
		denied := move
		denied.Destination, denied.IdempotencyKey = tc.path, "denied-"+tc.path
		if out, err := callMove(denied); !errors.Is(err, tc.want) || out.OperationID != "" {
			t.Fatalf("rename to %s = %+v %v, want %v", tc.path, out, err, tc.want)
		}
	}
	if got, err := os.ReadFile(filepath.Join(root, "occupied")); err != nil || string(got) != "occupant" {
		t.Fatalf("occupied destination changed: %q %v", got, err)
	}
	moved, err := callMove(move)
	if err != nil || moved.OperationID == "" || moved.Destination != target || moved.SHA256 != key(string(original)).PayloadSHA256 {
		t.Fatalf("rename result = %+v %v", moved, err)
	}
	if found, err := os.Stat(filepath.Join(root, target)); err != nil || !os.SameFile(before, found) {
		t.Fatalf("rename replaced the source inode: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, source)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rename left the old path: %v", err)
	}
	if again, err := callMove(move); err != nil || again != moved {
		t.Fatalf("rename replay = %+v %v", again, err)
	}

	const final = "final.bin"
	moveAgain := domain.ToolRenameWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "move-original-receipt-lost"},
		WriteGrantID: grant.ID, Path: target, Revision: readRevision(target), Destination: final}
	receipts.fail.Store(true)
	for _, want := range []domain.Code{domain.Unavailable, domain.PreconditionRequired} {
		result, err := callMove(moveAgain)
		if !errors.Is(err, want) || result.OperationID != "" {
			t.Fatalf("rename without receipt = %+v %v, want %v", result, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, target)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rename left the old public path: %v", err)
	}
	if found, err := os.Stat(filepath.Join(root, final)); err != nil || !os.SameFile(before, found) {
		t.Fatalf("rename after receipt loss replaced the source inode: %v", err)
	}
	if kept, err := os.ReadFile(filepath.Join(config.DataDir, "blobs", moved.SHA256)); err != nil || !bytes.Equal(kept, original) {
		t.Fatalf("original bytes were not retained: %x %v", kept, err)
	}
	finish()
	awaitWorkspaceMCPWriteState(t, f, run.identity.TurnID, domain.RunUnknown)
	f.p.inspect.Store(domain.ProcessAbsent)
	request := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	_, err = f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, run.identity.AttemptID, request, key("review rename"))
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || len(problem.Writes) != 1 {
		t.Fatalf("rename preimage did not require reconciliation: %+v %v", problem, err)
	}
	proof := problem.Writes[0]
	if proof.EffectsIncomplete || proof.EffectsRevision == "" || proof.ObservedExists || !proof.PreimageExists ||
		proof.PreimageHash != moved.SHA256 || len(proof.Effects) != 2 || proof.Effects[1].Path != final ||
		proof.Effects[1].Observed == nil || proof.Effects[1].Observed.SHA256 != moved.SHA256 {
		t.Fatalf("rename proof did not include both endpoints and the original inode: %+v", proof)
	}
	request.Mode = domain.ReconcileConfirmedWrite
	request.Confirmations = []domain.ReconcileHash{{OperationID: proof.OperationID, PreimageExists: true,
		PreimageHash: proof.PreimageHash, EffectsRevision: proof.EffectsRevision}}
	if err := os.WriteFile(filepath.Join(root, target), original, 0640); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, run.identity.AttemptID, request, key("reject mixed rename proof"))
	var mixed domain.Problem
	if !errors.As(err, &mixed) || mixed.Code != domain.PreconditionRequired || len(mixed.Writes) != 1 || !mixed.Writes[0].EffectsIncomplete {
		t.Fatalf("third filesystem state was accepted: %+v %v", mixed, err)
	}
	if claims := nodeBehaviorClaims(t, f, run.identity.TurnID); len(claims) == 0 {
		t.Fatal("mixed observation released the claim")
	}
	if err := os.Remove(filepath.Join(root, target)); err != nil {
		t.Fatal(err)
	}
	if result, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, run.identity.AttemptID, request, key("confirm renamed inode")); err != nil || result.AuditID == "" {
		t.Fatalf("confirmed rename = %+v %v", result, err)
	}
	settled, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
	if err != nil || len(settled.Operations) != 2 || settled.Operations[1].Kind != "rename" ||
		settled.Operations[1].Outcome != domain.OperationDone || len(settled.Operations[1].FileMovePlan) == 0 {
		t.Fatalf("SQLite lost the recovered rename receipt: %+v %v", settled.Operations, err)
	}
	if claims := nodeBehaviorClaims(t, f, run.identity.TurnID); len(claims) != 0 {
		t.Fatalf("confirmed rename retained claim: %+v", claims)
	}
}
