package platform_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func syncWrite(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func syncFile(t *testing.T, dir, name, expected string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != expected {
		t.Fatalf("%s: %q, %v", name, got, err)
	}
}

func syncPreview(t *testing.T, f *answerWorkspace, id domain.ID, canApply bool) domain.WorktreeSyncInput {
	t.Helper()
	review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, id, domain.WorktreeReviewQuery{})
	if err != nil || review.ApplyAllowed != canApply || !review.SyncPreview {
		t.Fatalf("cannot review sync: %+v %v", review, err)
	}
	plan, err := f.s.WorktreeThreeWay(f.ctx, f.scope.ProjectID, id, review.Revision)
	if err != nil || !plan.SyncAllowed || plan.BaseCommit == plan.TargetCommit || plan.TargetCommit != f.git(t, "rev-parse", "HEAD") {
		t.Fatalf("cannot plan sync: %+v %v", plan, err)
	}
	return domain.WorktreeSyncInput{Revision: review.Revision, MergeVersion: plan.Version}
}

func syncOwner(t *testing.T, f *answerWorkspace, id domain.ID) domain.Attempt {
	t.Helper()
	rows, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range rows.Items {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("missing owner %s", id)
	return domain.Attempt{}
}

func syncDiscard(t *testing.T, f *answerWorkspace, id domain.ID) {
	t.Helper()
	preview, err := f.s.WorktreeDiscardPreview(f.ctx, f.scope.ProjectID, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.DiscardWorktree(f.ctx, f.scope.ProjectID, id, domain.WorktreeDiscardInput{
		Revision: preview.Revision, Confirmation: preview.Confirmation}, key("discard-"+string(id)))
	if err != nil {
		t.Fatal(err)
	}
}

func checkSyncSealChanges(t *testing.T, f *answerWorkspace, result domain.WorktreeSyncResult, want bool) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var changed string
	err = db.QueryRowContext(f.ctx, `SELECT json_type(payload_json,'$.changed') FROM audit_events
		WHERE project_id=? AND entity_type='worktree' AND entity_id=? AND event_type='worktree_seal'
		AND payload_json->>'revision'=?`, f.scope.ProjectID, result.TreeID, result.Revision).Scan(&changed)
	if err != nil || changed != strconv.FormatBool(want) {
		t.Fatalf("synchronized seal changed=%q, want %t: %v", changed, want, err)
	}
}

func TestWorktreeSyncReopenAndApply(t *testing.T) {
	f := newAnswerWorkspace(t, false)
	first := f.next(t)
	project, id := f.scope.ProjectID, first.identity.AttemptID
	syncWrite(t, first.request.CWD, "draft", "reviewed")
	f.complete(t, first)
	reopenFixture(t, &f.fixture)
	rows := func() []domain.RunChanges {
		t.Helper()
		page, err := f.s.Changes(f.ctx, domain.Scope{ProjectID: project}, domain.ChangesQuery{TaskID: f.task.ID})
		if err != nil {
			t.Fatal(err)
		}
		return page.Items
	}
	before := rows()
	if len(before) != 1 || len(before[0].Files) != 1 {
		t.Fatalf("missing original change: %+v", before)
	}
	patch := func() string {
		t.Helper()
		got, err := f.s.ChangeFile(f.ctx, project, before[0].RunID, before[0].Files[0].Key)
		if err != nil {
			t.Fatal(err)
		}
		return got.Patch
	}
	original := patch()
	syncWrite(t, f.root, "upstream", "one")
	f.git(t, "add", "upstream")
	f.git(t, "commit", "-qm", "first upstream")
	input := syncPreview(t, f, id, true)
	f.git(t, "commit", "--allow-empty", "-qm", "moved after preview")
	url := "/api/v1/projects/" + string(project) + "/attempts/" + string(id) + "/worktree/sync"
	api := libraryAPI(t, f.fixture)
	if got := libraryRequest(t, api, "POST", url, "stale", "", input); got.Code != http.StatusConflict || len(syncOwner(t, f, id).WorktreeSyncs) != 0 {
		t.Fatalf("stale preview created a new worktree: %d %s", got.Code, got.Body)
	}
	input = syncPreview(t, f, id, true)
	if got := libraryRequest(t, api, "POST", url, "member", "member", input); got.Code != http.StatusForbidden || len(syncOwner(t, f, id).WorktreeSyncs) != 0 {
		t.Fatalf("member token authorized sync: %d", got.Code)
	}
	request := func() domain.WorktreeSyncResult {
		t.Helper()
		return libraryResponse[domain.WorktreeSyncResult](t, libraryRequest(t, api, "POST", url, "sync-one", "", input), http.StatusOK)
	}
	one := request()
	checkSyncSealChanges(t, f, one, true)
	if one.AttemptID != id || one.RepositoryID != project || one.PreviousTreeID != id || one.TreeID == id || one.Revision == input.Revision || one.TargetCommit != f.git(t, "rev-parse", "HEAD") {
		t.Fatalf("wrong receipt %+v", one)
	}
	owner := syncOwner(t, f, id)
	if len(owner.WorktreeSyncs) != 1 || owner.Worktree.Path != first.request.CWD || owner.WorktreeSyncs[0].WorktreeSyncResult != one {
		t.Fatalf("replaced attempt or snapshot: %+v", owner)
	}
	syncFile(t, owner.WorktreeSyncs[0].Worktree.Path, "draft", "reviewed")
	syncFile(t, owner.WorktreeSyncs[0].Worktree.Path, "upstream", "one")
	oldReview, err := f.s.WorktreeReview(f.ctx, project, id, domain.WorktreeReviewQuery{Revision: input.Revision})
	if err != nil || oldReview.ApplyAllowed || oldReview.Applied || oldReview.SyncPreview {
		t.Fatalf("old worktree still writable: %+v %v", oldReview, err)
	}
	var export strings.Builder
	if err := f.s.WriteWorktreePatch(f.ctx, project, id, input.Revision, &export); err != nil || !strings.Contains(export.String(), "+reviewed") {
		t.Fatalf("missing old patch %v", err)
	}
	if _, err := f.s.ApplyWorktree(f.ctx, project, id, domain.WorktreeApplyInput{Revision: input.Revision, Mode: domain.WorktreeApplyThreeWay, MergeVersion: input.MergeVersion}, key("old apply")); err == nil {
		t.Fatal("applied stale worktree")
	}
	for _, tree := range []struct {
		id   domain.ID
		path string
	}{{id, first.request.CWD}, {one.TreeID, owner.WorktreeSyncs[0].Worktree.Path}} {
		replaced := tree.path + ".retained"
		if err := os.Rename(tree.path, replaced); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(tree.path, os.DirFS(replaced)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.WorktreeDiscardPreview(f.ctx, project, tree.id); err == nil {
			t.Fatal("offered to discard a replaced worktree")
		}
		if _, err := f.s.WorktreeReview(f.ctx, project, tree.id, domain.WorktreeReviewQuery{}); err == nil {
			t.Fatal("reviewed a replaced worktree")
		}
		if err := os.Rename(tree.path, tree.path+".substitute"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replaced, tree.path); err != nil {
			t.Fatal(err)
		}
	}
	syncDiscard(t, f, id)
	syncWrite(t, f.root, "upstream", "two")
	f.git(t, "commit", "-qam", "second upstream")
	two, err := f.s.SyncWorktree(f.ctx, project, one.TreeID, syncPreview(t, f, one.TreeID, true), key("sync-two"))
	if err != nil || two.PreviousTreeID != one.TreeID || request() != one {
		t.Fatalf("incorrect second sync or replay: %+v %v", two, err)
	}
	syncDiscard(t, f, one.TreeID)
	owner = syncOwner(t, f, id)
	if len(owner.WorktreeSyncs) != 2 || owner.Worktree.State != domain.WorktreeReleased ||
		owner.WorktreeSyncs[0].Status != domain.WorktreeSyncSuperseded || owner.WorktreeSyncs[0].Worktree.State != domain.WorktreeReleased ||
		owner.WorktreeSyncs[1].Status != domain.WorktreeSyncCurrent || owner.WorktreeSyncs[1].WorktreeSyncResult != two {
		t.Fatalf("incorrect cleanup: %+v", owner)
	}
	refs, err := f.s.ReferenceFiles(f.ctx, f.scope, f.task.ID, "draft")
	if err != nil || len(refs.Items) != 1 || refs.Items[0].CopyID != two.TreeID {
		t.Fatalf("wrong current file reference: %+v %v", refs, err)
	}
	if len(rows()) != 1 || rows()[0].Continuation != nil || patch() != original || f.git(t, "status", "--porcelain") != "" {
		t.Fatal("sync changed an execution patch, delivery record or source checkout")
	}
	reopenFixture(t, &f.fixture)
	work, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "继续补充"}, key("continue"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: work.ID}
	if _, err := f.s.CallMemberTool(f.ctx, next.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
		t.Fatal(err)
	}
	syncFile(t, next.request.CWD, "draft", "reviewed")
	syncFile(t, next.request.CWD, "upstream", "two")
	syncWrite(t, next.request.CWD, "final", "next")
	f.complete(t, next)
	nextID := next.identity.AttemptID
	review, err := f.s.WorktreeReview(f.ctx, project, nextID, domain.WorktreeReviewQuery{})
	if err != nil || !review.ApplyAllowed || len(review.Files) != 2 {
		t.Fatalf("review: %+v %v", review, err)
	}
	in := domain.WorktreeApplyInput{Revision: review.Revision, Author: domain.WorktreeAuthor{Name: "Test", Email: "test@example.invalid"}}
	if _, err := f.s.ApplyWorktree(f.ctx, project, nextID, in, key("apply")); err != nil {
		t.Fatal(err)
	}
	changes := rows()
	if len(changes) != 2 || len(changes[0].Files) != 1 || changes[0].Files[0].Path != "final" || changes[1].Continuation == nil ||
		changes[1].Continuation.AttemptID != nextID || changes[1].Continuation.Application != domain.WorktreeApplicationApplied || patch() != original {
		t.Fatalf("incorrect change attribution: %+v", changes)
	}
	if f.git(t, "rev-parse", "HEAD^") != two.TargetCommit {
		t.Fatal("applied onto wrong commit")
	}
	syncFile(t, f.root, "draft", "reviewed")
	syncFile(t, f.root, "final", "next")
}

type syncReceiptFault struct{ domain.Store }
type syncReceiptTransaction struct{ domain.Transaction }

func (s syncReceiptFault) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error { return fn(syncReceiptTransaction{tx}) })
}

func (tx syncReceiptTransaction) InsertAudit(event domain.AuditEvent) error {
	if event.Type == "worktree_synchronized" {
		return domain.Unavailable
	}
	return tx.Transaction.InsertAudit(event)
}

func failSyncReceipt(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	service, err := platform.New(f.serviceConfig, syncReceiptFault{f.db}, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
}

func TestWorktreeSyncPendingReceipt(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "retain"}[edit], func(t *testing.T) {
			f := newAnswerWorkspace(t, false)
			first := f.next(t)
			id := first.identity.AttemptID
			syncWrite(t, first.request.CWD, "draft", "original")
			f.complete(t, first)
			f.git(t, "commit", "--allow-empty", "-qm", "latest")
			in := syncPreview(t, f, id, true)
			failSyncReceipt(t, &f.fixture)
			request := func() (domain.WorktreeSyncResult, error) {
				return f.s.SyncWorktree(f.ctx, f.scope.ProjectID, id, in, key("retry"))
			}
			if _, err := request(); !errors.Is(err, domain.Unavailable) {
				t.Fatalf("missing receipt fault: %v", err)
			}
			owner := syncOwner(t, f, id)
			if len(owner.WorktreeSyncs) != 1 || owner.WorktreeSyncs[0].Status != domain.WorktreeSyncPending {
				t.Fatalf("lost pending worktree: %+v", owner)
			}
			candidate := owner.WorktreeSyncs[0]
			if edit {
				syncWrite(t, candidate.Worktree.Path, "draft", "later")
			}
			reopenFixture(t, &f.fixture)
			result, err := request()
			if edit {
				if err == nil {
					t.Fatal("overwrote or accepted edited candidate")
				}
				syncFile(t, candidate.Worktree.Path, "draft", "later")
				syncDiscard(t, f, candidate.TreeID)
				if syncPreview(t, f, id, true) != in {
					t.Fatal("discarding an unconfirmed copy changed the original plan")
				}
			} else if err != nil || result.TreeID != candidate.TreeID || len(syncOwner(t, f, id).WorktreeSyncs) != 1 {
				t.Fatalf("lost or duplicated candidate: %+v %v", result, err)
			}
			syncFile(t, first.request.CWD, "draft", "original")
		})
	}
}

func TestWorktreeSyncKeepsPendingAnswerAndPause(t *testing.T) {
	for _, mode := range []string{"paused", "question"} {
		t.Run(mode, func(t *testing.T) {
			f := newAnswerWorkspace(t, true)
			first := f.next(t)
			id, project := first.identity.AttemptID, f.scope.ProjectID
			syncWrite(t, first.request.CWD, "draft", "kept")
			var q domain.Decision
			if mode == "question" {
				q = f.ask(t, first, "要补充哪一列？")
				f.complete(t, first)
			} else {
				if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("pause")); err != nil {
					t.Fatal(err)
				}
				first.outcome <- domain.RunAborted
				waitFor(t, func() bool {
					task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
					return err == nil && task.PauseState == domain.TaskPaused
				})
			}
			syncWrite(t, f.root, "upstream", "latest")
			f.git(t, "add", "upstream")
			f.git(t, "commit", "-qm", "advanced")
			synced, err := f.s.SyncWorktree(f.ctx, project, id, syncPreview(t, f, id, false), key("sync"))
			if err != nil {
				t.Fatal(err)
			}
			review, err := f.s.WorktreeReview(f.ctx, project, synced.TreeID, domain.WorktreeReviewQuery{})
			if err != nil || review.ApplyAllowed || review.Applied || review.Revision != synced.Revision {
				t.Fatalf("manual sync changed delivery authority: %+v %v", review, err)
			}
			if _, err := f.s.ApplyWorktree(f.ctx, project, synced.TreeID, domain.WorktreeApplyInput{Revision: review.Revision}, key("unauthorized")); err == nil {
				t.Fatal("applied without completed task")
			}
			if mode == "question" {
				f.answer(t, q)
			} else {
				task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
				if err != nil || task.PauseState != domain.TaskPaused {
					t.Fatalf("sync resumed task %v", err)
				}
				if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("resume")); err != nil {
					t.Fatal(err)
				}
			}
			next := f.next(t)
			syncFile(t, next.request.CWD, "draft", "kept")
			syncFile(t, next.request.CWD, "upstream", "latest")
			f.complete(t, next)
		})
	}
}

func TestWorktreeSyncPendingBlocksPreviousDelivery(t *testing.T) {
	f := newPublicationFixture(t)
	failSyncReceipt(t, &f.fixture)
	id, project := f.attempt.ID, f.scope.ProjectID
	before := f.preview(t, domain.PublicationPush)
	f.remote(t, before)
	f.runGit(t, f.source, "commit", "--allow-empty", "-qm", "advanced")
	plan, err := f.s.WorktreeThreeWay(f.ctx, project, id, before.Revision)
	if err != nil || !plan.SyncAllowed {
		t.Fatalf("plan: %v", err)
	}
	in := domain.WorktreeSyncInput{Revision: before.Revision, MergeVersion: plan.Version}
	if _, err := f.s.SyncWorktree(f.ctx, project, id, in, key("pending")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("missing receipt fault: %v", err)
	}
	review, err := f.s.WorktreeReview(f.ctx, project, id, domain.WorktreeReviewQuery{})
	if err != nil || review.ApplyAllowed || review.SyncPreview || review.Revision != before.Revision || review.ApplyReason == "" {
		t.Errorf("original review: %+v %v", review, err)
	}
	blocked, err := f.s.WorktreeThreeWay(f.ctx, project, id, before.Revision)
	if err != nil || blocked.SyncAllowed || blocked.SyncReason == "" {
		t.Errorf("new sync offered while the first is pending: %+v %v", blocked, err)
	}
	var patch strings.Builder
	if err := f.s.WriteWorktreePatch(f.ctx, project, id, before.Revision, &patch); err != nil || !strings.Contains(patch.String(), "+reviewed") {
		t.Fatalf("original patch unavailable: %v", err)
	}
	if _, err := f.s.WorktreePublication(f.ctx, project, id, domain.PublicationPush); !errors.Is(err, domain.PreconditionFailed) {
		t.Errorf("push preview: %v", err)
	}
	push := domain.PublicationInput{Action: domain.PublicationPush, Confirmation: before.Confirmation}
	if _, err := f.s.PublishWorktree(f.ctx, project, id, push, key("old-confirmation")); !errors.Is(err, domain.PreconditionFailed) {
		t.Errorf("previous push confirmation: %v", err)
	}
	apply := domain.WorktreeApplyInput{Revision: in.Revision, Mode: domain.WorktreeApplyThreeWay, MergeVersion: in.MergeVersion}
	if _, err := f.s.ApplyWorktree(f.ctx, project, id, apply, key("old-plan")); !errors.Is(err, domain.PreconditionFailed) {
		t.Errorf("previous merge plan: %v", err)
	}
	if f.runGit(t, f.source, "rev-parse", "HEAD") != plan.TargetCommit {
		t.Error("pending sync allowed the original tree to move the source branch")
	}
	f.expectWrites(t, "")
	if _, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "继续修改"}, key("reopen")); !errors.Is(err, domain.PreconditionRequired) {
		t.Fatalf("reopened with an unconfirmed copy: %v", err)
	}
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != id {
		t.Fatalf("original task changed: %v", err)
	}
}

func TestWorktreeSyncRetiresPreviousPublicationAndApply(t *testing.T) {
	f := newPublicationFixture(t)
	id, project := f.attempt.ID, f.scope.ProjectID
	before := f.preview(t, domain.PublicationPush)
	f.runGit(t, f.source, "commit", "--allow-empty", "-qm", "advanced")
	plan, err := f.s.WorktreeThreeWay(f.ctx, project, id, before.Revision)
	if err != nil || !plan.SyncAllowed {
		t.Fatalf("plan %+v %v", plan, err)
	}
	in := domain.WorktreeSyncInput{Revision: before.Revision, MergeVersion: plan.Version}
	result, err := f.s.SyncWorktree(f.ctx, project, id, in, key("sync"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.WorktreePublication(f.ctx, project, id, domain.PublicationPush); err == nil {
		t.Fatal("offered publication for superseded worktree")
	}
	after, err := f.s.WorktreePublication(f.ctx, project, result.TreeID, domain.PublicationPush)
	if err != nil || after.AttemptID != result.TreeID || after.Parent != result.TargetCommit || after.Revision != result.Revision || after.Confirmation == before.Confirmation {
		t.Fatalf("wrong publication binding: %+v %v", after, err)
	}
	if _, err := f.s.ApplyWorktree(f.ctx, project, result.TreeID, domain.WorktreeApplyInput{Revision: result.Revision}, key("current")); err != nil {
		t.Fatal(err)
	}
	if f.runGit(t, f.source, "rev-parse", "HEAD^") != result.TargetCommit {
		t.Fatal("wrong synchronized parent")
	}
	rows, err := f.s.Changes(f.ctx, domain.Scope{ProjectID: project}, domain.ChangesQuery{TaskID: f.task.ID})
	if err != nil || len(rows.Items) != 1 || rows.Items[0].Continuation == nil || rows.Items[0].Continuation.AttemptID != result.TreeID ||
		rows.Items[0].Continuation.Application != domain.WorktreeApplicationApplied || rows.Items[0].Application != "" {
		t.Fatalf("incorrect synchronized destination: %+v %v", rows, err)
	}
	owner, err := f.s.ReleaseWorktree(f.ctx, project, result.TreeID, key("release"))
	if err != nil || owner.ID != id || owner.Worktree.State != domain.WorktreeActive || len(owner.WorktreeSyncs) != 1 || owner.WorktreeSyncs[0].Worktree.State != domain.WorktreeReleased {
		t.Fatalf("released original: %+v %v", owner, err)
	}
	syncFile(t, f.worktree, "work.txt", "reviewed")
}

func TestWorktreeSyncPreservesVerifiedPublication(t *testing.T) {
	for _, mode := range []string{"published", "diverged", "pin"} {
		t.Run(mode, func(t *testing.T) {
			w, f, p := reviewTask(t, false)
			project, id := w.scope.ProjectID, f.attempt.ID
			if mode == "diverged" {
				w.git(t, "commit", "--allow-empty", "-qm", "different parent")
			} else {
				w.git(t, "merge", "--ff-only", p.Head)
			}
			if mode == "pin" {
				w.git(t, "update-ref", "-d", "refs/agent-workspace/publications/"+string(p.TaskID)+"/"+p.Head, p.Head)
			}
			plan, err := w.s.WorktreeThreeWay(w.ctx, project, id, p.Revision)
			if err != nil {
				t.Fatal(err)
			}
			in := domain.WorktreeSyncInput{Revision: p.Revision, MergeVersion: plan.Version}
			result, err := w.s.SyncWorktree(w.ctx, project, id, in, key("sync-published"))
			if mode != "published" {
				if err == nil || plan.SyncAllowed || plan.SyncReason == "" || len(syncOwner(t, w, id).WorktreeSyncs) != 0 {
					t.Fatalf("unsafe published target: %+v %v", plan, err)
				}
				f.expectWrites(t, "push create")
				return
			}
			if err != nil || !plan.SyncAllowed || plan.State != domain.WorktreeMergeUnchanged || result.TargetCommit != p.Head {
				t.Fatalf("published head not usable: %+v %v", plan, err)
			}
			if review, err := w.s.WorktreeReview(w.ctx, project, result.TreeID, domain.WorktreeReviewQuery{}); err != nil || len(review.Files) != 0 || review.ApplyAllowed || review.Applied {
				t.Fatalf("empty sync treated as delivery: %+v %v", review, err)
			}
			if _, err := w.s.WorktreePublication(w.ctx, project, id, domain.PublicationMerge); err == nil {
				t.Fatal("superseded version was still writable")
			}
			if latest := f.perform(t, domain.PublicationImport, "", "after-sync"); latest.Imported != 0 || latest.PullRequest != p.PullRequest {
				t.Fatal("lost previous pull request or imported duplicates")
			}
			syncDiscard(t, w, id)
			next := continueReview(t, w, p, "按原评审继续修订")
			syncFile(t, next.request.CWD, "work.txt", "reviewed")
			syncWrite(t, next.request.CWD, "fix", "follow-up")
			w.complete(t, next)
			preview, err := w.s.WorktreePublication(w.ctx, project, next.identity.AttemptID, domain.PublicationPush)
			if err != nil || preview.Parent != p.Head || preview.PullRequest != p.PullRequest {
				t.Fatalf("wrong follow-up parent: %+v %v", preview, err)
			}
			f.expectWrites(t, "push create")
		})
	}
}

func TestWorktreeSyncRejectsStaleConfirmation(t *testing.T) {
	f := newAnswerWorkspace(t, true)
	first := f.next(t)
	id, project := first.identity.AttemptID, f.scope.ProjectID
	syncWrite(t, first.request.CWD, "draft", "original")
	f.ask(t, first, "需要继续吗？")
	f.complete(t, first)
	initial, err := f.s.WorktreeReview(f.ctx, project, id, domain.WorktreeReviewQuery{})
	if err != nil || initial.SyncPreview {
		t.Fatalf("unexpected sync offer: %+v %v", initial, err)
	}
	plan, err := f.s.WorktreeThreeWay(f.ctx, project, id, initial.Revision)
	if err != nil || plan.SyncAllowed || plan.SyncReason == "" {
		t.Fatalf("same baseline: %+v %v", plan, err)
	}
	reject := func(in domain.WorktreeSyncInput, name string) {
		t.Helper()
		if _, err := f.s.SyncWorktree(f.ctx, project, id, in, key(name)); err == nil || len(syncOwner(t, f, id).WorktreeSyncs) != 0 {
			t.Fatalf("unsafe confirmation %s: %v", name, err)
		}
	}
	reject(domain.WorktreeSyncInput{Revision: initial.Revision, MergeVersion: plan.Version}, "same")
	f.git(t, "commit", "--allow-empty", "-qm", "advanced")
	in := syncPreview(t, f, id, false)
	syncWrite(t, first.request.CWD, "draft", "different")
	reject(in, "tamper")
	syncWrite(t, first.request.CWD, "draft", "original")
	f.git(t, "checkout", "-qb", "another")
	reject(in, "branch")
	f.git(t, "checkout", "-q", initial.Branch)
	if _, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("replace")); err != nil {
		t.Fatal(err)
	}
	other := f.next(t)
	f.complete(t, other)
	reject(in, "owner")
	syncFile(t, first.request.CWD, "draft", "original")
}

func TestWorktreeSyncManagesOriginalPullRequest(t *testing.T) {
	w, f, p := pushedTask(t, false)
	project, id := w.scope.ProjectID, f.attempt.ID
	read := func(treeID domain.ID, action domain.PublicationAction) domain.PublicationView {
		t.Helper()
		view, err := w.s.WorktreePublication(w.ctx, project, treeID, action)
		if err != nil {
			t.Fatal(err)
		}
		if view.AttemptID != id || view.Revision != p.Revision || view.Parent != p.Parent || view.Head != p.Head {
			t.Fatal("changed original publication identity")
		}
		return view
	}
	old := read(id, domain.PublicationCreate)
	w.git(t, "merge", "--ff-only", p.Head)
	result, err := w.s.SyncWorktree(w.ctx, project, id, syncPreview(t, w, id, true), key("sync-after-push"))
	if err != nil || result.TargetCommit != p.Head {
		t.Fatalf("could not sync published head: %v", err)
	}
	checkSyncSealChanges(t, w, result, false)
	treeID := result.TreeID
	if _, err := w.s.WorktreePublication(w.ctx, project, id, domain.PublicationCreate); err == nil {
		t.Fatal("superseded worktree still allowed to create PR")
	}
	syncDiscard(t, w, id)
	f.attempt.ID = treeID
	if read(treeID, "").PublishedHeadTreeID != treeID || read(id, "").PublishedHeadTreeID != "" {
		t.Fatal("only the current synchronized tree can manage the published head")
	}
	if _, err := w.s.WorktreePublication(w.ctx, project, treeID, domain.PublicationPush); err == nil {
		t.Fatal("offered to push an unchanged tree")
	}
	if _, err := w.s.PublishWorktree(w.ctx, project, treeID, domain.PublicationInput{Action: domain.PublicationCreate, Confirmation: old.Confirmation}, key("old-confirm")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("accepted old confirmation: %v", err)
	}
	create := read(treeID, domain.PublicationCreate)
	if create.PublishedHeadTreeID != treeID || create.Confirmation == "" {
		t.Fatal("missing confirmation for synchronized tree")
	}
	dir := syncOwner(t, w, id).WorktreeSyncs[0].Worktree.Path
	syncWrite(t, dir, "work.txt", "changed")
	if read(treeID, "").PublishedHeadTreeID != "" {
		t.Fatal("changed tree presented as authorized")
	}
	if _, err := w.s.PublishWorktree(w.ctx, project, treeID, domain.PublicationInput{Action: domain.PublicationCreate, Confirmation: create.Confirmation}, key("changed")); err == nil {
		t.Fatal("created PR from changed tree")
	}
	syncWrite(t, dir, "work.txt", "reviewed")
	f.expectWrites(t, "push")
	created := f.perform(t, domain.PublicationCreate, create.Confirmation, "create-after-sync")
	if created.Status != "succeeded" || created.PullRequest != 42 || created.PRState != "OPEN" || created.Head != p.Head || created.AttemptID != id {
		t.Fatalf("PR not created at original head: %s", created.Message)
	}
	if _, err := w.s.WorktreePublication(w.ctx, project, treeID, domain.PublicationCreate); err == nil {
		t.Fatal("offered to recreate the same PR")
	}
	if _, err := w.s.WorktreePublication(w.ctx, project, treeID, domain.PublicationMerge); err == nil {
		t.Fatal("allowed merge with incomplete checks")
	}
	f.write(t, "threads2.json", `{"data":{"node":{"id":"pr","headRefOid":"`+p.Head+`","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}`)
	f.write(t, "open.json", publicationRepository(p, "OPEN", "SUCCESS", true))
	if refreshed := f.perform(t, domain.PublicationRefresh, "", "refresh-after-sync"); !refreshed.CanMerge || refreshed.Head != p.Head || refreshed.AttemptID != id {
		t.Fatalf("original PR not verifiable: %s", refreshed.Message)
	}
	merge := read(treeID, domain.PublicationMerge)
	if merge.PublishedHeadTreeID != treeID || merge.Confirmation == "" || merge.PullRequest != created.PullRequest {
		t.Fatal("merge preview not bound to original PR")
	}
	f.expectWrites(t, "push create")
	merged := f.perform(t, domain.PublicationMerge, merge.Confirmation, "merge-after-sync")
	if merged.Status != "succeeded" || merged.PRState != "MERGED" || merged.Head != p.Head || merged.AttemptID != id {
		t.Fatalf("original PR not merged: %s", merged.Message)
	}
	if read(treeID, "").PublishedHeadTreeID != "" {
		t.Fatal("offered a merged PR for new changes")
	}
	f.expectWrites(t, "push create merge")
}

type syncActivationDrift struct {
	domain.Store
	before func(domain.Reader)
}

func (s syncActivationDrift) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		s.before(tx)
		return fn(tx)
	})
}

func TestWorktreeSyncDriftBeforeActivation(t *testing.T) {
	for _, mode := range []string{"head", "previous", "candidate", "source_file", "tracked_file"} {
		t.Run(mode, func(t *testing.T) {
			f := newAnswerWorkspace(t, false)
			first := f.next(t)
			project, id := f.scope.ProjectID, first.identity.AttemptID
			syncWrite(t, first.request.CWD, "draft", "original")
			f.complete(t, first)
			syncWrite(t, f.root, "upstream", "latest")
			f.git(t, "add", "upstream")
			f.git(t, "commit", "-qm", "reviewed target")
			in := syncPreview(t, f, id, true)
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			changed := false
			db := syncActivationDrift{Store: f.db, before: func(r domain.Reader) {
				owner, err := r.Attempt(project, id)
				if changed || err != nil || len(owner.WorktreeSyncs) != 1 {
					return
				}
				record, err := r.WorktreeSync(project, owner.WorktreeSyncs[0].TreeID)
				if err != nil || record.RootKey == "" || record.Status != domain.WorktreeSyncPending {
					return
				}
				changed = true
				switch mode {
				case "head":
					f.git(t, "commit", "--allow-empty", "-qm", "moved before activation")
				case "previous":
					syncWrite(t, first.request.CWD, "draft", "later")
				case "candidate":
					syncWrite(t, record.Worktree.Path, "draft", "foreign")
				case "source_file":
					syncWrite(t, f.root, "upstream", "edited")
				case "tracked_file":
					syncWrite(t, record.Worktree.Path, "upstream", "edited")
				}
			}}
			service, err := platform.New(f.serviceConfig, db, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = service.Close() })
			f.s = service
			if _, err := service.SyncWorktree(f.ctx, project, id, in, key("activate")); !changed || !errors.Is(err, domain.Conflict) {
				t.Fatalf("accepted late change: %t %v", changed, err)
			}
			rows := syncOwner(t, f, id).WorktreeSyncs
			if len(rows) != 1 || rows[0].Status != domain.WorktreeSyncPending || rows[0].Revision != "" {
				t.Fatal("activated or lost unverified worktree")
			}
			expect := func(at, original, changed string) string {
				if mode == at {
					return changed
				}
				return original
			}
			syncFile(t, first.request.CWD, "draft", expect("previous", "original", "later"))
			syncFile(t, rows[0].Worktree.Path, "draft", expect("candidate", "original", "foreign"))
			syncFile(t, f.root, "upstream", expect("source_file", "latest", "edited"))
			syncFile(t, rows[0].Worktree.Path, "upstream", expect("tracked_file", "latest", "edited"))
		})
	}
}
