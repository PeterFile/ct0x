package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestSelectedTaskCarriedDraftStillNeedsDelivery(t *testing.T) {
	f, _ := simulatedRepositoryTask(t, domain.BoundaryEnforced)
	first := f.next(t)
	for _, tree := range selectedTrees(t, f, first) {
		writeProjectFile(t, tree.Worktree.Path, "draft", tree.Name)
	}
	question := f.ask(t, first, "是否继续")
	f.complete(t, first)
	f.answer(t, question)
	second := f.next(t)
	trees := selectedTrees(t, f, second)
	if len(trees) != 2 {
		t.Fatal("missing carried repository")
	}
	writeProjectFile(t, trees[0].Worktree.Path, "latest", "追加")
	f.complete(t, second)
	pid := f.scope.ProjectID
	for i, tree := range trees {
		review, err := f.s.WorktreeReview(f.ctx, pid, tree.ID, domain.WorktreeReviewQuery{})
		if err != nil || !review.ApplyAllowed || len(review.Files) != 2-i {
			t.Fatalf("review %d: %+v %v", i, review, err)
		}
		in := domain.WorktreeApplyInput{Revision: review.Revision, Message: "交付", Author: domain.WorktreeAuthor{Name: "Fixture", Email: "fixture@example.invalid"}}
		if _, err := f.s.ApplyWorktree(f.ctx, pid, tree.ID, in, key("apply")); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.ReleaseWorktree(f.ctx, pid, tree.ID, key("release")); err != nil {
			t.Fatal(err)
		}
		result, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: second.identity.TurnID})
		if err != nil || len(result.Items) != 1 {
			t.Fatalf("changes: %v %v", result, err)
		}
		changes := result.Items[0]
		if len(changes.Files) != 1 || changes.Files[0].Path != "latest" || changes.Files[0].TreeID != trees[0].ID ||
			changes.Files[0].Application != domain.WorktreeApplicationApplied || changes.Files[0].WorktreeState != domain.WorktreeReleased {
			t.Fatalf("incorrect current change: %+v", changes.Files)
		}
		if i == 0 && (changes.Application == domain.WorktreeApplicationApplied || changes.WorktreeState != domain.WorktreeActive) {
			t.Fatalf("carried draft still active, run shows %s/%s", changes.Application, changes.WorktreeState)
		}
		if i == 1 && (changes.Application != domain.WorktreeApplicationApplied || changes.WorktreeState != domain.WorktreeReleased) {
			t.Fatalf("both trees applied and released, run shows %s/%s", changes.Application, changes.WorktreeState)
		}
	}
}
