package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeVerificationAuditRequiresExactScopeAndCommand(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	tree := domain.NativeVerificationTree{Scope: f.scope, TaskID: "task", TaskRevision: 1, AttemptID: "attempt", AuthorTurnID: "author",
		Pack: domain.VerificationTreeRef{SHA256: strings.Repeat("b", 64), Size: 2, Tree: strings.Repeat("d", 40)}}
	target := domain.NativeVerificationTarget{RequestID: "request", SubmissionID: "submission", Revision: "revision", Pack: tree.Pack}
	submit := target
	submit.RequestID = ""
	write := func(tx domain.Transaction, id, entityID domain.ID, entity, kind string, payload any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		requireOK(t, err)
		requireOK(t, tx.InsertAudit(domain.AuditEvent{ID: id, Scope: f.scope, EntityType: entity, EntityID: entityID,
			ActorID: domain.Platform, Type: kind, CreatedAt: f.at, Payload: raw}))
	}
	wrap := func(data any) map[string]any { return map[string]any{"thread_id": f.scope.ThreadID, "data": data} }
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		write(tx, "tree", "attempt", "worktree", domain.NativeVerificationTreeEvent, wrap(tree))
		write(tx, "target", "request", "verification", domain.NativeVerificationTargetEvent, wrap(target))
		write(tx, "submission", "submission", "submission", domain.NativeVerificationSubmissionEvent, wrap(submit))
		write(tx, "command-failed", "turn", "turn", domain.NativeVerificationCommandEvent, map[string]any{
			"thread_id": f.scope.ThreadID, "request_id": "failed-request", "exit_code": 1,
		})
		write(tx, "command-passed", "turn", "turn", domain.NativeVerificationCommandEvent, map[string]any{
			"thread_id": f.scope.ThreadID, "request_id": "request", "exit_code": 0,
		})
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		out, err := r.NativeVerificationTree(f.scope, "attempt")
		if err != nil || out != tree {
			t.Fatalf("tree: %+v %v", out, err)
		}
		pin, err := r.NativeVerificationTarget(f.scope, "request")
		if err != nil || pin != target {
			t.Fatalf("request: %+v %v", pin, err)
		}
		pin, err = r.NativeVerificationSubmission(f.scope, "submission")
		if err != nil || pin != submit {
			t.Fatalf("submission: %+v %v", pin, err)
		}
		other := f.scope
		other.ThreadID = "another"
		if _, err := r.NativeVerificationTree(other, "attempt"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("tree crossed thread: %v", err)
		}
		if _, err := r.NativeVerificationTarget(other, "request"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("request crossed thread: %v", err)
		}
		for _, tc := range []struct {
			scope   domain.Scope
			request domain.ID
			want    bool
		}{{f.scope, "request", true}, {f.scope, "wrong", false}, {f.scope, "failed-request", false}, {other, "request", false}} {
			passed, err := r.SuccessfulNativeVerificationCommand(tc.scope, "turn", tc.request)
			if err != nil || passed != tc.want {
				t.Fatalf("request %s scope %+v: command proof=%t error=%v", tc.request, tc.scope, passed, err)
			}
		}
		return nil
	}))
}
