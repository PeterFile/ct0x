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

func TestBrowserReadExcludedFromCurrentAndPriorTasks(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		requireOK(t, err)
		node, err := tx.DefaultExecutionNode()
		requireOK(t, err)
		requireOK(t, tx.SaveBot(domain.Bot{ID: "bot", Name: "助手", WorkspaceID: w.ID, CreatedAt: f.at, UpdatedAt: f.at}))
		requireOK(t, tx.InsertDirectChat(domain.DirectChat{ID: "chat", DirectChatInput: domain.DirectChatInput{Title: "私聊", BotID: "bot"}, WorkspaceID: w.ID, NodeID: node, OwnerID: domain.LocalUser, CreatedAt: f.at, UpdatedAt: f.at}))
		appendTurn := func(id domain.ID, web bool) domain.DirectTurn {
			t.Helper()
			msg, err := tx.InsertDirectMessage(domain.Message{ID: id + "-input", DirectChatID: "chat", SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "汇总销售日报", CreatedAt: f.at})
			requireOK(t, err)
			requireOK(t, tx.EnqueueDirectTurn(id, msg))
			requireOK(t, tx.RecordDirectInput(id, domain.DirectLocalInput, "reports"))
			if web {
				requireOK(t, tx.InsertBrowserRead(domain.BrowserRead{TurnID: id, Revision: "device", Binding: "approved message", ExpiresAt: f.at.Add(time.Minute)}))
			}
			turn, err := tx.DirectTurn(id)
			requireOK(t, err)
			if turn.Origin != domain.DirectLocalInput || (turn.BrowserRead != nil) != web {
				t.Fatal("错误标为本机输入的网页记录丢失", id)
			}
			turn.State, turn.AcceptedAt = domain.RunSucceeded, &f.at
			turn.Receipt = &domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &f.at, FinishedAt: &f.at, WriteEvidence: domain.WriteNoneConfirmed,
				Provider: &domain.ProviderRunEvidence{Outcome: domain.ModelResponse, ObservedAt: f.at}}
			requireOK(t, tx.UpdateDirectTurn(turn, ""))
			return turn
		}
		check := func(turn domain.DirectTurn, want bool) {
			t.Helper()
			matched, err := tx.RepeatedDirectTask(turn, f.at.Add(-time.Hour))
			requireOK(t, err)
			if matched != want {
				t.Fatalf("%s 任务建议得到了 %v，期望 %v", turn.ID, matched, want)
			}
		}
		appendTurn("ordinary-1", false)
		appendTurn("read-1", true)
		check(appendTurn("ordinary-2", false), false)
		read := appendTurn("read-2", true)
		check(read, false)
		reply, err := tx.InsertDirectMessage(domain.Message{ID: "old-reply", DirectChatID: read.ChatID, SenderID: "bot", SourceKind: domain.SourceMember, CreatedAt: f.at})
		requireOK(t, err)
		requireOK(t, tx.InsertDirectTeamPlan(domain.DirectTeamPlan{SourceTurnID: read.ID, ChatID: read.ChatID, MessageID: reply.ID, SourceVersion: f.at, State: domain.DirectTeamPending, ExpiresAt: f.at.Add(time.Hour)}))
		stored, err := tx.DirectMessage(read.ChatID, reply.ID)
		requireOK(t, err)
		if _, err := tx.DirectTeamPlan(read.ChatID, reply.ID); !errors.Is(err, domain.NotFound) || stored.HasTeamPlan {
			t.Fatal("网页轮次的旧方案仍可操作", err)
		}
		requireOK(t, tx.InsertDirectRoutine(domain.DirectRoutine{SourceTurnID: read.ID, SourceID: read.MessageID, ChatID: read.ChatID,
			MessageID: reply.ID, State: "pending", BotVersion: f.at, ExpiresAt: f.at.Add(time.Hour)}))
		stored, err = tx.DirectMessage(read.ChatID, reply.ID)
		requireOK(t, err)
		if _, err := tx.DirectRoutine(read.ChatID, reply.ID); !errors.Is(err, domain.NotFound) || stored.HasRoutine {
			t.Fatal("网页轮次的旧定时提案仍可操作", err)
		}
		read.BrowserRead = nil
		check(read, false)
		appendTurn("read-3", true)
		appendTurn("read-4", true)
		probe := appendTurn("ordinary-3", false)
		check(probe, true)
		history, err := tx.DirectContext(probe.ChatID, 0, probe.ContextThrough)
		requireOK(t, err)
		if len(history) != 2 || history[0].ID != "ordinary-1-input" || history[1].ID != "ordinary-2-input" {
			t.Fatal("普通任务上下文混入网页或遗漏正常工作")
		}
		return nil
	}))
}
