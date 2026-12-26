package platform

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type syncPublicationReader struct {
	domain.Reader
	publication domain.WorktreePublication
}

func (r syncPublicationReader) WorktreePublication(scope domain.Scope, task domain.ID, repo string) (domain.WorktreePublication, error) {
	p := r.publication
	if p.Scope != scope || p.TaskID != task || p.RepositoryKey != repo {
		return domain.WorktreePublication{}, domain.NotFound
	}
	return p, nil
}

func TestWorktreeSyncRequiresPublishedParent(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	p := domain.WorktreePublication{Scope: scope, TaskID: "task", RepositoryKey: "repo", Status: "succeeded",
		Head: "verified", PublishedHead: "verified", RemoteHead: "verified", PullRequest: 1, PRState: "OPEN"}
	check := func(repository, target string, want error) {
		t.Helper()
		merge := domain.WorktreeMergeBinding{Repository: repository, Parent: target}
		if _, err := readSyncPublication(syncPublicationReader{publication: p}, scope, "task", merge); !errors.Is(err, want) {
			t.Fatalf("%s %s: %v, want %v", repository, target, err, want)
		}
	}
	check("other", "advanced", nil)
	check("repo", "advanced", domain.Conflict)
	check("repo", "verified", nil)
	p.Status = "uncertain"
	check("repo", "verified", domain.PreconditionRequired)
	p.Status, p.PRState = "succeeded", "CLOSED"
	check("repo", "verified", domain.Conflict)
	p.PRState, p.RemoteHead = "OPEN", "other"
	check("repo", "verified", domain.Conflict)
	p.Status, p.PreflightOnly, p.Head, p.PublishedHead, p.RemoteHead, p.PullRequest, p.PRState = "failed", true, "", "", "", 0, ""
	check("repo", "advanced", nil)
}

type syncHistoryReader struct {
	domain.Reader
	seals   map[domain.ID]domain.WorktreeSeal
	earlier domain.WorktreeSyncRecord
}

func (r syncHistoryReader) WorktreeSeal(_, id domain.ID) (domain.WorktreeSeal, error) {
	return r.seals[id], nil
}

func (r syncHistoryReader) WorktreeSync(project, tree domain.ID) (domain.WorktreeSyncRecord, error) {
	if r.earlier.ProjectID != project || r.earlier.TreeID != tree {
		return domain.WorktreeSyncRecord{}, domain.NotFound
	}
	return r.earlier, nil
}

func TestWorktreeSyncProofSurvivesOnlyMatchingPredecessors(t *testing.T) {
	reader := syncHistoryReader{seals: map[domain.ID]domain.WorktreeSeal{}}
	for _, id := range []domain.ID{"original", "one", "two"} {
		reader.seals[id] = worktreeSealFromPreview(id, workspacefs.WorktreePreview{Branch: "refs/heads/source", BaseCommit: "commit-" + string(id), Tree: "tree-" + string(id)}, nil)
	}
	link := func(from, to domain.ID) domain.WorktreeSyncRecord {
		prior, next := reader.seals[from], reader.seals[to]
		version := worktreeMergeVersion(prior, "source", workspacefs.WorktreeThreeWay{Repository: "repo", Target: next.BaseCommit, Tree: next.Tree})
		return domain.WorktreeSyncRecord{
			Scope: domain.Scope{ProjectID: "project", ChannelID: "channel"}, TaskID: "task", TaskRevision: 1,
			WorktreeSync: domain.WorktreeSync{WorktreeSyncResult: domain.WorktreeSyncResult{AttemptID: "owner", RepositoryID: "repo", PreviousTreeID: from,
				TreeID: to, TargetCommit: next.BaseCommit, Revision: next.Revision},
				Status: domain.WorktreeSyncCurrent, Worktree: domain.Worktree{BaseCommit: next.BaseCommit, State: domain.WorktreeActive}},
			OriginalTreeID: "original", OriginalKey: "original", PreviousKey: string(from), PreviousRevision: prior.Revision, SourceKey: "source", RootKey: string(to),
			Merge: domain.WorktreeMergeBinding{Repository: "repo", Version: version, Parent: next.BaseCommit, Tree: next.Tree},
		}
	}
	reader.earlier = link("original", "one")
	reader.earlier.Status, reader.earlier.Worktree.State = domain.WorktreeSyncSuperseded, domain.WorktreeReleased
	last := link("one", "two")
	if err := verifySyncHistory(reader, last, reader.seals["two"]); err != nil {
		t.Fatalf("released predecessor blocked continuation: %v", err)
	}
	for _, change := range []func(*domain.WorktreeSyncRecord){
		func(x *domain.WorktreeSyncRecord) { x.RepositoryID = "other" },
		func(x *domain.WorktreeSyncRecord) { x.OriginalKey = "replaced" },
		func(x *domain.WorktreeSyncRecord) { x.Merge.Version = "stale" },
		func(x *domain.WorktreeSyncRecord) { x.Status = domain.WorktreeSyncPending },
		func(x *domain.WorktreeSyncRecord) { x.PreviousTreeID = x.TreeID },
	} {
		stale := reader
		change(&stale.earlier)
		if err := verifySyncHistory(stale, last, reader.seals["two"]); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("invalid proof accepted: %+v, %v", stale.earlier, err)
		}
	}
	original := reader.seals["original"]
	original.Tree = "different"
	reader.seals["original"] = original
	if err := verifySyncHistory(reader, last, reader.seals["two"]); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("changed origin accepted: %v", err)
	}
}

type syncReservation struct {
	domain.Transaction
	candidate domain.WorktreeSyncRecord
	pending   bool
}

func (r syncReservation) ReserveIdempotency(idem domain.IdempotencyRecord) (*domain.IdempotencyRecord, error) {
	return &idem, nil
}

func (r syncReservation) WorktreeSync(_, _ domain.ID) (domain.WorktreeSyncRecord, error) {
	return r.candidate, nil
}

func (r syncReservation) WorktreeDiscard(_, _ domain.ID) (domain.WorktreeDiscardRecord, error) {
	return domain.WorktreeDiscardRecord{WorktreeDiscardPreview: domain.WorktreeDiscardPreview{Pending: r.pending}}, nil
}

func TestWorktreeSyncRetryRequiresUnchangedReservation(t *testing.T) {
	var existing domain.WorktreeSyncRecord
	existing.TreeID = "candidate"
	existing.Status = domain.WorktreeSyncPending
	existing.Worktree.State = domain.WorktreeActive
	existing.PreviousRevision = "original"
	existing.RootKey = "bound"
	tx := syncReservation{candidate: existing}
	confirm := func(want error) {
		t.Helper()
		request := existing
		request.RootKey = ""
		idem := domain.IdempotencyRecord{RecordID: existing.TreeID}
		if err := reserveWorktreeSync(tx, nil, &request, idem); !errors.Is(err, want) || err == nil && request != existing {
			t.Fatalf("retry: %+v, %v; want %v", request, err, want)
		}
	}
	confirm(nil)
	tx.candidate.Worktree.State = domain.WorktreeReleased
	confirm(domain.PreconditionFailed)
	tx.candidate = existing
	tx.candidate.PreviousRevision = "different"
	confirm(domain.PreconditionFailed)
	tx.candidate = existing
	tx.pending = true
	confirm(domain.PreconditionRequired)
}
