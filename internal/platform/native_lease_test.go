package platform

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

type nativeLeaseTx struct {
	domain.Transaction
	scope  nativeScopeReader
	record *domain.NativeWorkerRecord
	audits []domain.AuditEvent
}

func (tx *nativeLeaseTx) Turn(id domain.ID) (domain.Turn, error) { return tx.scope.Turn(id) }
func (tx *nativeLeaseTx) Wakeup(id domain.ID) (domain.Wakeup, error) {
	return tx.scope.Wakeup(id)
}
func (tx *nativeLeaseTx) Project(id domain.ID) (domain.Project, error) {
	return tx.scope.Project(id)
}
func (tx *nativeLeaseTx) Task(scope domain.Scope, id domain.ID) (domain.TaskDetails, error) {
	return tx.scope.Task(scope, id)
}
func (tx *nativeLeaseTx) Member(scope domain.Scope, id domain.ID) (domain.Member, error) {
	return tx.scope.Member(scope, id)
}
func (tx *nativeLeaseTx) TurnAttempt(id domain.ID) (domain.Attempt, error) {
	return tx.scope.TurnAttempt(id)
}
func (tx *nativeLeaseTx) Policy(scope domain.Scope) (domain.Policy, error) {
	return tx.scope.Policy(scope)
}
func (tx *nativeLeaseTx) Grant(scope domain.Scope, id domain.ID) (domain.WorkspaceGrant, error) {
	return tx.scope.Grant(scope, id)
}
func (tx *nativeLeaseTx) Claims(id domain.ID) ([]domain.ResourceClaim, error) {
	return tx.scope.Claims(id)
}
func (tx *nativeLeaseTx) DirectoryConstraintSources(scope domain.Scope, id domain.ID) ([]domain.ContextFact, error) {
	return tx.scope.DirectoryConstraintSources(scope, id)
}
func (tx *nativeLeaseTx) resolveExecutionRoot(node domain.ExecutionNodeID, path string) (NodeRoot, error) {
	return tx.scope.resolveExecutionRoot(node, path)
}
func (tx *nativeLeaseTx) NativeWorkerRecord(domain.Scope, domain.ID) (domain.NativeWorkerRecord, error) {
	if tx.record == nil {
		return domain.NativeWorkerRecord{}, domain.NotFound
	}
	return *tx.record, nil
}
func (tx *nativeLeaseTx) InsertAudit(event domain.AuditEvent) error {
	tx.audits = append(tx.audits, event)
	return nil
}

func TestArmNativeWorkerValidatesPlatformIdentities(t *testing.T) {
	reader, job := newNativeScopeReader(t)
	scope, err := currentNativeExecutionScope(reader, job)
	if err != nil {
		t.Fatal(err)
	}
	baseline := domain.NativeInventoryReference{SHA256: strings.Repeat("a", 64), Size: 1}
	linuxID := domain.NativeWorkerIdentity{
		PID: 100, BootID: "boot", StartedAt: "start",
		PIDNamespace: "pid:1", NetworkNamespace: "net:2", LandlockABI: 4,
	}
	darwinID := domain.NativeWorkerIdentity{
		PID: 100, PGID: 100, BootID: "boot", StartedAt: "start",
		Sandbox: "darwin-seatbelt",
	}

	for _, tc := range []struct {
		name string
		id   domain.NativeWorkerIdentity
		want error
	}{
		{name: "valid-linux", id: linuxID},
		{name: "valid-darwin-seatbelt", id: darwinID},
		{
			name: "darwin-pgid-mismatch",
			id: func() domain.NativeWorkerIdentity {
				x := darwinID
				x.PGID = 101
				return x
			}(),
			want: domain.PreconditionFailed,
		},
		{
			name: "darwin-nonzero-landlock",
			id: func() domain.NativeWorkerIdentity {
				x := darwinID
				x.LandlockABI = 4
				return x
			}(),
			want: domain.PreconditionFailed,
		},
		{
			name: "darwin-with-namespaces",
			id: func() domain.NativeWorkerIdentity {
				x := darwinID
				x.PIDNamespace = "pid:1"
				return x
			}(),
			want: domain.PreconditionFailed,
		},
		{
			name: "linux-low-landlock",
			id: func() domain.NativeWorkerIdentity {
				x := linuxID
				x.LandlockABI = 3
				return x
			}(),
			want: domain.PreconditionFailed,
		},
		{
			name: "linux-nonzero-pgid",
			id: func() domain.NativeWorkerIdentity {
				x := linuxID
				x.PGID = 100
				return x
			}(),
			want: domain.PreconditionFailed,
		},
		{
			name: "unknown-sandbox",
			id: func() domain.NativeWorkerIdentity {
				x := darwinID
				x.Sandbox = "custom"
				return x
			}(),
			want: domain.PreconditionFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &nativeLeaseTx{scope: reader}
			lease := domain.NativeWorkerLease{ScopeHash: scope.Fingerprint(), Worker: tc.id}
			err := armNativeWorker(tx, job, scope, lease, baseline, nil)
			if !errors.Is(err, tc.want) {
				t.Fatalf("armNativeWorker error = %v, want %v", err, tc.want)
			}
			wantAudits := 1
			if tc.want != nil {
				wantAudits = 0
			}
			if len(tx.audits) != wantAudits {
				t.Fatalf("audits = %d, want %d", len(tx.audits), wantAudits)
			}
		})
	}
	if err := (&nativeLeaseTx{scope: reader}).InsertAudit(domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	_ = context.Background()
}
