package store

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRootBudgetUsageExcludesSuppressedAndNotStarted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveMember(domain.Member{
			ID: "designer", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			MemberInput: domain.MemberInput{Name: "designer", Role: "worker", Lifecycle: domain.Permanent},
			Status:      domain.MemberActive, JoinKind: domain.ManualJoin, CreatedAt: f.at,
		}))
		for _, id := range []domain.ID{"root", "msg-suppressed", "msg-not-started", "msg-active", "msg-retried"} {
			_, err := tx.InsertMessage(f.message(id))
			requireOK(t, err)
		}
		requireOK(t, tx.SaveSession(domain.Session{
			ID: "sess-worker", Scope: f.scope, MemberID: "worker", ProviderID: "test", Generation: 1,
			CompactionState: domain.CompactionIdle, CreatedAt: f.at, UpdatedAt: f.at,
		}))
		requireOK(t, tx.SaveSession(domain.Session{
			ID: "sess-designer", Scope: f.scope, MemberID: "designer", ProviderID: "test", Generation: 1,
			CompactionState: domain.CompactionIdle, CreatedAt: f.at, UpdatedAt: f.at,
		}))

		suppressed := insertTestDiscussionWake(t, f, tx, "msg-suppressed", "worker", "discussion_invitation")
		suppressed.State = domain.WakeupSuppressed
		requireOK(t, tx.SaveWakeup(suppressed))
		requireOK(t, tx.InsertRootBudgetActivity(domain.RootBudgetActivity{
			Scope: f.scope, DeliveryID: suppressed.DeliveryID, RootMessageID: "root",
			ActorID: "owner", RecipientID: "worker", DiscussionHops: 1, Directed: true,
		}))

		notStarted := insertTestDiscussionWake(t, f, tx, "msg-not-started", "worker", "discussion_invitation")
		notStarted.State = domain.WakeupSettled
		requireOK(t, tx.SaveWakeup(notStarted))
		requireOK(t, tx.InsertRootBudgetActivity(domain.RootBudgetActivity{
			Scope: f.scope, DeliveryID: notStarted.DeliveryID, RootMessageID: "root",
			ActorID: "owner", RecipientID: "worker", DiscussionHops: 1, Directed: true,
		}))
		requireOK(t, tx.InsertTurn(domain.Turn{
			ID: "turn-not-started", Scope: f.scope, SessionID: "sess-worker", MemberID: "worker",
			DeliveryID: notStarted.DeliveryID, WakeupID: notStarted.ID, ClaimToken: "tok-not-started",
			State: domain.RunNotStarted, CreatedAt: f.at, UpdatedAt: f.at.Add(5 * time.Minute),
		}))

		retried := insertTestDiscussionWake(t, f, tx, "msg-retried", "designer", "discussion_invitation")
		retried.State = domain.WakeupSettled
		requireOK(t, tx.SaveWakeup(retried))
		requireOK(t, tx.InsertRootBudgetActivity(domain.RootBudgetActivity{
			Scope: f.scope, DeliveryID: retried.DeliveryID, RootMessageID: "root",
			ActorID: "owner", RecipientID: "designer", DiscussionHops: 1, Directed: true,
		}))
		requireOK(t, tx.InsertTurn(domain.Turn{
			ID: "turn-retry-1", Scope: f.scope, SessionID: "sess-designer", MemberID: "designer",
			DeliveryID: retried.DeliveryID, WakeupID: retried.ID, ClaimToken: "tok-retry-1",
			State: domain.RunNotStarted, CreatedAt: f.at, UpdatedAt: f.at.Add(3 * time.Minute),
		}))
		requireOK(t, tx.InsertTurn(domain.Turn{
			ID: "turn-retry-2", Scope: f.scope, SessionID: "sess-designer", MemberID: "designer",
			DeliveryID: retried.DeliveryID, WakeupID: retried.ID, ClaimToken: "tok-retry-2",
			State: domain.RunSucceeded, CreatedAt: f.at.Add(4 * time.Minute), UpdatedAt: f.at.Add(6 * time.Minute),
		}))

		active := insertTestDiscussionWake(t, f, tx, "msg-active", "worker", "discussion_invitation")
		requireOK(t, tx.InsertRootBudgetActivity(domain.RootBudgetActivity{
			Scope: f.scope, DeliveryID: active.DeliveryID, RootMessageID: "root",
			ActorID: "owner", RecipientID: "worker", DiscussionHops: 1, Directed: true,
		}))
		return nil
	}))

	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		usage, err := r.RootBudgetUsage(f.scope, "root", "owner", "worker", f.at.Add(10*time.Minute))
		requireOK(t, err)
		if usage.DirectedWakeups != 2 {
			t.Fatalf("DirectedWakeups = %d, want 2 (pending + retried succeeded; excluding suppressed and not_started-only)", usage.DirectedWakeups)
		}
		if usage.PairWakeups != 1 {
			t.Fatalf("PairWakeups(owner, worker) = %d, want 1 (only pending active wake)", usage.PairWakeups)
		}
		if usage.Turns != 1 || usage.FinishedTurns != 1 {
			t.Fatalf("Turns = %d, FinishedTurns = %d, want 1/1 (not_started turns excluded)", usage.Turns, usage.FinishedTurns)
		}
		if usage.RunTime != 2*time.Minute {
			t.Fatalf("RunTime = %v, want 2m (only succeeded turn)", usage.RunTime)
		}
		return nil
	}))
}

func TestMessageQueueStateDistinguishesSuppressedFromSettled(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, tc := range []struct {
			id     domain.ID
			states []domain.WakeupState
		}{
			{"m-settled", []domain.WakeupState{domain.WakeupSettled}},
			{"m-suppressed", []domain.WakeupState{domain.WakeupSuppressed}},
			{"m-mixed", []domain.WakeupState{domain.WakeupSettled, domain.WakeupSuppressed}},
		} {
			m, err := tx.InsertMessage(f.message(tc.id))
			requireOK(t, err)
			requireOK(t, tx.SaveDispatch(domain.DispatchIntent{
				Sequence: m.Sequence, SourceID: "src-" + tc.id, MessageID: tc.id, Scope: f.scope,
				State: "routed", CreatedAt: f.at, Input: &domain.MessageInput{Content: m.Content},
			}))
			members := []domain.ID{"owner", "worker"}
			for i, st := range tc.states {
				w := insertTestDiscussionWake(t, f, tx, tc.id, members[i], "message")
				w.State = st
				requireOK(t, tx.SaveWakeup(w))
			}
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, tc := range []struct {
			id   domain.ID
			want string
		}{
			{"m-settled", "settled"},
			{"m-suppressed", "suppressed"},
			{"m-mixed", "suppressed"},
		} {
			m, err := r.Message(f.scope, tc.id)
			requireOK(t, err)
			if m.Route == nil || m.Route.QueueState != tc.want {
				t.Fatalf("message %s route = %+v, want queue_state %q", tc.id, m.Route, tc.want)
			}
		}
		return nil
	}))
}
