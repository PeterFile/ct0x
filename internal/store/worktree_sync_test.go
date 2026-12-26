package store

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestWorktreeSyncKeepsOneCurrentPerRepository(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.(repository).exec(`INSERT INTO tasks(id,project_id,channel_id,title,assignee_member_id,created_at) VALUES('task','p','c','同步','owner','1')`))
		a := domain.Attempt{ID: "run", ProjectID: "p", ChannelID: "c", TaskID: "task", TaskRevision: 1, ActorID: domain.LocalUser, State: domain.RunSucceeded,
			Worktree: &domain.Worktree{Path: "/old", BaseCommit: "initial", State: domain.WorktreeActive}, CreatedAt: f.at, UpdatedAt: f.at}
		requireOK(t, tx.SaveAttempt(a))
		requireOK(t, tx.(repository).exec(`
			INSERT INTO task_repositories(task_id,project_id,channel_id,repository_id,position,node_id,name,root_path,resource_key,git_common_path,git_common_key)
				SELECT 'task','p','c','p',0,node_id,'primary','/source','key-a','/source/.git','git-a' FROM projects WHERE id='p'
				UNION ALL SELECT 'task','p','c','other',1,node_id,'extra','/second','key-b','/second/.git','git-b' FROM projects WHERE id='p';
			INSERT INTO repository_worktrees(tree_id,owner_attempt_id,task_id,project_id,channel_id,task_revision,repository_id,path,base_commit,state)
				VALUES('run','run','task','p','c',1,'p','/old','initial','active'),
					('extra','run','task','p','c',1,'other','/second-old','initial','active');`))
		insert := func(repo, origin, prior, tree domain.ID, rev string) domain.WorktreeSyncRecord {
			t.Helper()
			x := domain.WorktreeSyncRecord{Scope: f.scope, TaskID: a.TaskID, TaskRevision: a.TaskRevision,
				OriginalTreeID: origin, OriginalKey: string(origin), PreviousKey: string(prior), PreviousRevision: rev, SourceKey: "source",
				Merge: domain.WorktreeMergeBinding{Repository: "git", Version: "plan", Parent: "target", Tree: "result"},
				WorktreeSync: domain.WorktreeSync{WorktreeSyncResult: domain.WorktreeSyncResult{
					AttemptID: a.ID, RepositoryID: repo, PreviousTreeID: prior, TreeID: tree, TargetCommit: "target"},
					Status: domain.WorktreeSyncPending, Worktree: domain.Worktree{Path: "/" + string(tree), BaseCommit: "target", State: domain.WorktreeActive}}}
			requireOK(t, tx.InsertWorktreeSync(x))
			if err := tx.ActivateWorktreeSync(x, "proof"); !errors.Is(err, domain.Conflict) {
				t.Fatalf("activated unbound worktree: %v", err)
			}
			requireOK(t, tx.BindWorktreeSync("p", tree, string(tree)))
			x.RootKey = string(tree)
			if err := tx.BindWorktreeSync("p", tree, "other"); !errors.Is(err, domain.Conflict) {
				t.Fatalf("rebound candidate: %v", err)
			}
			stored, err := tx.WorktreeSync("p", tree)
			requireOK(t, err)
			if stored != x {
				t.Fatalf("changed binding: %+v", stored)
			}
			if _, err := tx.WorktreeSync("other", tree); !errors.Is(err, domain.NotFound) {
				t.Fatalf("other project read candidate: %v", err)
			}
			return x
		}
		first := insert("p", "run", "run", "a", "before")
		competing := first
		competing.TreeID, competing.Worktree.Path = "rival", "/rival"
		if err := tx.InsertWorktreeSync(competing); !errors.Is(err, domain.Conflict) {
			t.Fatalf("competing sync allowed: %v", err)
		}
		wrongRepo := competing
		wrongRepo.RepositoryID = "other"
		if err := tx.InsertWorktreeSync(wrongRepo); !errors.Is(err, domain.Conflict) {
			t.Fatalf("mixed repositories: %v", err)
		}
		other := insert("other", "extra", "extra", "b", "else")
		busy, err := tx.ScopeBusy(f.scope)
		requireOK(t, err)
		if !busy {
			t.Fatal("pending sync did not protect scope")
		}
		requireOK(t, tx.ActivateWorktreeSync(first, "ra"))
		requireOK(t, tx.ActivateWorktreeSync(other, "rb"))
		next := insert("p", "run", "a", "c", "ra")
		forged := next
		forged.Merge.Tree = "tampered"
		if err := tx.ActivateWorktreeSync(forged, "rc"); !errors.Is(err, domain.Conflict) {
			t.Fatalf("changed proof accepted: %v", err)
		}
		requireOK(t, tx.ActivateWorktreeSync(next, "rc"))
		if err := tx.InsertWorktreeSync(competing); !errors.Is(err, domain.Conflict) {
			t.Fatalf("stale original accepted: %v", err)
		}
		requireOK(t, tx.ReleaseWorktreeSync("p", "c"))
		busy, err = tx.ScopeBusy(f.scope)
		requireOK(t, err)
		if busy {
			t.Fatal("finalized sync blocked archival")
		}
		owner, err := tx.Attempt("p", "run")
		requireOK(t, err)
		if *owner.Worktree != *a.Worktree || len(owner.WorktreeSyncs) != 3 || owner.WorktreeSyncs[0].Status != domain.WorktreeSyncSuperseded ||
			owner.WorktreeSyncs[1].Status != domain.WorktreeSyncCurrent || owner.WorktreeSyncs[2].Status != domain.WorktreeSyncCurrent ||
			owner.WorktreeSyncs[2].Worktree.State != domain.WorktreeReleased || owner.WorktreeSyncs[2].Revision != "rc" {
			t.Fatalf("lost worktree history: %+v", owner)
		}
		for _, tree := range owner.RepositoryWorktrees {
			part := owner
			part.Worktree = tree.Worktree
			requireOK(t, tx.ReleaseRepositoryWorktree(part, tree.ID))
		}
		a.Worktree.State = domain.WorktreeReleased
		requireOK(t, tx.SaveAttempt(a))
		requireOK(t, tx.ReleaseWorktreeSync("p", "b"))
		event := domain.AuditEvent{ID: "purge", Scope: f.scope, ActorID: domain.LocalUser, Type: "scope_hard_deleted",
			EntityType: "channel", EntityID: "c", CreatedAt: f.at, Payload: []byte(`{}`)}
		if err := tx.PurgeScope(event, "c"); !errors.Is(err, domain.Conflict) {
			t.Fatalf("purged active superseded tree: %v", err)
		}
		requireOK(t, tx.ReleaseWorktreeSync("p", "a"))
		key := domain.IdempotencyRecord{Operation: "sync_worktree:a", ActorID: domain.LocalUser, ScopeID: "p",
			Key: "once", PayloadSHA256: strings.Repeat("a", 64), RecordID: "c", CreatedAt: f.at, Result: []byte(`{"tree_id":"c"}`)}
		_, err = tx.ReserveIdempotency(key)
		requireOK(t, err)
		requireOK(t, tx.CompleteIdempotency(key))
		requireOK(t, tx.PurgeScope(event, "c"))
		if _, err := tx.WorktreeSync("p", "c"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("sync survived purge: %v", err)
		}
		if _, err := tx.Idempotency(key); !errors.Is(err, domain.NotFound) {
			t.Fatalf("sync replay survived purge: %v", err)
		}
		return nil
	}))
}
