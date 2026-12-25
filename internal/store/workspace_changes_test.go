package store

import (
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestLatestProjectTurnAndRunChangePatches(t *testing.T) {
	f := newChatChanges(t)
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		if _, err := r.LatestProjectTurn(f.scope.ProjectID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("expected NotFound before turns, got %v", err)
		}
		return nil
	}))

	t1 := f.at
	t2 := f.at.Add(2 * time.Second)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.InsertTurn(domain.Turn{ID: "turn-1", Scope: f.scope, SessionID: "session", MemberID: "owner", DeliveryID: "delivery", WakeupID: "wake", ClaimToken: "c1", State: domain.RunSucceeded, CreatedAt: t1, UpdatedAt: t1}))
		requireOK(t, tx.InsertRunChanges(domain.RunChanges{
			Scope: f.scope, RunID: "turn-1", MemberID: "owner", Source: "native", CreatedAt: t1,
			Files: []domain.FileChange{
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "k1", Path: "a.go", Type: "modify"}, Additions: 2, Deletions: 1, Patch: "@@ -1 +1,2 @@\n a\n+b\n"},
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "k2", Path: "b.go", Type: "add"}, Additions: 1, Patch: "@@ -0,0 +1 @@\n+x\n", Partial: true},
			},
		}))
		return tx.InsertTurn(domain.Turn{ID: "turn-2", Scope: f.scope, SessionID: "session", MemberID: "owner", DeliveryID: "delivery", WakeupID: "wake", ClaimToken: "c2", State: domain.RunSucceeded, CreatedAt: t2, UpdatedAt: t2})
	}))

	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		latest, err := r.LatestProjectTurn(f.scope.ProjectID)
		requireOK(t, err)
		if latest.ID != "turn-2" {
			t.Fatalf("latest turn = %s, want turn-2", latest.ID)
		}
		patches, err := r.RunChangePatches(f.scope.ProjectID, "turn-1")
		requireOK(t, err)
		if len(patches) != 2 || patches["k1"].Patch == "" || patches["k1"].Partial || !patches["k2"].Partial {
			t.Fatalf("unexpected patches: %+v", patches)
		}
		foreign, err := r.RunChangePatches("other-project", "turn-1")
		requireOK(t, err)
		if len(foreign) != 0 {
			t.Fatalf("expected empty patches for foreign project, got %+v", foreign)
		}
		return nil
	}))

	archivedAt := f.at.Add(5 * time.Second)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		ch, err := tx.Channel(f.scope)
		requireOK(t, err)
		ch.ArchivedAt = &archivedAt
		return tx.SaveChannelMetadata(ch)
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		if _, err := r.LatestProjectTurn(f.scope.ProjectID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("archived channel turn should be hidden, got %v", err)
		}
		patches, err := r.RunChangePatches(f.scope.ProjectID, "turn-1")
		requireOK(t, err)
		if len(patches) != 0 {
			t.Fatalf("archived channel patches should be hidden, got %+v", patches)
		}
		return nil
	}))
}
