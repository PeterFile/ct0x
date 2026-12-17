package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
	"agentworkspace/internal/workspacefs"
)

func claimDirectory(t *testing.T, path string) workspacefs.NativeInventoryRoot {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := localNodeRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	return workspacefs.NativeInventoryRoot{Path: dir.Path, ResourceKey: dir.ResourceKey}
}

func viewClaimTurns(t *testing.T, db *store.Store, source workspacefs.NativeInventoryRoot, remote bool) []domain.Turn {
	t.Helper()
	var turns []domain.Turn
	if err := db.Update(t.Context(), func(tx domain.Transaction) error {
		ws, err := tx.Workspace()
		if err != nil {
			return err
		}
		node, err := tx.DefaultExecutionNode()
		if err != nil {
			return err
		}
		if remote {
			node = "remote"
			if err := tx.InsertExecutionNode(node); err != nil {
				return err
			}
		}
		scope := domain.Scope{ProjectID: newID(), ChannelID: newID()}
		if err := tx.InsertProject(domain.Project{ID: scope.ProjectID, WorkspaceID: ws.ID, NodeID: node, CreatedAt: now(),
			ProjectInput: domain.ProjectInput{Name: "项目", RootPath: source.Path}, RootResourceKey: source.ResourceKey}); err != nil {
			return err
		}
		if err := tx.InsertChannel(domain.Channel{ID: scope.ChannelID, ProjectID: scope.ProjectID, CreatedAt: now(),
			ChannelInput: domain.ChannelInput{Name: "频道"}}); err != nil {
			return err
		}
		msg, err := tx.InsertMessage(quotedMessage(scope, domain.LocalUser, domain.SourceUser, "各自检查", domain.Message{}))
		if err != nil {
			return err
		}
		for _, name := range []string{"甲", "乙"} {
			member, err := saveMember(tx, scope, "", domain.LocalUser, domain.MemberInput{Name: name, ProviderID: "test"}, "", domain.ManualJoin)
			if err != nil {
				return err
			}
			turn := domain.Turn{ID: newID(), Scope: scope, DeliveryID: newID(), WakeupID: newID(), ClaimToken: string(newID()),
				MemberID: member.ID, State: domain.RunStarting, CreatedAt: now(), UpdatedAt: now()}
			if err := tx.InsertDelivery(domain.Delivery{ID: turn.DeliveryID, Scope: scope, MessageID: msg.ID, RecipientMemberID: member.ID,
				State: domain.DeliveryQueued, CreatedAt: now()}); err != nil {
				return err
			}
			if err := tx.SaveWakeup(domain.Wakeup{ID: turn.WakeupID, Scope: scope, DeliveryID: turn.DeliveryID, MemberID: member.ID,
				Reason: "message", State: domain.WakeupClaimed, CreatedAt: now(), UpdatedAt: now()}); err != nil {
				return err
			}
			if err := tx.InsertTurn(turn); err != nil {
				return err
			}
			turns = append(turns, turn)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return turns
}

func TestProjectViewClaims(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := claimDirectory(t, t.TempDir())
	a, b := claimDirectory(t, t.TempDir()), claimDirectory(t, t.TempDir())
	turns := viewClaimTurns(t, db, source, false)
	other := viewClaimTurns(t, db, source, false)[0]
	remote := viewClaimTurns(t, db, source, true)[0]
	claim := func(turn domain.Turn, dir workspacefs.NativeInventoryRoot, want error) {
		t.Helper()
		err := db.Update(t.Context(), func(tx domain.Transaction) error {
			return claimProjectView(tx, turn, dir)
		})
		if !errors.Is(err, want) {
			t.Fatalf("目录 %s 的占用结果 = %v，期望 %v", dir.Path, err, want)
		}
	}
	claim(remote, a, domain.PreconditionFailed)
	stale := turns[0]
	stale.ClaimToken = "old-claim"
	claim(stale, a, domain.PreconditionFailed)
	claim(turns[0], source, domain.Conflict)
	nested := claimDirectory(t, filepath.Join(source.Path, "nested"))
	claim(turns[0], nested, domain.Conflict)
	claim(turns[0], workspacefs.NativeInventoryRoot{Path: source.Path, ResourceKey: a.ResourceKey}, domain.PreconditionFailed)
	claim(turns[0], a, nil)
	claim(turns[0], b, domain.Conflict)
	claim(turns[1], a, domain.Conflict)
	claim(turns[1], claimDirectory(t, filepath.Join(a.Path, "nested")), domain.Conflict)
	claim(other, b, domain.Conflict)
	claim(turns[1], b, nil)

	check := func(turn domain.Turn, work workspacefs.NativeInventoryRoot, count int) {
		t.Helper()
		if err := db.View(t.Context(), func(r domain.Reader) error {
			claims, err := r.Claims(turn.ID)
			if err != nil || len(claims) != 1 || claims[0].Key != work.ResourceKey {
				t.Fatalf("副本占用有误 %+v %v", claims, err)
			}
			roots, err := r.AllClaimedExecutionRoots()
			if err != nil || len(roots) != count {
				t.Fatalf("目录范围有误 %+v %v", roots, err)
			}
			var shared, exclusive bool
			for _, root := range roots {
				if root.TurnID == turn.ID && root.MemberID == turn.MemberID && root.SourceRootID == turn.ProjectID {
					if root.SharedSource {
						shared = root.ResourceKey == source.ResourceKey && root.ResolvedRoot == source.Path
					} else {
						exclusive = root.ResourceKey == work.ResourceKey && root.ResolvedRoot == work.Path
					}
				}
			}
			if !shared || !exclusive {
				t.Fatalf("占用与来源不匹配 %+v", roots)
			}
			for _, dir := range []workspacefs.NativeInventoryRoot{source, nested, work} {
				err := rejectOverlappingClaims(r, nil, []domain.ProjectRoot{{NodeID: claims[0].NodeID, ResourceKey: dir.ResourceKey, ResolvedRoot: dir.Path}})
				if !errors.Is(err, domain.Conflict) {
					t.Fatalf("没有阻止直接写入 %s %v", dir.Path, err)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(turns[0], a, 4)
	transition := func(turn domain.Turn, state domain.RunState) {
		t.Helper()
		turn.State = state
		if err := db.Update(t.Context(), func(tx domain.Transaction) error {
			if err := tx.UpdateTurn(turn, turn.ClaimToken); err != nil {
				return err
			}
			if err := tx.ReleaseClaims(turn.ID); err != nil {
				return err
			}
			return tx.ReleaseClaims(turn.ID)
		}); err != nil {
			t.Fatal(err)
		}
	}
	transition(turns[0], domain.RunCancelRequested)
	check(turns[0], a, 4)
	transition(turns[0], domain.RunUnknown)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check(turns[0], a, 4)
	transition(turns[0], domain.RunAbortedAfterCrash)
	check(turns[1], b, 2)
	transition(turns[1], domain.RunNotStarted)
	claim(other, a, nil)
	check(other, a, 2)
}

func TestProjectViewWaitsForDirectClaim(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source, work := claimDirectory(t, t.TempDir()), claimDirectory(t, t.TempDir())
	turns := viewClaimTurns(t, db, source, false)
	if err := db.Update(t.Context(), func(tx domain.Transaction) error {
		node, err := tx.DefaultExecutionNode()
		if err != nil {
			return err
		}
		first := turns[0]
		if err := tx.InsertClaim(domain.ResourceClaim{TurnID: first.ID, Scope: first.Scope, MemberID: first.MemberID,
			Key: source.ResourceKey, CreatedAt: first.CreatedAt}); err != nil {
			return err
		}
		return tx.InsertTurnExecutionRoot(domain.TurnExecutionRoot{TurnID: first.ID, NodeID: node, Scope: first.Scope,
			MemberID: first.MemberID, ResourceKey: source.ResourceKey, SourceRootID: first.ProjectID,
			ResolvedRoot: source.Path, CreatedAt: first.CreatedAt})
	}); err != nil {
		t.Fatal(err)
	}
	err = db.Update(t.Context(), func(tx domain.Transaction) error {
		return claimProjectView(tx, turns[1], work)
	})
	if !errors.Is(err, domain.Conflict) {
		t.Fatalf("原目录已有独占写入，副本认领结果 = %v", err)
	}
}

func TestProjectViewRefusesReplacedRoots(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source, work := claimDirectory(t, t.TempDir()), claimDirectory(t, t.TempDir())
	turn := viewClaimTurns(t, db, source, false)[0]
	for _, dir := range []workspacefs.NativeInventoryRoot{work, source} {
		if err := os.Rename(dir.Path, dir.Path+".old"); err != nil {
			t.Fatal(err)
		}
		claimDirectory(t, dir.Path)
		err := db.Update(t.Context(), func(tx domain.Transaction) error {
			return claimProjectView(tx, turn, work)
		})
		if !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("目录替换后仍可认领 %s %v", dir.Path, err)
		}
		if err := os.Remove(dir.Path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir.Path+".old", dir.Path); err != nil {
			t.Fatal(err)
		}
	}
}
