package store

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestReplyStepsFollowOnlyThePublishedMessage(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	messages := []domain.ID{"reply", "earlier", "latest", "also-sent", "plain", "different-member", "different-channel", "unknown", "failed"}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range messages {
			m := f.message(id)
			m.SourceKind, m.SenderID = domain.SourceMember, "owner"
			if id == "different-member" {
				m.SenderID = "worker"
			}
			if id == "different-channel" {
				m.ChannelID = "c2"
			}
			_, err := tx.InsertMessage(m)
			requireOK(t, err)
		}
		for _, id := range []domain.ID{"reply", "sent", "plain", "different-member", "different-channel", "unknown", "failed"} {
			trigger, err := tx.InsertMessage(f.message("trigger-" + id))
			requireOK(t, err)
			requireOK(t, tx.InsertDelivery(domain.Delivery{ID: id, Scope: f.scope, MessageID: trigger.ID,
				RecipientMemberID: "owner", State: domain.DeliveryAccepted, CreatedAt: f.at}))
			requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: id, Scope: f.scope, DeliveryID: id, MemberID: "owner",
				Reason: "message", State: domain.WakeupSettled, CreatedAt: f.at, UpdatedAt: f.at}))
			receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Tools: []domain.LiveToolActivity{
				{Index: 1, State: domain.LiveToolSucceeded}, {Index: 2, State: domain.LiveToolFailed},
				{Index: 3, State: domain.LiveToolPending, Uncertain: true},
			}}
			reply := id
			if id == "plain" {
				receipt.Tools = nil
			}
			if id == "sent" || id == "failed" || id == "unknown" {
				reply = ""
			}
			if id == "failed" || id == "unknown" {
				receipt.State = domain.RunState(id)
			}
			requireOK(t, tx.InsertTurn(domain.Turn{ID: "turn-" + id, Scope: f.scope, MemberID: "owner", DeliveryID: id,
				WakeupID: id, State: receipt.State, ClaimToken: string(id), ReplyMessageID: reply, Receipt: &receipt,
				CreatedAt: f.at, UpdatedAt: f.at}))
		}
		for _, id := range []domain.ID{"earlier", "latest", "also-sent", "unknown", "failed"} {
			turn := domain.ID("turn-sent")
			if id == "failed" || id == "unknown" {
				turn = "turn-" + id
			} else if id == "also-sent" {
				turn = "turn-reply"
			}
			requireOK(t, tx.InsertAudit(domain.AuditEvent{ID: id, Scope: f.scope, ActorID: "owner", EntityType: "turn",
				EntityID: turn, Type: "run_message", Payload: []byte(asJSON(map[string]domain.ID{"message_id": id})), CreatedAt: f.at}))
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, id := range messages {
			scope := f.scope
			if id == "different-channel" {
				scope.ChannelID = "c2"
			}
			for _, include := range []bool{true, false} {
				page, err := r.History(scope, domain.HistoryQuery{MessageID: id, IncludeReplySteps: include})
				requireOK(t, err)
				if len(page.Items) != 1 {
					t.Fatalf("missing message %s", id)
				}
				got := page.Items[0].ReplySteps
				turn := map[domain.ID]domain.ID{"reply": "turn-reply", "latest": "turn-sent"}[id]
				state := domain.RunSucceeded
				if id == "failed" || id == "unknown" {
					turn, state = "turn-"+id, domain.RunState(id)
				}
				if include && turn != "" {
					if got == nil || got.TurnID != turn || got.State != state || got.Count != 3 || got.Failed != 1 || got.Uncertain != 1 {
						t.Fatalf("wrong steps for %s: %+v", id, got)
					}
					if got.ElapsedMS != nil {
						t.Fatalf("未收到完成时间时不应显示耗时 %s: %+v", id, got)
					}
				} else if got != nil {
					t.Fatalf("unexpected steps for %s: %+v", id, got)
				}
			}
		}
		return nil
	}))
}
