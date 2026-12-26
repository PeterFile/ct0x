package platform_test

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSelectedTaskIndependentCleanup(t *testing.T) {
	f, extra := simulatedRepositoryTask(t, domain.BoundaryEnforced)
	run := f.next(t)
	trees := selectedTrees(t, f, run)
	pid := f.scope.ProjectID
	for i, tree := range trees {
		writeProjectFile(t, tree.Worktree.Path, "draft", tree.Name)
		root := f.root
		if i == 1 {
			root = extra.RootPath
		}
		repo := answerWorkspace{root: root}
		repo.git(t, "remote", "add", "origin", []string{"https://github.com/fixture/first.git", "https://github.com/fixture/second.git"}[i])
	}
	f.complete(t, run)
	views := make([]domain.PublicationView, 2)
	for i, tree := range trees {
		p, err := f.s.WorktreePublication(f.ctx, pid, tree.ID, domain.PublicationPush)
		if err != nil || p.AttemptID != tree.ID || p.TaskID != f.task.ID || p.Repository != []string{"fixture/first", "fixture/second"}[i] || p.Head == "" {
			t.Fatalf("incorrect local publication preview for tree %d: %v", i, err)
		}
		views[i] = p
	}
	if views[0].Head == views[1].Head || views[0].RepositoryKey == views[1].RepositoryKey {
		t.Fatal("shared publication")
	}
	copies, err := f.s.ReferenceFiles(f.ctx, f.scope, f.task.ID, "draft")
	if err != nil || len(copies.Items) != 2 || copies.Items[0].CopyID != trees[0].ID || copies.Items[1].CopyID != trees[1].ID {
		t.Fatalf("wrong reference source: %+v %v", copies, err)
	}
	for i, tree := range trees {
		preview, err := f.s.WorktreeDiscardPreview(f.ctx, pid, tree.ID)
		if err != nil {
			t.Fatal(err)
		}
		input := domain.WorktreeDiscardInput{Revision: preview.Revision, Confirmation: preview.Confirmation}
		if i == 0 {
			if _, err := f.s.DiscardWorktree(f.ctx, pid, trees[1].ID, input, key("wrong preview")); err == nil {
				t.Fatal("accepted other repository's revision")
			}
		}
		for range 2 {
			out, err := f.s.DiscardWorktree(f.ctx, pid, tree.ID, input, key("discard"))
			if err != nil || out.ID != run.identity.AttemptID || out.Worktree.State != domain.WorktreeReleased || out.RepositoryWorktrees[i].Worktree.State != domain.WorktreeReleased {
				t.Fatalf("wrong discard result: %+v %v", out, err)
			}
		}
		if i == 0 {
			if _, err := f.s.RemoveProjectRepository(f.ctx, pid, extra.ID, key("in use")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("removed active extra: %v", err)
			}
			if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("in use")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("deleted active extra: %v", err)
			}
			retained, err := f.s.WorktreeReview(f.ctx, pid, trees[1].ID, domain.WorktreeReviewQuery{})
			if err != nil || !retained.ApplyAllowed || len(retained.Files) != 1 {
				t.Fatalf("lost extra: %+v %v", retained, err)
			}
		}
	}
	if _, err := f.s.RemoveProjectRepository(f.ctx, pid, extra.ID, key("unused")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "继续"}, key("reopen")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("reopened unbound task: %v", err)
	}
	if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("purge")); err != nil {
		t.Fatal(err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		for _, tree := range trees {
			if _, err := r.WorktreeOwner(pid, tree.ID); !errors.Is(err, domain.NotFound) {
				t.Errorf("tree owner survived: %v", err)
			}
			prior, err := r.Idempotency(domain.IdempotencyRecord{Operation: "discard_worktree:" + string(tree.ID), ActorID: domain.LocalUser, ScopeID: pid, Key: "discard", PayloadSHA256: key("discard").PayloadSHA256})
			if !errors.Is(err, domain.NotFound) || prior != nil {
				t.Errorf("discard receipt survived purge: %v", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSelectedTaskRefusesUnsupportedDriver(t *testing.T) {
	repo := repositoryFixture(t, directProjectRoot(t), "")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	owner := f.member(t, "开发", domain.Permanent)
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "需要隔离", AssigneeMemberID: owner.ID, RepositoryIDs: []domain.ID{f.scope.ProjectID}}, key("create"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		got, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		return err == nil && len(got.Items) == 1 && got.Items[0].State == domain.RunNotStarted && got.Items[0].Worktree == nil
	})
	if len(f.p.runs) != 0 {
		t.Fatal("unsupported driver launched")
	}
}
