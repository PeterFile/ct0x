package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeVerificationAuditRequiresExactScope(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	tree := domain.NativeVerificationTree{Scope: f.scope, TaskID: "task", TaskRevision: 1, AttemptID: "attempt", AuthorTurnID: "author",
		Pack: domain.VerificationTreeRef{SHA256: strings.Repeat("b", 64), Size: 2, Tree: strings.Repeat("d", 40)}}
	submit := domain.NativeVerificationTarget{SubmissionID: "submission", Revision: "revision", Pack: tree.Pack}
	write := func(tx domain.Transaction, id, entityID domain.ID, entity, kind string, payload any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		requireOK(t, err)
		requireOK(t, tx.InsertAudit(domain.AuditEvent{ID: id, Scope: f.scope, EntityType: entity, EntityID: entityID,
			ActorID: domain.Platform, Type: kind, CreatedAt: f.at, Payload: raw}))
	}
	wrap := func(data any) map[string]any { return map[string]any{"data": data} }
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		write(tx, "tree", "attempt", "worktree", domain.NativeVerificationTreeEvent, wrap(tree))
		write(tx, "submission", "submission", "submission", domain.NativeVerificationSubmissionEvent, wrap(submit))
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		out, err := r.NativeVerificationTree(f.scope, "attempt")
		if err != nil || out != tree {
			t.Fatalf("tree: %+v %v", out, err)
		}
		pin, err := r.NativeVerificationSubmission(f.scope, "submission")
		if err != nil || pin != submit {
			t.Fatalf("submission: %+v %v", pin, err)
		}
		other := f.scope
		other.ChannelID = "another"
		if _, err := r.NativeVerificationTree(other, "attempt"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("tree crossed channel: %v", err)
		}
		if _, err := r.NativeVerificationSubmission(other, "submission"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("submission crossed channel: %v", err)
		}
		return nil
	}))
}

func TestRetiredNativeExecutionRequiresScopedPlatformRecord(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, actor := range []domain.ID{domain.Platform, domain.LocalUser} {
			requireOK(t, tx.InsertAudit(domain.AuditEvent{ID: actor, Scope: f.scope, ActorID: actor, Type: "darwin_verification_record",
				EntityType: "turn", EntityID: actor, Payload: []byte("{}"), CreatedAt: f.at}))
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		other := f.scope
		other.ChannelID = "c2"
		for _, tc := range []struct {
			scope domain.Scope
			id    domain.ID
			want  bool
		}{{f.scope, domain.Platform, true}, {f.scope, domain.LocalUser, false}, {other, domain.Platform, false}, {f.scope, "missing", false}} {
			retired, err := r.HasRetiredExecution(tc.scope, tc.id)
			if err != nil || retired != tc.want {
				t.Fatalf("scope=%+v turn=%s retired=%t error=%v", tc.scope, tc.id, retired, err)
			}
		}
		return nil
	}))
}
