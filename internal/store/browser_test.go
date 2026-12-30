package store

import (
	"errors"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBrowserReadConsumesOnlyMatchingApprovalOnce(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	read := domain.BrowserRead{TurnID: "turn", Revision: "device", Binding: "bound message and provider", ExpiresAt: f.at.Add(time.Minute)}
	approval := domain.BrowserGrant{TurnID: read.TurnID, Document: "document", Digest: "digest", ExpiresAt: f.at.Add(30 * time.Second)}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		requireOK(t, err)
		node, err := tx.DefaultExecutionNode()
		requireOK(t, err)
		requireOK(t, tx.SaveBot(domain.Bot{ID: "bot", Name: "助手", WorkspaceID: w.ID, CreatedAt: f.at, UpdatedAt: f.at}))
		requireOK(t, tx.InsertDirectChat(domain.DirectChat{ID: "chat", DirectChatInput: domain.DirectChatInput{Title: "私聊", BotID: "bot"}, WorkspaceID: w.ID, NodeID: node, OwnerID: domain.LocalUser, CreatedAt: f.at, UpdatedAt: f.at}))
		msg, err := tx.InsertDirectMessage(domain.Message{ID: "original", DirectChatID: "chat", SenderID: domain.LocalUser, SourceKind: domain.SourceUser, CreatedAt: f.at})
		requireOK(t, err)
		requireOK(t, tx.EnqueueDirectTurn(read.TurnID, msg))
		requireOK(t, tx.InsertBrowserRead(read))
		turn, err := tx.DirectTurn(read.TurnID)
		requireOK(t, err)
		turn.State, turn.ClaimToken = domain.RunStarting, "claim"
		requireOK(t, tx.UpdateDirectTurn(turn, ""))
		if err := tx.ConsumeBrowserRead(read, approval, "claim", f.at); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatal("accepted an unissued grant", err)
		}
		if err := tx.GrantBrowserRead(read, approval, "claim", approval.ExpiresAt); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatal("issued an expired grant", err)
		}
		requireOK(t, tx.GrantBrowserRead(read, approval, "claim", f.at))
		if err := tx.GrantBrowserRead(read, approval, "claim", f.at); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatal("issued two grants", err)
		}
		return nil
	}))
	consume := func(request domain.BrowserRead, g domain.BrowserGrant, claim string, at time.Time) error {
		return f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.ConsumeBrowserRead(request, g, claim, at) })
	}
	tampered := read
	tampered.Binding = "other chat"
	another := approval
	another.Document = "other document"
	changed := approval
	changed.Digest = "different selection"
	for _, err := range []error{
		consume(read, approval, "claim", approval.ExpiresAt), consume(tampered, approval, "claim", f.at), consume(read, another, "claim", f.at), consume(read, changed, "claim", f.at), consume(read, approval, "other", f.at),
	} {
		if !errors.Is(err, domain.PreconditionFailed) {
			t.Fatal("accepted wrong grant", err)
		}
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { results <- consume(read, approval, "claim", f.at) })
	}
	wg.Wait()
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, domain.PreconditionFailed) {
		t.Fatal("expected exactly one delivery", first, second)
	}
}
