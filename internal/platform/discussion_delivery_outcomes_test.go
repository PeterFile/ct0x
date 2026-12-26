package platform

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

type stubDeliveryProvider struct{}

func (stubDeliveryProvider) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{{
		DriverSpec:           domain.DriverSpec{ID: "test", Capabilities: domain.DriverCapabilities{Resume: true}},
		Path:                 "/test",
		Version:              "1",
		Install:              domain.InstallPresent,
		Account:              domain.AccountLoggedIn,
		Connectivity:         domain.ConnectivityUnchecked,
		ObservedCapabilities: domain.AdapterCapabilities{Resume: true},
		MCPToolRoute:         true,
	}}, nil
}

func (stubDeliveryProvider) Run(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return domain.ExecutionReceipt{State: domain.RunSucceeded}, nil
}

func (stubDeliveryProvider) Compact(context.Context, domain.RunRequest) (domain.CompactionReceipt, error) {
	return domain.CompactionReceipt{State: domain.CompactionCompleted}, nil
}

func (stubDeliveryProvider) Inspect(context.Context, string, domain.ProcessIdentity) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}

func (stubDeliveryProvider) Cancel(context.Context, string, domain.ProcessIdentity, string) error {
	return nil
}

func TestRouteDiscussionTurnExplicitBranchClosedAndPolicyChangedOutcomes(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DataDir: t.TempDir(), MaxActive: 2}, db, stubDeliveryProvider{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if _, err := svc.ReprobeProviders(ctx); err != nil {
		t.Fatal(err)
	}
	project, err := svc.CreateProject(ctx, domain.ProjectInput{Name: "proj"}, domain.Mutation{Key: "p", PayloadSHA256: hash("p")})
	if err != nil {
		t.Fatal(err)
	}
	channel, err := svc.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "ch"}, domain.Mutation{Key: "c", PayloadSHA256: hash("c")})
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	a, err := svc.SaveMember(ctx, scope, "", domain.MemberInput{Name: "成员甲", ProviderID: "test", Lifecycle: domain.Permanent}, domain.Mutation{Key: "a", PayloadSHA256: hash("a")})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.SaveMember(ctx, scope, "", domain.MemberInput{Name: "成员乙", ProviderID: "test", Lifecycle: domain.Permanent}, domain.Mutation{Key: "b", PayloadSHA256: hash("b")})
	if err != nil {
		t.Fatal(err)
	}
	p1, err := svc.SavePolicy(ctx, scope, domain.PolicyInput{Enabled: true, MaxInviteHops: 2, DiscussionBudget: 4}, domain.Mutation{Key: "pol1", PayloadSHA256: hash("pol1")})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("branch_closed", func(t *testing.T) {
		var turn domain.Turn
		var sent domain.MessageResult
		if err := db.Update(ctx, func(tx domain.Transaction) error {
			at := time.Now().UTC()
			root, err := tx.InsertMessage(domain.Message{ID: "root-closed", Scope: scope, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "请讨论关闭分支", CreatedAt: at})
			if err != nil {
				return err
			}
			var events []domain.Event
			d1, err := enqueue(tx, &events, root, a.ID, domain.Wakeup{Reason: discussionInvitation})
			if err != nil {
				return err
			}
			if err := tx.InsertRootBudgetActivity(domain.RootBudgetActivity{Scope: scope, DeliveryID: d1.ID, RootMessageID: root.ID, ActorID: domain.LocalUser, RecipientID: a.ID, DiscussionHops: 1, Directed: true}); err != nil {
				return err
			}
			if err := tx.InsertDiscussion(domain.Discussion{Scope: scope, OriginMessageID: root.ID, RootInviterID: a.ID, MaxInviteHops: 2, MaxTargetedWakes: 4, CreatedAt: at}); err != nil {
				return err
			}
			if err := tx.InsertDiscussionEvent(domain.DiscussionEvent{
				Scope: scope, OriginMessageID: root.ID, MessageID: root.ID, SourceMessageID: root.ID, TriggerMessageID: root.ID,
				ActorID: domain.LocalUser, Kind: domain.DiscussionInvite, RecipientID: a.ID, DeliveryID: d1.ID,
				Route: &domain.DiscussionRoute{Depth: 1, PolicyID: p1.ID, PolicyRevision: p1.Revision, Outcome: "scheduled"}, CreatedAt: at,
			}); err != nil {
				return err
			}
			wakes, err := tx.WakeupQueue(10, domain.Wakeup{})
			if err != nil {
				return err
			}
			var w domain.Wakeup
			for _, item := range wakes {
				if item.DeliveryID == d1.ID {
					w = item
					break
				}
			}
			w.State = domain.WakeupClaimed
			if err := tx.SaveWakeup(w); err != nil {
				return err
			}
			sess := domain.Session{ID: "sess-closed", Scope: scope, MemberID: a.ID, ProviderID: "test", Generation: 1, CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
			if err := tx.SaveSession(sess); err != nil {
				return err
			}
			turn = domain.Turn{ID: "turn-closed", Scope: scope, SessionID: sess.ID, MemberID: a.ID, DeliveryID: d1.ID, WakeupID: w.ID, ClaimToken: "tok-closed", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}
			if err := tx.InsertTurn(turn); err != nil {
				return err
			}
			closer, err := tx.InsertMessage(domain.Message{ID: "close-msg", Scope: scope, SenderID: b.ID, SourceKind: domain.SourceMember, Content: "分支收口", CreatedAt: at})
			if err != nil {
				return err
			}
			if err := tx.InsertDiscussionEvent(domain.DiscussionEvent{
				Scope: scope, OriginMessageID: root.ID, MessageID: closer.ID, SourceMessageID: closer.ID,
				ActorID: b.ID, Kind: domain.DiscussionResolve, RelatedInvitationID: root.ID, CreatedAt: at,
			}); err != nil {
				return err
			}
			msg, err := tx.InsertMessage(domain.Message{ID: "after-closed", Scope: scope, SenderID: a.ID, SourceKind: domain.SourceMember, Content: "关闭后再发", RecipientMemberIDs: []domain.ID{b.ID}, CreatedAt: at})
			if err != nil {
				return err
			}
			sent = domain.MessageResult{Message: msg, Deliveries: []domain.Delivery{}}
			return svc.routeDiscussionTurn(tx, &events, turn, &sent, []domain.ID{b.ID})
		}); err != nil {
			t.Fatal(err)
		}
		if len(sent.Deliveries) != 0 || len(sent.DeliveryOutcomes) != 1 || sent.DeliveryOutcomes[0].RecipientMemberID != b.ID ||
			sent.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeBranchClosed || sent.DeliveryOutcomes[0].Reason == "" || sent.DeliveryNotice == "" {
			t.Fatalf("branch_closed outcome missing: %+v", sent)
		}
	})

	t.Run("policy_changed", func(t *testing.T) {
		ch2, err := svc.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "ch2"}, domain.Mutation{Key: "c2", PayloadSHA256: hash("c2")})
		if err != nil {
			t.Fatal(err)
		}
		scope2 := domain.Scope{ProjectID: project.ID, ChannelID: ch2.ID}
		a2, err := svc.SaveMember(ctx, scope2, "", domain.MemberInput{Name: "成员甲2", ProviderID: "test", Lifecycle: domain.Permanent}, domain.Mutation{Key: "a2", PayloadSHA256: hash("a2")})
		if err != nil {
			t.Fatal(err)
		}
		c2, err := svc.SaveMember(ctx, scope2, "", domain.MemberInput{Name: "成员丙2", ProviderID: "test", Lifecycle: domain.Permanent}, domain.Mutation{Key: "c2-mem", PayloadSHA256: hash("c2-mem")})
		if err != nil {
			t.Fatal(err)
		}
		p2, err := svc.SavePolicy(ctx, scope2, domain.PolicyInput{Enabled: true, MaxInviteHops: 2, DiscussionBudget: 4}, domain.Mutation{Key: "pol2-init", PayloadSHA256: hash("pol2-init")})
		if err != nil {
			t.Fatal(err)
		}
		var turn domain.Turn
		var d1 domain.Delivery
		if err := db.Update(ctx, func(tx domain.Transaction) error {
			at := time.Now().UTC()
			root, err := tx.InsertMessage(domain.Message{ID: "root-pol", Scope: scope2, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "策略变更讨论", CreatedAt: at})
			if err != nil {
				return err
			}
			var events []domain.Event
			d1, err = enqueue(tx, &events, root, a2.ID, domain.Wakeup{Reason: discussionInvitation})
			if err != nil {
				return err
			}
			if err := tx.InsertRootBudgetActivity(domain.RootBudgetActivity{Scope: scope2, DeliveryID: d1.ID, RootMessageID: root.ID, ActorID: domain.LocalUser, RecipientID: a2.ID, DiscussionHops: 1, Directed: true}); err != nil {
				return err
			}
			if err := tx.InsertDiscussion(domain.Discussion{Scope: scope2, OriginMessageID: root.ID, RootInviterID: a2.ID, MaxInviteHops: 2, MaxTargetedWakes: 4, CreatedAt: at}); err != nil {
				return err
			}
			if err := tx.InsertDiscussionEvent(domain.DiscussionEvent{
				Scope: scope2, OriginMessageID: root.ID, MessageID: root.ID, SourceMessageID: root.ID, TriggerMessageID: root.ID,
				ActorID: domain.LocalUser, Kind: domain.DiscussionInvite, RecipientID: a2.ID, DeliveryID: d1.ID,
				Route: &domain.DiscussionRoute{Depth: 1, PolicyID: p2.ID, PolicyRevision: p2.Revision, Outcome: "scheduled"}, CreatedAt: at,
			}); err != nil {
				return err
			}
			wakes, err := tx.WakeupQueue(10, domain.Wakeup{})
			if err != nil {
				return err
			}
			var w domain.Wakeup
			for _, item := range wakes {
				if item.DeliveryID == d1.ID {
					w = item
					break
				}
			}
			w.State = domain.WakeupClaimed
			if err := tx.SaveWakeup(w); err != nil {
				return err
			}
			sess := domain.Session{ID: "sess-pol", Scope: scope2, MemberID: a2.ID, ProviderID: "test", Generation: 1, CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
			if err := tx.SaveSession(sess); err != nil {
				return err
			}
			turn = domain.Turn{ID: "turn-pol", Scope: scope2, SessionID: sess.ID, MemberID: a2.ID, DeliveryID: d1.ID, WakeupID: w.ID, ClaimToken: "tok-pol", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}
			return tx.InsertTurn(turn)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SavePolicy(ctx, scope2, domain.PolicyInput{Enabled: true, MaxInviteHops: 2, DiscussionBudget: 4}, domain.Mutation{Key: "pol2-next", PayloadSHA256: hash("pol2-next")}); err != nil {
			t.Fatal(err)
		}
		var sent domain.MessageResult
		if err := db.Update(ctx, func(tx domain.Transaction) error {
			at := time.Now().UTC()
			msg, err := tx.InsertMessage(domain.Message{ID: "after-pol", Scope: scope2, SenderID: a2.ID, SourceKind: domain.SourceMember, Content: "策略已变", RecipientMemberIDs: []domain.ID{c2.ID}, CreatedAt: at})
			if err != nil {
				return err
			}
			sent = domain.MessageResult{Message: msg, Deliveries: []domain.Delivery{}}
			var events []domain.Event
			return svc.routeDiscussionTurn(tx, &events, turn, &sent, []domain.ID{c2.ID})
		}); err != nil {
			t.Fatal(err)
		}
		if len(sent.Deliveries) != 0 || len(sent.DeliveryOutcomes) != 1 || sent.DeliveryOutcomes[0].RecipientMemberID != c2.ID ||
			sent.DeliveryOutcomes[0].Status != domain.DeliveryOutcomePolicyChanged || sent.DeliveryOutcomes[0].Reason == "" || sent.DeliveryNotice == "" {
			t.Fatalf("policy_changed outcome missing: %+v", sent)
		}
	})

	t.Run("duplicate_in_turn_on_existing_branch", func(t *testing.T) {
		ch3, err := svc.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "ch3"}, domain.Mutation{Key: "c3", PayloadSHA256: hash("c3")})
		if err != nil {
			t.Fatal(err)
		}
		scope3 := domain.Scope{ProjectID: project.ID, ChannelID: ch3.ID}
		a3, err := svc.SaveMember(ctx, scope3, "", domain.MemberInput{Name: "成员甲3", ProviderID: "test", Lifecycle: domain.Permanent}, domain.Mutation{Key: "a3", PayloadSHA256: hash("a3")})
		if err != nil {
			t.Fatal(err)
		}
		b3, err := svc.SaveMember(ctx, scope3, "", domain.MemberInput{Name: "成员乙3", ProviderID: "test", Lifecycle: domain.Permanent}, domain.Mutation{Key: "b3", PayloadSHA256: hash("b3")})
		if err != nil {
			t.Fatal(err)
		}
		c3, err := svc.SaveMember(ctx, scope3, "", domain.MemberInput{Name: "成员丙3", ProviderID: "test", Lifecycle: domain.Permanent}, domain.Mutation{Key: "c3-mem", PayloadSHA256: hash("c3-mem")})
		if err != nil {
			t.Fatal(err)
		}
		p3, err := svc.SavePolicy(ctx, scope3, domain.PolicyInput{Enabled: true, MaxInviteHops: 2, DiscussionBudget: 4}, domain.Mutation{Key: "pol3", PayloadSHA256: hash("pol3")})
		if err != nil {
			t.Fatal(err)
		}
		var first, second domain.MessageResult
		if err := db.Update(ctx, func(tx domain.Transaction) error {
			at := time.Now().UTC()
			root, err := tx.InsertMessage(domain.Message{ID: "root-dup", Scope: scope3, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "重复定向讨论", CreatedAt: at})
			if err != nil {
				return err
			}
			var events []domain.Event
			d1, err := enqueue(tx, &events, root, a3.ID, domain.Wakeup{Reason: discussionInvitation})
			if err != nil {
				return err
			}
			if err := tx.InsertRootBudgetActivity(domain.RootBudgetActivity{Scope: scope3, DeliveryID: d1.ID, RootMessageID: root.ID, ActorID: domain.LocalUser, RecipientID: a3.ID, DiscussionHops: 1, Directed: true}); err != nil {
				return err
			}
			if err := tx.InsertDiscussion(domain.Discussion{Scope: scope3, OriginMessageID: root.ID, RootInviterID: a3.ID, MaxInviteHops: 2, MaxTargetedWakes: 4, CreatedAt: at}); err != nil {
				return err
			}
			if err := tx.InsertDiscussionEvent(domain.DiscussionEvent{
				Scope: scope3, OriginMessageID: root.ID, MessageID: root.ID, SourceMessageID: root.ID, TriggerMessageID: root.ID,
				ActorID: domain.LocalUser, Kind: domain.DiscussionInvite, RecipientID: a3.ID, DeliveryID: d1.ID,
				Route: &domain.DiscussionRoute{Depth: 1, PolicyID: p3.ID, PolicyRevision: p3.Revision, Outcome: "scheduled"}, CreatedAt: at,
			}); err != nil {
				return err
			}
			wakes, err := tx.WakeupQueue(10, domain.Wakeup{})
			if err != nil {
				return err
			}
			var w domain.Wakeup
			for _, item := range wakes {
				if item.DeliveryID == d1.ID {
					w = item
					break
				}
			}
			w.State = domain.WakeupClaimed
			if err := tx.SaveWakeup(w); err != nil {
				return err
			}
			sess := domain.Session{ID: "sess-dup", Scope: scope3, MemberID: a3.ID, ProviderID: "test", Generation: 1, CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
			if err := tx.SaveSession(sess); err != nil {
				return err
			}
			turn := domain.Turn{ID: "turn-dup", Scope: scope3, SessionID: sess.ID, MemberID: a3.ID, DeliveryID: d1.ID, WakeupID: w.ID, ClaimToken: "tok-dup", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}
			if err := tx.InsertTurn(turn); err != nil {
				return err
			}
			m1, err := tx.InsertMessage(domain.Message{ID: "dup-1", Scope: scope3, SenderID: a3.ID, SourceKind: domain.SourceMember, Content: "第一次定向", RecipientMemberIDs: []domain.ID{b3.ID}, CreatedAt: at})
			if err != nil {
				return err
			}
			first = domain.MessageResult{Message: m1, Deliveries: []domain.Delivery{}}
			if err := svc.routeDiscussionTurn(tx, &events, turn, &first, []domain.ID{b3.ID}); err != nil {
				return err
			}
			m2, err := tx.InsertMessage(domain.Message{ID: "dup-2", Scope: scope3, SenderID: a3.ID, SourceKind: domain.SourceMember, Content: "第二次定向", RecipientMemberIDs: []domain.ID{c3.ID}, CreatedAt: at})
			if err != nil {
				return err
			}
			second = domain.MessageResult{Message: m2, Deliveries: []domain.Delivery{}}
			return svc.routeDiscussionTurn(tx, &events, turn, &second, []domain.ID{c3.ID})
		}); err != nil {
			t.Fatal(err)
		}
		if len(first.Deliveries) != 1 || len(first.DeliveryOutcomes) != 1 || first.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered {
			t.Fatalf("first routeDiscussionTurn failed: %+v", first)
		}
		if len(second.Deliveries) != 0 || len(second.DeliveryOutcomes) != 1 ||
			second.DeliveryOutcomes[0].RecipientMemberID != c3.ID ||
			second.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDuplicateInTurn ||
			second.DeliveryOutcomes[0].Reason == "" || second.DeliveryNotice == "" {
			t.Fatalf("duplicate_in_turn on existing branch missing explicit outcome: %+v", second)
		}
	})
}
