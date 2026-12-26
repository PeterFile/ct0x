package store

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPublicationBindsTaskRepositoryAndReviewTransaction(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	p := domain.WorktreePublication{Scope: f.scope, TaskID: "csv", RepositoryKey: "checkout-1", RepositoryID: "github-1", PullRequest: 42, Head: "initial", Version: 1, UpdatedAt: f.at}
	other := p
	other.RepositoryKey, other.RepositoryID = "checkout-2", "github-2"
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"csv", "another"} {
			requireOK(t, tx.SaveTask(domain.Task{ID: id, ProjectID: p.ProjectID, ChannelID: p.ChannelID, TaskInput: domain.TaskInput{Title: "修复", Kind: domain.CodingTask}, Revision: 1, Status: domain.TaskOpen, CreatedAt: f.at}))
		}
		requireOK(t, tx.SaveWorktreePublication(p))
		requireOK(t, tx.SaveWorktreePublication(other))
		foreign := p
		foreign.TaskID = "another"
		if err := tx.SaveWorktreePublication(foreign); !errors.Is(err, domain.Conflict) {
			t.Fatal("PR assigned to another task")
		}
		if err := tx.SaveWorktreePublication(p); !errors.Is(err, domain.Conflict) {
			t.Fatal("stale publication accepted")
		}
		return nil
	}))
	insert := func(tx domain.Transaction, p domain.WorktreePublication, id domain.ID) error {
		ok, err := tx.ReserveReviewComment(p, "thread", "comment", id)
		requireOK(t, err)
		if !ok {
			t.Fatal("fresh review not reserved")
		}
		m := f.message(id)
		m.TaskID, m.SubareaID, m.SenderID, m.SourceKind = p.TaskID, p.TaskID, domain.Platform, domain.SourcePlatform
		_, err = tx.InsertMessage(m)
		return err
	}
	rollback := errors.New("interrupt")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, insert(tx, p, "interrupted"))
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, insert(tx, p, "first"))
		requireOK(t, insert(tx, other, "second"))
		if ok, err := tx.ReserveReviewComment(p, "changed-thread", "comment", "duplicate"); ok || err != nil {
			t.Fatal("duplicate review imported")
		}
		p.Version++
		p.Head = "next"
		requireOK(t, tx.SaveWorktreePublication(p))
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, want := range []domain.WorktreePublication{p, other} {
			got, err := r.WorktreePublication(want.Scope, want.TaskID, want.RepositoryKey)
			requireOK(t, err)
			if got.Head != want.Head || got.Version != want.Version || got.RepositoryID != want.RepositoryID {
				t.Fatal("repository state crossed publication boundaries")
			}
		}
		if _, err := r.WorktreePublication(p.Scope, "another", p.RepositoryKey); !errors.Is(err, domain.NotFound) {
			t.Fatal("publication visible outside task")
		}
		return nil
	}))
}
