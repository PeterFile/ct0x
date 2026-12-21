package store

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSessionLogGroupsBeforePaging(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s, at := f.scope, f.at
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, session := range []domain.ID{"first", "next"} {
			requireOK(t, tx.SaveSession(domain.Session{ID: session, Scope: s, MemberID: "owner", ProviderID: "codex", NativeSessionID: "new", CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		}
		for i, native := range []string{"old", "new", "old", "old", "", ""} {
			id := domain.ID(string(rune('a' + i)))
			m := f.message(id)
			m.Content = "需求" + string(id)
			_, err := tx.InsertMessage(m)
			requireOK(t, err)
			requireOK(t, tx.InsertDelivery(domain.Delivery{ID: id, Scope: s, MessageID: id, RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
			requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: id, Scope: s, DeliveryID: id, MemberID: "owner", State: domain.WakeupPending, Reason: "delivery", CreatedAt: at, UpdatedAt: at}))
			receipt := &domain.ExecutionReceipt{State: domain.RunSucceeded, NativeSessionID: native, FinishedAt: &at, Usage: &domain.Usage{InputTokens: 10, OutputTokens: 2}}
			turn := domain.Turn{ID: id, Scope: s, SessionID: "first", MemberID: "owner", DeliveryID: id, WakeupID: id, ClaimToken: "claim", State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at, Receipt: receipt}
			switch i {
			case 0:
				turn.State = domain.RunFailed
				receipt.Tools = []domain.LiveToolActivity{{State: domain.LiveToolFailed}}
			case 2:
				receipt.UsageCalls = []domain.UsageCall{{Time: at, UsageTokens: domain.UsageTokens{Input: 7}}, {Time: at, UsageTokens: domain.UsageTokens{Output: 3}}}
			case 3:
				turn.SessionID = "next"
			case 4:
				turn.SessionID = ""
			case 5:
				turn.State, turn.Receipt, turn.AcceptedNativeID = domain.RunRunning, nil, "new"
			}
			requireOK(t, tx.InsertTurn(turn))
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		q := domain.SessionLogQuery{PageQuery: domain.PageQuery{Limit: 1}}
		for i, want := range []domain.ID{"f", "e", "d", "c"} {
			page, err := r.SessionLogs(q)
			requireOK(t, err)
			if len(page.Items) != 1 || page.Items[0].ID != want || (page.NextCursor == "") != (i == 3) {
				t.Fatalf("page %d: %+v", i, page)
			}
			log := page.Items[0]
			if log.Native != (want != "e") || log.Rounds != []int{2, 1, 1, 2}[i] {
				t.Fatalf("wrong identity %+v", log)
			}
			if want == "f" && log.IncompleteUsageRuns != 1 {
				t.Fatalf("running round counted as measured %+v", log)
			}
			if want == "c" && (log.IncompleteUsageRuns != 0 || log.Preview != "需求a" || log.FirstRunID != "a" || log.FailedRounds != 1 || !log.FailedTools || log.Usage.Input != 17 || log.Usage.Output != 5 || log.Usage.Calls != 2 || log.Usage.Aggregates != 1) {
				t.Fatalf("wrong totals %+v", log)
			}
			q.Before = page.NextCursor
		}
		q.AnchorRunID = "a"
		for _, want := range []domain.ID{"c", "a"} {
			page, err := r.SessionLogs(q)
			requireOK(t, err)
			if len(page.Items) != 1 || page.Items[0].ID != want || page.Items[0].Rounds != 1 {
				t.Fatalf("wrong round %+v", page)
			}
			q.Before = page.NextCursor
		}
		q.SessionID = "next"
		page, err := r.SessionLogs(q)
		requireOK(t, err)
		if len(page.Items) > 0 {
			t.Fatal("crossed session generation")
		}
		q.Before = "invalid"
		if _, err := r.SessionLogs(q); !errors.Is(err, domain.Invalid) {
			t.Fatalf("invalid cursor: %v", err)
		}
		return nil
	}))
}
