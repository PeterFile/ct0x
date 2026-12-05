package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTerminalLedgerOpensAnExistingR6AndFencesScopedRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing-r6.db")
	if err := initializeFreshTargetDB(path, SyncFull); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UTC()
	scope := domain.Scope{ProjectID: "terminal-project", ChannelID: "terminal-channel"}
	run := domain.TerminalRun{ID: "run", Scope: scope, ProviderID: "terminal-demo", State: domain.TerminalStarting,
		CreatedAt: at, UpdatedAt: at}
	err = db.Update(t.Context(), func(tx domain.Transaction) error {
		node, err := tx.DefaultExecutionNode()
		if err != nil {
			return err
		}
		project := domain.Project{ID: scope.ProjectID, WorkspaceID: defaultWorkspaceID, NodeID: node,
			ProjectInput: domain.ProjectInput{Name: "原项目", PolicyTier: domain.ChatOnly}, CreatedAt: at}
		if err := tx.InsertProject(project); err != nil {
			return err
		}
		if err := tx.InsertChannel(domain.Channel{ID: scope.ChannelID, ProjectID: scope.ProjectID,
			ChannelInput: domain.ChannelInput{Name: "原频道"}, CreatedAt: at}); err != nil {
			return err
		}
		if err := tx.InsertTerminal(run); err != nil {
			return err
		}
		other := run
		other.ID = "duplicate"
		if err := tx.InsertTerminal(other); !errors.Is(err, domain.Conflict) {
			t.Fatalf("duplicate insert = %v, want conflict", err)
		}
		run.Lease = domain.TerminalLease{Process: domain.ProcessIdentity{PID: 521, PGID: 521, StartedAt: "start", BootID: "boot"}}
		run.State = domain.TerminalUnknown
		if err := tx.UpdateTerminal(run, domain.TerminalStarting, domain.TerminalLease{}); err != nil {
			return err
		}
		if err := tx.UpdateTerminal(run, domain.TerminalStarting, domain.TerminalLease{}); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("stale writer = %v, want precondition failure", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.UserVersion() != TargetUserVersion {
		t.Fatalf("user version changed: %d", reopened.UserVersion())
	}
	if err := reopened.View(t.Context(), func(r domain.Reader) error {
		current, err := r.Terminal(scope, run.ID)
		if err != nil {
			return err
		}
		if current.State != domain.TerminalUnknown || current.Lease != run.Lease {
			t.Fatalf("reopened terminal = %+v", current)
		}
		other := scope
		other.ProjectID = "unauthorized"
		if leaked, err := r.Terminal(other, run.ID); !errors.Is(err, domain.NotFound) || leaked.Lease.Bound() {
			t.Fatalf("cross-project ledger lookup = %+v, %v", leaked, err)
		}
		count, err := r.CountActiveTerminals()
		if err == nil && count != 1 {
			t.Fatalf("unknown terminal occupies %d slots, want one", count)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
