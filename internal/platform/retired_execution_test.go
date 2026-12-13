package platform_test

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRetiredNativeExecutionKeepsClaimsAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reason   string
		event    string
		identity domain.ProcessIdentity
		receipt  string
	}{
		{"gate", "message", "darwin_verification_record", domain.ProcessIdentity{BootID: "launch-gated:test-boot"}, ""},
		{"controller_absent", "message", "darwin_verification_record", process, ""},
		{"command_only", "message", "native_verification_command", process, ""},
		{"wakeup_only", "verification:retired", "", process, ""},
		{"receipt_only", "message", "", process, `{"darwin_verification":{"lease":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "执行成员", domain.Permanent)
			at := time.Now().UTC()
			persistQueuedInputs(t, f, f.scope, []queuedInput{{member.ID, "interrupted", tc.reason, at}})
			turn := domain.Turn{ID: "retired", Scope: f.scope, MemberID: member.ID, DeliveryID: "delivery:interrupted", WakeupID: "wakeup:interrupted",
				Process: tc.identity, ClaimToken: "claim", State: domain.RunStarting, CreatedAt: at, UpdatedAt: at}
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				wake, err := tx.Wakeup(turn.WakeupID)
				if err != nil {
					return err
				}
				wake.State = domain.WakeupClaimed
				if err := tx.SaveWakeup(wake); err != nil {
					return err
				}
				if err := tx.InsertTurn(turn); err != nil {
					return err
				}
				if tc.event != "" {
					if err := tx.InsertAudit(domain.AuditEvent{ID: "evidence", Scope: f.scope, ActorID: domain.Platform, Type: tc.event,
						EntityType: "turn", EntityID: turn.ID, Payload: []byte("{}"), CreatedAt: at}); err != nil {
						return err
					}
				}
				return tx.InsertClaim(domain.ResourceClaim{Key: "workspace:held", Scope: f.scope, TurnID: turn.ID, MemberID: member.ID, CreatedAt: at})
			}); err != nil {
				t.Fatal(err)
			}
			var raw *sql.DB
			if tc.receipt != "" {
				db, err := sql.Open("sqlite", f.databasePath)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				raw = db
				if _, err := db.Exec("UPDATE turns SET receipt_json=? WHERE id=?", tc.receipt, turn.ID); err != nil {
					t.Fatal(err)
				}
			}
			f.p.inspect.Store(domain.ProcessAbsent)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			in := domain.ReconcileInput{Process: turn.Process, Mode: domain.ReconcileNoWriteOps}
			if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, turn.ID, in, key("reconcile")); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("retired run reconciled with only controller evidence: %v", err)
			}
			if raw != nil {
				var receipt string
				if err := raw.QueryRow("SELECT receipt_json FROM turns WHERE id=?", turn.ID).Scan(&receipt); err != nil || receipt != tc.receipt {
					t.Fatalf("receipt changed: %q %v", receipt, err)
				}
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				after, err := r.Turn(turn.ID)
				if err != nil || after.State != domain.RunUnknown || after.Process != turn.Process {
					t.Fatalf("interrupted turn changed: %+v %v", after, err)
				}
				wake, err := r.Wakeup(turn.WakeupID)
				if err != nil || wake.State != domain.WakeupClaimed || wake.RetryOfTurnID != "" {
					t.Fatalf("old wakeup was released: %+v %v", wake, err)
				}
				claims, err := r.Claims(turn.ID)
				if err != nil || len(claims) != 1 || claims[0].Key != "workspace:held" {
					t.Fatalf("old claim was lost: %+v %v", claims, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRetiredNativeExecutionSuppressesPendingWakeup(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "执行成员", domain.Permanent)
	at := time.Now().UTC()
	persistQueuedInputs(t, f, f.scope, []queuedInput{
		{member.ID, "retired", "verification:retired", at},
		{member.ID, "普通聊天", "message", at.Add(time.Second)},
	})
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := runInput(t, nextRun(t, f.p)); got != "普通聊天" {
		t.Fatalf("unexpected provider input: %q", got)
	}
	waitFor(t, func() bool {
		var state domain.WakeupState
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			wake, err := r.Wakeup("wakeup:retired")
			state = wake.State
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return state == domain.WakeupSuppressed
	})
}
