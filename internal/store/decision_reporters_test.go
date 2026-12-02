package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDecisionReporterSchemaPreservesExistingR6(t *testing.T) {
	path := filepath.Join(t.TempDir(), "target.db")
	previous := seedContractFixture(t, path)
	t.Cleanup(func() { requireOK(t, previous.Close()) })
	ctx := context.Background()
	d := domain.Decision{ID: "dec-prior", Scope: domain.Scope{ProjectID: "p1", ChannelID: "c1", ThreadID: "th1"},
		Kind: domain.ClarificationDecision, Relay: "origin_thread", Status: domain.DecisionOpen, SourceMessageID: "msg1",
		AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: time.Now(), Question: domain.DecisionQuestion{Text: "请说明交付范围"}}
	requireOK(t, previous.Update(ctx, func(tx domain.Transaction) error { return tx.SaveDecision(d) }))
	_, err := previous.writeDB.Exec(`DROP TRIGGER decision_reporters_supersede; DROP TABLE decision_reporters`)
	requireOK(t, err)
	requireOK(t, previous.Close())

	reopened, err := Open(path)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reopened.Close()) })
	requireOK(t, reopened.Update(ctx, func(tx domain.Transaction) error {
		pending, err := tx.PendingDecisions(d.Scope, domain.PageQuery{})
		requireOK(t, err)
		if len(pending.Items) != 1 || pending.Items[0].ID != d.ID || pending.Items[0].Version != d.Version ||
			pending.Items[0].Question.Text != d.Question.Text || pending.Items[0].SourceMessageID != d.SourceMessageID {
			t.Fatalf("existing r6 decision changed after reopening: %+v", pending.Items)
		}
		if _, err := tx.CurrentDecisionReport(d.ID, "m_temp"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("expected an installed table with no co-reporters inferred for old decisions, got %v", err)
		}
		return nil
	}))
	ic, fkCount, err := CheckIntegrityAndFK(reopened.readDB)
	if err != nil || ic != "ok" || fkCount != 0 {
		t.Fatalf("reopened r6 integrity = %q, foreign key failures = %d, error = %v", ic, fkCount, err)
	}
}
