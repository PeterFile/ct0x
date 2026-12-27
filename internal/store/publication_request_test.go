package store

import (
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPublicationRequestUpgradesSingleTargetAndKeepsOneActiveSource(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	task := domain.Task{ID: "task", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, TaskInput: domain.TaskInput{Title: "修复", Kind: domain.CodingTask}, Revision: 1, Status: domain.TaskOpen, CreatedAt: f.at}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"first", "next"} {
			if _, err := tx.InsertMessage(f.message(id)); err != nil {
				return err
			}
		}
		return tx.SaveTask(task)
	}))
	legacy := struct {
		domain.PublicationAuthority
		Target  domain.PublicationTarget
		Version int64
	}{domain.PublicationAuthority{Scope: f.scope, SourceMessageID: "first", TaskID: task.ID, Action: domain.PublicationPush, State: domain.PublicationReady, ExpiresAt: f.at.Add(10 * time.Minute)}, domain.PublicationTarget{RepositoryID: "p", TreeID: "original", Head: "pinned"}, 3}
	_, err := f.db.writeDB.ExecContext(f.ctx, `INSERT INTO worktree_publication_requests(message_id,project_id,channel_id,task_id,state,version,record_json) VALUES('first','p','c','task','ready',3,?)`, asJSON(legacy))
	requireOK(t, err)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		rows, err := tx.ReadyPublicationRequests("")
		requireOK(t, err)
		if len(rows) != 1 || rows[0].Version != legacy.Version || rows[0].PublicationAuthority != legacy.PublicationAuthority || len(rows[0].Targets) != 1 || rows[0].Targets[0] != legacy.Target {
			t.Fatal("legacy source, expiration or pinned target lost")
		}
		next := domain.PublicationRequest{PublicationAuthority: legacy.PublicationAuthority, Version: 1, Targets: []domain.PublicationTarget{{RepositoryID: "p", TreeID: "first"}, {Position: 1, RepositoryID: "web", TreeID: "second"}}}
		next.SourceMessageID = "next"
		next.Selected = true
		if err := tx.SavePublicationRequest(next); !errors.Is(err, domain.Conflict) {
			t.Fatal("second source displaced the active request", err)
		}
		done := rows[0]
		done.State = domain.PublicationSettled
		done.Version++
		requireOK(t, tx.SavePublicationRequest(done))
		requireOK(t, tx.SavePublicationRequest(next))
		current, err := tx.ActivePublicationRequest(f.scope, task.ID)
		requireOK(t, err)
		if current.SourceMessageID != "next" || len(current.Targets) != 2 || current.Targets[1].TreeID != "second" {
			t.Fatal("lost ordered targets")
		}
		current.Targets[1].Head = "commit"
		current.Version++
		requireOK(t, tx.SavePublicationRequest(current))
		if err := tx.SavePublicationRequest(current); !errors.Is(err, domain.Conflict) {
			t.Fatal("stale update overwrote the newer version", err)
		}
		rows, err = tx.ReadyPublicationRequests("first")
		requireOK(t, err)
		if len(rows) != 1 || rows[0].Targets[1].Head != "commit" {
			t.Fatal("new request missing from queue")
		}
		return nil
	}))
}
