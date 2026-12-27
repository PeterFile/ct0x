package platform_test

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func completedPublicationPair(t *testing.T) (publicationPair, domain.RepositoryWorktree) {
	t.Helper()
	w := newPublicationPair(t)
	var err error
	w.task, err = w.s.CreateTask(w.ctx, w.scope, domain.TaskInput{Title: "修改两个仓库", AssigneeMemberID: w.owner.ID, RepositoryIDs: []domain.ID{w.second, w.scope.ProjectID}}, key("task"))
	if err != nil {
		t.Fatal(err)
	}
	trees := w.finish(t, w.next(t), "web", "api")
	if len(trees) != 2 || trees[1].Name != "api" || trees[1].ID == trees[0].ID {
		t.Fatal("expected api as the second selected tree")
	}
	return w, trees[1]
}

func (w publicationPair) request(t *testing.T, message domain.ID) domain.PublicationRequest {
	t.Helper()
	var q domain.PublicationRequest
	if err := w.db.View(w.ctx, func(r domain.Reader) error {
		var err error
		q, err = r.PublicationRequest(w.scope, message)
		return err
	}); err != nil || len(q.Targets) != 1 || q.NamedRepositoryID != w.scope.ProjectID {
		t.Fatalf("wrong named publication request: %+v %v", q, err)
	}
	return q
}

func TestPublicationPromptSyncedRepository(t *testing.T) {
	w, tree := completedPublicationPair(t)
	reopenFixture(t, &w.fixture)
	in := domain.MessageInput{TaskID: w.task.ID, Content: "请给「api」建 PR。"}
	old := w.message(t, in, key("before-sync")).Message.ID
	syncWrite(t, w.root, "upstream", "new base")
	w.git(t, "add", "upstream")
	w.git(t, "commit", "-qm", "advance api")
	plan := syncPreview(t, w.answerWorkspace, tree.ID, true)
	before := w.request(t, old)
	if before.State != domain.PublicationReady || before.Targets[0].TreeID != tree.ID || before.Targets[0].Seal.Revision != plan.Revision {
		t.Fatal("original grant did not bind the selected tree")
	}
	synced, err := w.s.SyncWorktree(w.ctx, w.scope.ProjectID, tree.ID, plan, key("sync"))
	if err != nil {
		t.Fatal(err)
	}
	api := w.remote(t, "api")
	remote := answerWorkspace{root: api.commands}
	remote.git(t, "fetch", "--no-tags", "-q", w.root, "refs/heads/main:refs/heads/main")
	writePublicationPairResponses(t, api.commands, "api", remote.git(t, "rev-parse", "refs/heads/main"))
	finish := func(id domain.ID) domain.PublicationTarget {
		t.Helper()
		q := w.request(t, id)
		if q.State == domain.PublicationReady {
			if err := w.s.RunPublicationRequestForTest(t.Context(), w.scope, id); err != nil {
				t.Fatal(err)
			}
			q = w.request(t, id)
		}
		if q.State != domain.PublicationSettled {
			t.Fatalf("publication did not settle: %s", q.State)
		}
		return q.Targets[0]
	}
	if target := finish(old); target.TreeID != tree.ID || target.Seal != before.Targets[0].Seal || target.Succeeded {
		t.Fatal("old grant transferred to the synchronized tree")
	}
	api.expectWrites(t, "")
	request := w.message(t, in, key("after-sync"))
	q := w.request(t, request.Message.ID)
	target := q.Targets[0]
	if q.AttemptID != synced.AttemptID || target.TreeID != synced.TreeID || target.Seal.Revision != synced.Revision || target.Seal.BaseCommit != synced.TargetCommit {
		t.Fatalf("expected synchronized tree %s at %s, got %s at %s: %s", synced.TreeID, synced.Revision, target.TreeID, target.Seal.Revision, target.Result)
	}
	result := finish(request.Message.ID)
	if !result.Succeeded || result.Head == "" {
		t.Fatalf("synchronized publication failed: %s", result.Result)
	}
	w.result(t, w.task.ID, "PR #42")
	head := remote.git(t, "rev-parse", "refs/heads/worktree/"+string(w.task.ID))
	if head != result.Head || remote.git(t, "rev-parse", head+"^") != synced.TargetCommit ||
		remote.git(t, "show", head+":upstream") != "new base" || remote.git(t, "show", head+":shared.txt") != "api-"+string(tree.ID) {
		t.Fatal("published commit lost the synchronized base or draft")
	}
	api.expectWrites(t, "push create")
	w.remote(t, "web").expectWrites(t, "")
}

func TestPublicationPromptSyncNoFallback(t *testing.T) {
	w, tree := completedPublicationPair(t)
	syncWrite(t, w.root, "shared.txt", "api-"+string(tree.ID))
	w.git(t, "add", "shared.txt")
	w.git(t, "commit", "-qm", "include the draft")
	plan := syncPreview(t, w.answerWorkspace, tree.ID, true)
	api := w.remote(t, "api")
	api.restart(t, syncReceiptFault{w.db})
	w.s = api.s
	if _, err := w.s.SyncWorktree(w.ctx, w.scope.ProjectID, tree.ID, plan, key("sync")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("missing sync fault: %v", err)
	}
	request := func(stage string) domain.PublicationTarget {
		t.Helper()
		msg := w.message(t, domain.MessageInput{TaskID: w.task.ID, Content: "请给「api」建 PR。"}, key(stage))
		q := w.request(t, msg.Message.ID)
		if q.State != domain.PublicationSettled || q.Targets[0].Succeeded || q.Targets[0].TreeID == tree.ID {
			t.Fatalf("%s sync fell back to the original tree: %+v", stage, q.Targets[0])
		}
		return q.Targets[0]
	}
	request("pending")
	reopenFixture(t, &w.fixture)
	synced, err := w.s.SyncWorktree(w.ctx, w.scope.ProjectID, tree.ID, plan, key("sync"))
	if err != nil {
		t.Fatal(err)
	}
	if target := request("unchanged"); target.TreeID != synced.TreeID || target.Seal.Revision != synced.Revision || !strings.Contains(target.Result, "没有可发布的改动") {
		t.Fatalf("clean synchronization was not skipped: %+v", target)
	}
	syncDiscard(t, w.answerWorkspace, synced.TreeID)
	if target := request("released"); target.Seal.Revision != "" {
		t.Fatal("released tree acquired a grant")
	}
	api.expectWrites(t, "")
	w.remote(t, "web").expectWrites(t, "")
}
