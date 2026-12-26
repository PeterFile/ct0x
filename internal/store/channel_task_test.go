package store

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelAndTaskLanesClaimConcurrently(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	const owner domain.ID = "owner"
	s := f.scope
	at := f.at
	type candidate struct {
		turn domain.Turn
		wake domain.Wakeup
	}
	var candidates []candidate
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"csv", "report"} {
			task := domain.Task{ID: id, ProjectID: s.ProjectID, ChannelID: s.ChannelID,
				TaskInput: domain.TaskInput{Title: string(id), Requirement: "完成", Kind: domain.CodingTask},
				Revision:  1, Status: domain.TaskOpen, CreatedAt: at}
			requireOK(t, tx.SaveTask(task))
		}
		for i, task := range []domain.ID{"", "", "csv", "report"} {
			id := domain.ID(fmt.Sprintf("lane-%d", i))
			message, err := tx.InsertMessage(f.message(id))
			requireOK(t, err)
			delivery := domain.Delivery{ID: id, Scope: s, MessageID: message.ID, RecipientMemberID: owner, State: domain.DeliveryQueued, CreatedAt: at}
			requireOK(t, tx.InsertDelivery(delivery))
			wake := domain.Wakeup{ID: id, Scope: s, DeliveryID: id, MemberID: owner, TaskID: task, Reason: "message",
				State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at}
			requireOK(t, tx.SaveWakeup(wake))
			session := domain.Session{ID: id, Scope: s, MemberID: owner, TaskID: task, ProviderID: "codex",
				CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
			requireOK(t, tx.SaveSession(session))
			turn := domain.Turn{ID: id, Scope: s, SessionID: id, MemberID: owner, TaskID: task, WakeupID: id, DeliveryID: id,
				ClaimToken: string(id), State: domain.RunStarting, ContextThrough: message.Sequence, CreatedAt: at, UpdatedAt: at}
			candidates = append(candidates, candidate{turn: turn, wake: wake})
		}
		return nil
	}))
	start := make(chan struct{})
	results := make(chan error, len(candidates))
	for _, item := range candidates {
		go func() {
			<-start
			results <- f.db.Update(f.ctx, func(tx domain.Transaction) error {
				if err := tx.InsertTurn(item.turn); err != nil {
					return err
				}
				item.wake.State = domain.WakeupClaimed
				return tx.SaveWakeup(item.wake)
			})
		}()
	}
	close(start)
	var success, conflicts int
	for range candidates {
		err := <-results
		switch {
		case err == nil:
			success++
		case errors.Is(err, domain.Conflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if success != 3 || conflicts != 1 {
		t.Fatalf("claims=%d conflicts=%d, want 3,1", success, conflicts)
	}
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		runs, err := r.ActiveTurns()
		requireOK(t, err)
		for _, turn := range runs {
			wakes, err := r.TurnWakeups(turn.ID)
			requireOK(t, err)
			if len(wakes) != 1 || wakes[0].ID != turn.WakeupID || wakes[0].TaskID != turn.TaskID || wakes[0].State != domain.WakeupClaimed {
				t.Fatalf("turn %+v batch %+v", turn, wakes)
			}
		}
		chat, err := r.MemberSession(s, owner, "")
		requireOK(t, err)
		if chat.Generation != 2 {
			t.Fatalf("latest chat generation %+v", chat)
		}
		return nil
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		turn, err := tx.Turn("lane-2")
		requireOK(t, err)
		if err := tx.InsertTurnWakeup(turn.ID, "lane-3"); !errors.Is(err, domain.Conflict) {
			t.Fatalf("other task's wakeup bound to batch: %v", err)
		}
		return nil
	}))
}

func TestTaskMessagesReadLateLinksOnceAndFenceScope(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	var original, later domain.Message
	var first domain.TaskMessageLink
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveTask(domain.Task{ID: "csv", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskInput: domain.TaskInput{Title: "CSV", Requirement: "保留表头", Kind: domain.CodingTask},
			Revision:  1, Status: domain.TaskOpen, CreatedAt: f.at}))
		var err error
		m := f.message("original")
		m.Content = "保留旧版 CSV 表头"
		original, err = tx.InsertMessage(m)
		requireOK(t, err)
		for i := range 200 {
			_, err = tx.InsertMessage(f.message(domain.ID(fmt.Sprintf("闲聊-%03d", i))))
			requireOK(t, err)
		}
		later, err = tx.InsertMessage(f.message("current"))
		requireOK(t, err)
		first, err = tx.LinkTaskMessage(domain.TaskMessageLink{Scope: s, TaskID: "csv", MessageID: later.ID,
			LinkedBy: domain.LocalUser, Reason: "开始修复", CreatedAt: f.at})
		return err
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		link := domain.TaskMessageLink{Scope: s, TaskID: "csv", MessageID: original.ID, LinkedBy: domain.LocalUser, Reason: "补充依据", CreatedAt: f.at}
		saved, err := tx.LinkTaskMessage(link)
		requireOK(t, err)
		again, err := tx.LinkTaskMessage(link)
		requireOK(t, err)
		if again.Sequence != saved.Sequence || again.Sequence <= first.Sequence {
			t.Fatalf("link replay=%+v first=%+v", again, first)
		}
		outside := f.message("outside")
		outside.Scope = domain.Scope{ProjectID: "other", ChannelID: "oc"}
		_, err = tx.InsertMessage(outside)
		requireOK(t, err)
		link.MessageID = outside.ID
		if _, err := tx.LinkTaskMessage(link); !errors.Is(err, domain.Invalid) {
			t.Fatalf("linked other channel's message: %v", err)
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		past, err := r.TaskMessages(s, "csv", 0, first.Sequence)
		requireOK(t, err)
		next, err := r.TaskMessages(s, "csv", first.Sequence, 0)
		requireOK(t, err)
		if len(past) != 1 || past[0].Message.ID != later.ID || len(next) != 1 || next[0].Message.ID != original.ID {
			t.Fatalf("fixed events=%+v, new events=%+v", past, next)
		}
		found, err := r.TaskHistory(s, "csv", domain.HistoryQuery{Text: "CSV"})
		requireOK(t, err)
		noise, err := r.TaskHistory(s, "csv", domain.HistoryQuery{Text: "闲聊"})
		requireOK(t, err)
		if len(found.Items) != 1 || found.Items[0].ID != original.ID || len(noise.Items) != 0 {
			t.Fatalf("search result=%+v noise=%+v", found, noise)
		}
		return nil
	}))
}

func TestClosedTaskArchivesOnlyItsWorkSessions(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	task := domain.Task{ID: "csv", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
		TaskInput: domain.TaskInput{Title: "CSV", Requirement: "保留表头", Kind: domain.CodingTask},
		Revision:  1, Status: domain.TaskOpen, CreatedAt: f.at}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveTask(task))
		for _, id := range []domain.ID{"chat", "work"} {
			session := domain.Session{ID: id, Scope: s, MemberID: "owner", ProviderID: "codex",
				CompactionState: domain.CompactionIdle, CreatedAt: f.at, UpdatedAt: f.at}
			if id == "work" {
				session.TaskID = task.ID
			}
			requireOK(t, tx.SaveSession(session))
		}
		task.Status, task.CancelledAt = domain.TaskCancelled, &f.at
		requireOK(t, tx.SaveTask(task))
		chat, err := tx.Session(s, "chat")
		requireOK(t, err)
		work, err := tx.Session(s, "work")
		requireOK(t, err)
		if chat.ArchivedAt != nil || work.ArchivedAt == nil || !work.ArchivedAt.Equal(f.at) {
			t.Fatalf("chat=%+v work=%+v", chat, work)
		}
		work.ID, work.Generation = "future", 2
		if err := tx.SaveSession(work); !errors.Is(err, domain.Conflict) {
			t.Fatalf("opened a new session for a closed task: %v", err)
		}
		return nil
	}))
}

func pendingChatSteer(t *testing.T, tx domain.Transaction, f testFixture) domain.Message {
	t.Helper()
	s, at := f.scope, f.at
	msg, err := tx.InsertMessage(f.message("before"))
	requireOK(t, err)
	requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "delivery", Scope: s, MessageID: msg.ID,
		RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
	requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "wake", Scope: s, DeliveryID: "delivery", MemberID: "owner", State: domain.WakeupClaimed,
		Reason: "message", CreatedAt: at, UpdatedAt: at}))
	requireOK(t, tx.SaveSession(domain.Session{ID: "session", Scope: s, MemberID: "owner", Generation: 1, ProviderID: "codex",
		CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
	requireOK(t, tx.InsertTurn(domain.Turn{ID: "turn", Scope: s, MemberID: "owner", SessionID: "session",
		DeliveryID: "delivery", WakeupID: "wake", State: domain.RunRunning, ClaimToken: "token", CreatedAt: at, UpdatedAt: at}))
	steer, err := tx.InsertMessage(f.message("steer"))
	requireOK(t, err)
	requireOK(t, tx.InsertMessageSteer(domain.SteerRecord{Scope: s, MessageID: steer.ID, TurnID: "turn", SessionID: "session",
		MemberID: "owner", Generation: 1, ClaimToken: "token", Target: domain.SteerTarget{NativeSessionID: "native", NativeTurnID: "reply"},
		State: domain.SteerStatePending, UpdatedAt: at}))
	return steer
}

func TestRejectedSteerShowsReassignedRecipientWithEqualDeliveryTimes(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		steer := pendingChatSteer(t, tx, f)
		requireOK(t, tx.UpdateMessageSteer(steer.ID, domain.SteerStatePending, domain.SteerStateSending, f.at))
		requireOK(t, tx.UpdateMessageSteer(steer.ID, domain.SteerStateSending, domain.SteerStateRejected, f.at))
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "z-original", Scope: f.scope, MessageID: steer.ID,
			RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: f.at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "original", Scope: f.scope, DeliveryID: "z-original", MemberID: "owner",
			State: domain.WakeupSuppressed, Reason: "message", CreatedAt: f.at, UpdatedAt: f.at}))
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "a-replacement", Scope: f.scope, MessageID: steer.ID,
			RecipientMemberID: "worker", State: domain.DeliveryAccepted, CreatedAt: f.at, AckedAt: &f.at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "replacement", Scope: f.scope, DeliveryID: "a-replacement", MemberID: "worker",
			State: domain.WakeupSettled, Reason: "message", CreatedAt: f.at, UpdatedAt: f.at}))
		requireOK(t, tx.RecordDeadLetterAction(domain.DeadLetter{ID: "original-failure", Message: steer,
			Stage: domain.DeadLetterDelivery, FailedAt: f.at, RecipientMemberIDs: []domain.ID{"owner"}, DeliveryID: "z-original"},
			domain.DeadLetterReplayed, []domain.ID{"worker"}, f.at))
		visible, err := tx.Message(f.scope, steer.ID)
		requireOK(t, err)
		r := visible.Route
		if r == nil || !reflect.DeepEqual(r.RecipientMemberIDs, []domain.ID{"worker"}) || len(r.DeliveryOutcomes) != 1 ||
			r.DeliveryOutcomes[0].RecipientMemberID != "worker" || r.DeliveryOutcomes[0].DeliveryID != "a-replacement" ||
			r.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered || r.QueueState != "settled" {
			t.Fatalf("改派后的收件人和回执不一致 %+v", r)
		}
		return nil
	}))
}

func TestChatSteerReceiptProjectsWithoutOrdinaryDispatch(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	at := f.at
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		steer := pendingChatSteer(t, tx, f)
		for _, stage := range []struct {
			old, next domain.SteerState
			status    domain.MessageRouteStatus
		}{
			{domain.SteerStatePending, domain.SteerStateSending, domain.MessageRoutePending},
			{domain.SteerStateSending, domain.SteerStateUnknown, domain.MessageRoutePending},
			{domain.SteerStateUnknown, domain.SteerStateAccepted, domain.MessageRouteResolved},
		} {
			requireOK(t, tx.UpdateMessageSteer(steer.ID, stage.old, stage.next, at))
			visible, err := tx.Message(s, steer.ID)
			requireOK(t, err)
			batch, err := tx.MessagesByID(s, []domain.ID{steer.ID})
			requireOK(t, err)
			if !reflect.DeepEqual(batch[steer.ID], visible) {
				t.Fatal("批量读取未保留当前追加输入回执")
			}
			if visible.Route == nil || visible.Route.SteerState != stage.next || visible.Route.Status != stage.status ||
				len(visible.Route.RecipientMemberIDs) != 1 || visible.Route.RecipientMemberIDs[0] != "owner" {
				t.Fatalf("projected receipt %+v, expected %+v", visible.Route, stage)
			}
		}
		return nil
	}))
}

func TestTaskHistoryQuoteFollowsTaskLinkAuthorization(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveTask(domain.Task{ID: "csv", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskInput: domain.TaskInput{Title: "CSV", Requirement: "保留表头", Kind: domain.CodingTask},
			Revision:  1, Status: domain.TaskOpen, CreatedAt: f.at}))
		unlinked := f.message("unlinked")
		unlinked.Content = "频道闲聊详情"
		_, err := tx.InsertMessage(unlinked)
		requireOK(t, err)
		input := f.message("related")
		input.Content = "修复 CSV"
		input.ReplyToMessageID, input.QuoteExcerpt, input.QuotedSourceKind = unlinked.ID, unlinked.Content, unlinked.SourceKind
		_, err = tx.InsertMessage(input)
		requireOK(t, err)
		link := domain.TaskMessageLink{Scope: s, TaskID: "csv", MessageID: input.ID, LinkedBy: domain.LocalUser,
			Reason: "添加输入", CreatedAt: f.at}
		_, err = tx.LinkTaskMessage(link)
		requireOK(t, err)
		unrestricted, err := tx.Message(s, input.ID)
		requireOK(t, err)
		if unrestricted.QuoteExcerpt != unlinked.Content {
			t.Fatalf("channel quote=%+v", unrestricted)
		}
		assertQuote := func(want domain.ID) {
			page, err := tx.TaskHistory(s, "csv", domain.HistoryQuery{Text: "CSV"})
			requireOK(t, err)
			if len(page.Items) != 1 || page.Items[0].ReplyToMessageID != want || (want == "") != (page.Items[0].QuoteExcerpt == "") {
				t.Fatalf("linked quote expected %q, history=%+v", want, page)
			}
		}
		assertQuote("")
		link.MessageID = unlinked.ID
		_, err = tx.LinkTaskMessage(link)
		requireOK(t, err)
		assertQuote(unlinked.ID)
		return nil
	}))
}
