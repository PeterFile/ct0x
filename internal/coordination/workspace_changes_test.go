package coordination

import (
	"context"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorkspaceChangesNonGitLifecycleAndRevert(t *testing.T) {
	bus := NewEvents()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	updates, err := bus.SubscribeWorkspaceChanges(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	otherUpdates, err := bus.SubscribeWorkspaceChanges(ctx, "p2")
	if err != nil {
		t.Fatal(err)
	}
	waitUpdate := func() {
		t.Helper()
		select {
		case <-updates:
		case <-time.After(time.Second):
			t.Fatal("expected workspace changes notification")
		}
	}

	bus.StartWorkspaceChanges("p1", "t1", "m1", "编码", false, "", nil)
	waitUpdate()
	snap, ok := bus.WorkspaceChangesSnapshot("p1")
	if !ok || !snap.Live || snap.IsGit || snap.TurnID != "t1" || snap.Files == nil || len(snap.Files) != 0 || snap.Sequence != 1 {
		t.Fatalf("bad initial non-git snapshot: %+v ok=%t", snap, ok)
	}

	bus.UpdateWorkspaceChanges("p1", "t1", []domain.WorkspaceFileChange{
		{Key: "k1", Path: "a.go", Action: domain.LiveChangeCreated, Additions: 5},
		{Key: "k2", Path: "b.go", Action: domain.LiveChangeEdited, Additions: 2, Deletions: 1},
	}, "", false)
	waitUpdate()
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if len(snap.Files) != 2 || snap.Files[0].Path != "a.go" || snap.Files[0].Action != domain.LiveChangeCreating ||
		snap.Files[1].Path != "b.go" || snap.Files[1].Action != domain.LiveChangeEditing {
		t.Fatalf("bad tick 1: %+v", snap.Files)
	}

	bus.UpdateWorkspaceChanges("p1", "t1", []domain.WorkspaceFileChange{
		{Key: "k1", Path: "a.go", Action: domain.LiveChangeCreated, Additions: 5},
		{Key: "k2", Path: "b.go", Action: domain.LiveChangeEdited, Additions: 4, Deletions: 1},
		{Key: "k3", Path: "c.go", Action: domain.LiveChangeDeleted, Deletions: 3},
	}, "", false)
	waitUpdate()
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if len(snap.Files) != 3 || snap.Files[0].Action != domain.LiveChangeCreated ||
		snap.Files[1].Action != domain.LiveChangeEditing || snap.Files[2].Action != domain.LiveChangeDeleting {
		t.Fatalf("bad tick 2: %+v", snap.Files)
	}

	bus.UpdateWorkspaceChanges("p1", "t1", []domain.WorkspaceFileChange{
		{Key: "k2", Path: "b.go", Action: domain.LiveChangeEdited, Additions: 4, Deletions: 1},
		{Key: "k3", Path: "c.go", Action: domain.LiveChangeDeleted, Deletions: 3},
	}, "/repo/b.go", false)
	waitUpdate()
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if len(snap.Files) != 3 ||
		snap.Files[0].Path != "a.go" || snap.Files[0].Action != domain.LiveChangeReverted || snap.Files[0].Additions != 5 || snap.Files[0].Deletions != 0 ||
		snap.Files[1].Path != "b.go" || snap.Files[1].Action != domain.LiveChangeEditing ||
		snap.Files[2].Path != "c.go" || snap.Files[2].Action != domain.LiveChangeDeleted {
		t.Fatalf("bad revert/hint tick: %+v", snap.Files)
	}

	bus.FinishWorkspaceChanges("p1", "t1", false, "", []domain.WorkspaceFileChange{
		{Key: "k2", Path: "b.go", Action: domain.LiveChangeEdited, Additions: 4, Deletions: 1},
		{Key: "k3", Path: "c.go", Action: domain.LiveChangeDeleted, Deletions: 3},
	}, false)
	waitUpdate()
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if snap.Live || len(snap.Files) != 3 ||
		snap.Files[0].Action != domain.LiveChangeReverted || snap.Files[0].Additions != 5 ||
		snap.Files[1].Action != domain.LiveChangeEdited ||
		snap.Files[2].Action != domain.LiveChangeDeleted {
		t.Fatalf("bad finish snapshot: %+v", snap)
	}
	seqAfterT1 := snap.Sequence

	bus.StartWorkspaceChanges("p1", "t2", "m1", "编码", false, "", nil)
	waitUpdate()
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if !snap.Live || snap.TurnID != "t2" || len(snap.Files) != 0 || snap.Sequence <= seqAfterT1 {
		t.Fatalf("new non-git turn should discard previous turn files: %+v", snap)
	}

	select {
	case <-otherUpdates:
		t.Fatal("foreign project subscriber received update")
	default:
	}
}

func TestWorkspaceChangesGitBaselineAndClear(t *testing.T) {
	bus := NewEvents()
	baseline := []domain.WorkspaceFileChange{
		{Key: "d1", Path: "dirty.go", Action: domain.LiveChangeEdited, Additions: 2, Deletions: 1},
		{Key: "u1", Path: "untouched.go", Action: domain.LiveChangeEdited, Additions: 1},
	}
	bus.StartWorkspaceChanges("p1", "t1", "m1", "编码", true, "main", baseline)
	snap, ok := bus.WorkspaceChangesSnapshot("p1")
	if !ok || !snap.IsGit || snap.Branch != "main" || len(snap.Files) != 2 || snap.Files[0].Action != domain.LiveChangeEdited {
		t.Fatalf("bad git baseline: %+v", snap)
	}

	bus.UpdateWorkspaceChanges("p1", "t1", []domain.WorkspaceFileChange{
		{Key: "d1", Path: "dirty.go", Action: domain.LiveChangeEdited, Additions: 4, Deletions: 1},
		{Key: "n1", Path: "new.go", Action: domain.LiveChangeCreated, Additions: 3},
	}, "", false)
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if len(snap.Files) != 2 || snap.Files[0].Path != "dirty.go" || snap.Files[0].Action != domain.LiveChangeEditing ||
		snap.Files[1].Path != "new.go" || snap.Files[1].Action != domain.LiveChangeCreating ||
		snap.Files[0].RunID != "" || snap.Files[1].RunID != "" {
		t.Fatalf("untouched baseline should drop while touched baseline edits: %+v", snap.Files)
	}

	bus.UpdateWorkspaceChanges("p1", "t1", []domain.WorkspaceFileChange{
		{Key: "n1", Path: "new.go", Action: domain.LiveChangeCreated, Additions: 3},
	}, "", false)
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if len(snap.Files) != 2 || snap.Files[0].Path != "dirty.go" || snap.Files[0].Action != domain.LiveChangeReverted ||
		snap.Files[0].Additions != 4 || snap.Files[0].Deletions != 1 {
		t.Fatalf("reverted touched baseline should remain with prior counts: %+v", snap.Files)
	}

	bus.UpdateWorkspaceChanges("p1", "stale-turn", []domain.WorkspaceFileChange{
		{Key: "x", Path: "stale.go", Action: domain.LiveChangeCreated, Additions: 1},
	}, "", false)
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if len(snap.Files) != 2 {
		t.Fatalf("stale turn update should be ignored: %+v", snap.Files)
	}

	bus.FinishWorkspaceChanges("p1", "t1", true, "main", []domain.WorkspaceFileChange{
		{Key: "n1", Path: "new.go", Action: domain.LiveChangeCreated, Additions: 3},
	}, false)
	snap, _ = bus.WorkspaceChangesSnapshot("p1")
	if snap.Live || len(snap.Files) != 2 || snap.Files[0].Action != domain.LiveChangeReverted || snap.Files[1].Action != domain.LiveChangeCreated ||
		snap.Files[0].RunID != "" || snap.Files[1].RunID != "" {
		t.Fatalf("bad git finish: %+v", snap)
	}

	bus.ClearWorkspaceChanges("p1")
	if _, ok := bus.WorkspaceChangesSnapshot("p1"); ok {
		t.Fatal("expected snapshot cleared")
	}
}

func TestWorkspaceChangesSeparateRepositoryFiles(t *testing.T) {
	bus := NewEvents()
	bus.StartWorkspaceChanges("project", "run", "member", "小林", false, "", nil)
	files := []domain.WorkspaceFileChange{
		{Key: "one", TreeID: "attempt", RepositoryID: "api", RepositoryName: "接口仓", Path: "shared.txt", Action: domain.LiveChangeEdited, Additions: 1},
		{Key: "two", TreeID: "second", RepositoryID: "web", RepositoryName: "网页仓", Path: "shared.txt", Action: domain.LiveChangeEdited, Additions: 2},
	}
	bus.UpdateWorkspaceChanges("project", "run", files, "", false)
	if snap, _ := bus.WorkspaceChangesSnapshot("project"); len(snap.Files) != 2 || snap.Files[0].Key != "one" || snap.Files[1].Key != "two" {
		t.Errorf("live workspace collapsed repositories: %+v", snap)
	}
	bus.FinishWorkspaceChanges("project", "run", false, "", files, false)
	snap, _ := bus.WorkspaceChangesSnapshot("project")
	if snap.Live || len(snap.Files) != 2 || snap.Files[0].Key != "one" || snap.Files[1].Key != "two" || snap.Files[1].RunID != "run" {
		t.Errorf("settled workspace collapsed repositories: %+v", snap)
	}
}
