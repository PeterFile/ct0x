package store

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelHistoryExecutionNeighbors(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s, at := f.scope, f.at
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"one", "other"} {
			m, err := tx.InsertMessage(f.message(id))
			requireOK(t, err)
			requireOK(t, tx.InsertDelivery(domain.Delivery{ID: id, Scope: s, MessageID: m.ID, RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
			requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: id, Scope: s, DeliveryID: id, MemberID: "owner", State: domain.WakeupPending, Reason: "delivery", CreatedAt: at, UpdatedAt: at}))
			receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, NativeSessionID: "private-receipt", FinishedAt: &at, ToolsCropped: true}
			for i, name := range []string{"读取", "核对", "验证"} {
				receipt.Tools = append(receipt.Tools, domain.LiveToolActivity{Index: i + 1, Kind: domain.LiveRead, State: domain.LiveToolSucceeded, LiveToolDetails: domain.LiveToolDetails{Summary: string(id) + name + " CSV"}})
			}
			requireOK(t, tx.InsertTurn(domain.Turn{ID: id, Scope: s, MemberID: "owner", DeliveryID: id, WakeupID: id, ClaimToken: "private-claim" + string(id), State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at, Receipt: &receipt}))
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		result, err := r.ChannelHistory(s, domain.ToolReadHistoryInput{Query: "one核对"})
		requireOK(t, err)
		if len(result.Items) != 1 || result.Items[0].TurnID != "one" || !result.Items[0].Incomplete || result.Items[0].Kind != "execution" {
			t.Fatal("missing execution evidence")
		}
		nearby, err := r.ChannelHistory(s, domain.ToolReadHistoryInput{SourceID: result.Items[0].SourceID, Around: 1})
		requireOK(t, err)
		if len(nearby.Items) != 3 || !strings.Contains(nearby.Items[0].Content, "one读取") || !strings.Contains(nearby.Items[2].Content, "one验证") {
			t.Fatal("neighbors leaked another turn")
		}
		hidden, err := r.ChannelHistory(s, domain.ToolReadHistoryInput{Query: "private"})
		requireOK(t, err)
		if len(hidden.Items) != 0 {
			t.Fatal("nonpublic receipt indexed")
		}
		return nil
	}))
}

func TestChannelHistoryPageAndExactRead(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	text := strings.Repeat("很长的原话", 7000) + "CSV 结论"
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"earlier", "later"} {
			m := f.message(id)
			m.Content = text
			if _, err := tx.InsertMessage(m); err != nil {
				return err
			}
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		q := domain.ToolReadHistoryInput{Query: "CSV 结论", ToolPage: domain.ToolPage{Limit: 1}}
		first, err := r.ChannelHistory(f.scope, q)
		requireOK(t, err)
		if len(first.Items) != 1 || first.NextCursor == "" || !first.Items[0].Truncated || first.Items[0].Content == text {
			t.Fatal("unbounded history preview")
		}
		q.Before = first.NextCursor
		next, err := r.ChannelHistory(f.scope, q)
		requireOK(t, err)
		if len(next.Items) != 1 || next.NextCursor != "" || next.Items[0].ID == first.Items[0].ID {
			t.Fatal("lost or repeated source on timestamp tie")
		}
		exact, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{SourceID: first.Items[0].SourceID})
		requireOK(t, err)
		if len(exact.Items) != 1 || !exact.Items[0].Truncated || exact.Items[0].NextOffset == 0 {
			t.Fatal("missing continuation offset")
		}
		rest, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{SourceID: first.Items[0].SourceID, Offset: exact.Items[0].NextOffset})
		requireOK(t, err)
		if len(rest.Items) != 1 || rest.Items[0].NextOffset != 0 || exact.Items[0].Content+rest.Items[0].Content != text {
			t.Fatal("source chunks lost text")
		}
		return nil
	}))
}
