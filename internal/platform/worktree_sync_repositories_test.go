package platform_test

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestWorktreeSyncSelectedRepository(t *testing.T) {
	for _, mode := range []string{"apply", "continue"} {
		t.Run(mode, func(t *testing.T) {
			f, extra := simulatedRepositoryTask(t, domain.BoundaryEnforced)
			b := answerWorkspace{root: extra.RootPath}
			run := f.next(t)
			trees := selectedTrees(t, f, run)
			if len(trees) != 2 {
				t.Fatalf("wrong repository count: %d", len(trees))
			}
			project, id := f.scope.ProjectID, run.identity.AttemptID
			for _, tree := range trees {
				syncWrite(t, tree.Worktree.Path, "draft", tree.Name)
			}
			var q domain.Decision
			if mode == "continue" {
				q = f.ask(t, run, "继续处理附仓吗？")
			}
			f.complete(t, run)
			if mode == "apply" {
				syncWrite(t, f.root, "draft", "user")
				f.git(t, "add", "draft")
				f.git(t, "commit", "-qm", "conflicting change")
			}
			firstHead := f.git(t, "rev-parse", "HEAD")
			b.git(t, "remote", "add", "origin", "https://github.com/fixture/second.git")
			syncWrite(t, b.root, "upstream", "added")
			b.git(t, "add", "upstream")
			b.git(t, "commit", "-qm", "new second baseline")
			syncSecond := func(tree domain.ID, keyName string) domain.WorktreeSyncResult {
				t.Helper()
				review, err := f.s.WorktreeReview(f.ctx, project, tree, domain.WorktreeReviewQuery{})
				if err != nil || !review.SyncPreview || review.ApplyAllowed != (mode == "apply") {
					t.Fatalf("second review: %+v %v", review, err)
				}
				plan, err := f.s.WorktreeThreeWay(f.ctx, project, tree, review.Revision)
				if err != nil || !plan.SyncAllowed || plan.TargetCommit != b.git(t, "rev-parse", "HEAD") {
					t.Fatalf("wrong target: %+v %v", plan, err)
				}
				in := domain.WorktreeSyncInput{Revision: review.Revision, MergeVersion: plan.Version}
				if _, err := f.s.SyncWorktree(f.ctx, project, id, in, key("wrong-"+keyName)); err == nil {
					t.Fatal("other repository accepted confirmation")
				}
				if tree != trees[1].ID {
					failSyncReceipt(t, &f.fixture)
					if _, err := f.s.SyncWorktree(f.ctx, project, tree, in, key(keyName)); !errors.Is(err, domain.Unavailable) {
						t.Fatalf("missing receipt fault: %v", err)
					}
					reopenFixture(t, &f.fixture)
					old, err := f.s.WorktreeReview(f.ctx, project, tree, domain.WorktreeReviewQuery{})
					if err != nil || old.ApplyAllowed || old.SyncPreview {
						t.Fatalf("previous sync still writable: %+v %v", old, err)
					}
					refs, err := f.s.ReferenceFiles(f.ctx, f.scope, f.task.ID, "draft")
					if err != nil || len(refs.Items) != 1 || refs.Items[0].CopyID != trees[0].ID {
						t.Fatalf("unexpected pending file origins: %+v %v", refs, err)
					}
				}
				synced, err := f.s.SyncWorktree(f.ctx, project, tree, in, key(keyName))
				if err != nil || synced.AttemptID != id || synced.RepositoryID != extra.ID || synced.PreviousTreeID != tree || synced.TargetCommit != plan.TargetCommit {
					t.Fatalf("wrong selected receipt: %+v %v", synced, err)
				}
				return synced
			}
			one := syncSecond(trees[1].ID, "sync")
			syncDiscard(t, f, trees[1].ID)
			owner := syncOwner(t, f, id)
			if len(owner.WorktreeSyncs) != 1 || owner.WorktreeSyncs[0].WorktreeSyncResult != one || owner.RepositoryWorktrees[1].Worktree.State != domain.WorktreeReleased ||
				owner.Worktree.State != domain.WorktreeActive || owner.Worktree.Path != trees[0].Worktree.Path {
				t.Fatalf("wrong original owner: %+v", owner)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				a, err := r.WorktreeOwner(project, one.TreeID)
				if err != nil || a.ID != id || len(a.RepositoryWorktrees) != 2 || a.Worktree.Path != trees[0].Worktree.Path {
					t.Fatalf("owner lookup: %+v %v", a, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			refs, err := f.s.ReferenceFiles(f.ctx, f.scope, f.task.ID, "draft")
			if err != nil || len(refs.Items) != 2 || refs.Items[0].CopyID != trees[0].ID || refs.Items[1].CopyID != one.TreeID {
				t.Fatalf("file origins: %+v %v", refs, err)
			}
			target := one.TreeID
			if mode == "continue" {
				f.answer(t, q)
				next := f.next(t)
				current := selectedTrees(t, f, next)
				if len(current) != 2 || current[0].Worktree.BaseCommit != firstHead || current[1].Worktree.BaseCommit != one.TargetCommit {
					t.Fatalf("wrong continuation: %+v", current)
				}
				for i, tree := range current {
					syncFile(t, tree.Worktree.Path, "draft", trees[i].Name)
				}
				syncFile(t, current[1].Worktree.Path, "upstream", "added")
				syncWrite(t, current[1].Worktree.Path, "later", "latest")
				f.complete(t, next)
				rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: next.identity.TurnID})
				if err != nil || len(rows.Items) != 1 || len(rows.Items[0].Files) != 1 || rows.Items[0].Files[0].Path != "later" || rows.Items[0].Files[0].TreeID != current[1].ID {
					t.Fatalf("wrong increment %+v %v", rows, err)
				}
				target = current[1].ID
			} else {
				first, err := f.s.WorktreeReview(f.ctx, project, id, domain.WorktreeReviewQuery{})
				if err != nil {
					t.Fatal(err)
				}
				conflict, err := f.s.WorktreeThreeWay(f.ctx, project, id, first.Revision)
				if err != nil || conflict.State != domain.WorktreeMergeConflict || conflict.SyncAllowed {
					t.Fatalf("first conflict: %+v %v", conflict, err)
				}
				if _, err := f.s.SyncWorktree(f.ctx, project, id, domain.WorktreeSyncInput{Revision: first.Revision, MergeVersion: conflict.Version}, key("conflict")); !errors.Is(err, domain.Conflict) {
					t.Fatalf("conflicted sync: %v", err)
				}
				if _, err := f.s.RemoveProjectRepository(f.ctx, project, extra.ID, key("active")); !errors.Is(err, domain.Conflict) {
					t.Fatalf("unbound active tree %v", err)
				}
				b.git(t, "commit", "--allow-empty", "-qm", "advanced again")
				two := syncSecond(one.TreeID, "again")
				target = two.TreeID
				if _, err := f.s.WorktreePublication(f.ctx, project, one.TreeID, domain.PublicationPush); err == nil {
					t.Fatal("obsolete version still publishable")
				}
				pub, err := f.s.WorktreePublication(f.ctx, project, target, domain.PublicationPush)
				if err != nil || pub.Repository != "fixture/second" || pub.AttemptID != target || pub.Parent != two.TargetCommit {
					t.Fatalf("wrong publication %+v %v", pub, err)
				}
			}
			review, err := f.s.WorktreeReview(f.ctx, project, target, domain.WorktreeReviewQuery{})
			if err != nil || !review.ApplyAllowed {
				t.Fatalf("review %+v %v", review, err)
			}
			in := domain.WorktreeApplyInput{Revision: review.Revision, Author: domain.WorktreeAuthor{Name: "Fixture", Email: "fixture@example.invalid"}}
			for range 2 {
				if _, err := f.s.ApplyWorktree(f.ctx, project, target, in, key("apply")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.s.ReleaseWorktree(f.ctx, project, target, key("release")); err != nil {
				t.Fatal(err)
			}
			if f.git(t, "rev-parse", "HEAD") != firstHead {
				t.Fatal("first repository changed")
			}
			syncFile(t, trees[0].Worktree.Path, "draft", trees[0].Name)
			syncFile(t, b.root, "draft", trees[1].Name)
			rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: run.identity.TurnID})
			if err != nil || len(rows.Items) != 1 || len(rows.Items[0].Files) != 2 || rows.Items[0].Continuation != nil {
				t.Fatalf("wrong aggregate %+v %v", rows, err)
			}
			for _, file := range rows.Items[0].Files {
				if file.RepositoryID == extra.ID {
					if file.TreeID != trees[1].ID || file.Continuation == nil || file.Continuation.AttemptID != target || file.Continuation.Application != domain.WorktreeApplicationApplied {
						t.Fatalf("wrong destination: %+v", file)
					}
				} else if file.Continuation != nil || file.Application != "" {
					t.Fatalf("misattributed first repository: %+v", file)
				}
			}
			if mode == "apply" {
				if _, err := f.s.RemoveProjectRepository(f.ctx, project, extra.ID, key("superseded")); !errors.Is(err, domain.Conflict) {
					t.Fatalf("unbound superseded tree %v", err)
				}
				syncDiscard(t, f, one.TreeID)
				if _, err := f.s.RemoveProjectRepository(f.ctx, project, extra.ID, key("removed")); err != nil {
					t.Fatal(err)
				}
				syncFile(t, f.root, "draft", "user")
			}
		})
	}
}

func TestWorktreeSyncRetryAfterAnswer(t *testing.T) {
	f, extra := simulatedRepositoryTask(t, domain.BoundaryEnforced)
	run := f.next(t)
	trees := selectedTrees(t, f, run)
	if len(trees) != 2 || trees[1].RepositoryID != extra.ID {
		t.Fatal("unexpected selection")
	}
	for _, tree := range trees {
		syncWrite(t, tree.Worktree.Path, "draft", tree.Name)
	}
	question := f.ask(t, run, "需要保留两边的草稿吗？")
	f.complete(t, run)
	b := answerWorkspace{root: extra.RootPath}
	syncWrite(t, b.root, "upstream", "new")
	b.git(t, "add", "upstream")
	b.git(t, "commit", "-qm", "new second baseline")
	f.answer(t, question)
	var task domain.TaskDetails
	waitForLaunchTest(t, func() bool {
		var err error
		task, err = f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && task.Status == domain.TaskFailed && task.Startable && task.ActiveAttemptID != run.identity.AttemptID
	})
	failed := syncOwner(t, f, task.ActiveAttemptID)
	if failed.State != domain.RunNotStarted {
		t.Fatalf("unexpected failure: %s", failed.State)
	}
	project, treeID := f.scope.ProjectID, trees[1].ID
	review, err := f.s.WorktreeReview(f.ctx, project, treeID, domain.WorktreeReviewQuery{})
	if err != nil || !review.SyncPreview || review.ApplyAllowed {
		t.Fatalf("cannot sync prior worktree: %v", err)
	}
	plan, err := f.s.WorktreeThreeWay(f.ctx, project, treeID, review.Revision)
	if err != nil || !plan.SyncAllowed || plan.TargetCommit != b.git(t, "rev-parse", "HEAD") {
		t.Fatalf("unverified prior worktree: %v", err)
	}
	in := domain.WorktreeSyncInput{Revision: review.Revision, MergeVersion: plan.Version}
	url := "/api/v1/projects/" + string(project) + "/attempts/" + string(treeID) + "/worktree/sync"
	failSyncReceipt(t, &f.fixture)
	if res := libraryRequest(t, libraryAPI(t, f.fixture), "POST", url, "sync-retry", "", in); res.Code != 503 {
		t.Fatalf("missing receipt fault: HTTP %d", res.Code)
	}
	reopenFixture(t, &f.fixture)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	api := libraryAPI(t, f.fixture)
	restore := func(id domain.ID, key string, expected int) {
		t.Helper()
		res := libraryRequest(t, api, "POST", f.path()+"/restore", key, "", domain.RestoreTaskInput{ActiveAttemptID: id})
		if res.Code != expected {
			t.Fatalf("restore returned %d, want %d", res.Code, expected)
		}
	}
	restore(failed.ID, "pending", 428)
	f.git(t, "commit", "--allow-empty", "-qm", "advance first baseline")
	first, err := f.s.SyncWorktree(f.ctx, project, trees[0].ID, syncPreview(t, f, trees[0].ID, false), key("sync-first"))
	if err != nil {
		t.Fatal(err)
	}
	restore(failed.ID, "pending-with-current", 428)
	result := libraryResponse[domain.WorktreeSyncResult](t, libraryRequest(t, api, "POST", url, "sync-retry", "", in), 200)
	if result.AttemptID != run.identity.AttemptID || result.RepositoryID != extra.ID {
		t.Fatal("wrong predecessor")
	}
	restore(result.AttemptID, "old", 409)
	restore(failed.ID, "retry", 200)
	next := f.next(t)
	current := selectedTrees(t, f, next)
	if len(current) != 2 || current[0].Worktree.BaseCommit != first.TargetCommit || current[1].Worktree.BaseCommit != plan.TargetCommit {
		t.Fatal("lost synchronized baseline")
	}
	for i, tree := range current {
		if tree.RepositoryID != trees[i].RepositoryID || tree.ID == trees[i].ID || tree.ID == result.TreeID {
			t.Fatal("wrong retry tree")
		}
		syncFile(t, tree.Worktree.Path, "draft", trees[i].Name)
		syncFile(t, trees[i].Worktree.Path, "draft", trees[i].Name)
	}
	syncFile(t, current[1].Worktree.Path, "upstream", "new")
	f.complete(t, next)
}
