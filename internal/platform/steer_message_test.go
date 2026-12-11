package platform_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

var fixtureSteerTarget = domain.SteerTarget{NativeSessionID: "native-steer", NativeTurnID: "native-turn-one"}

type steerFixtureProvider struct {
	*testProvider
	active  atomic.Pointer[domain.RunRequest]
	inbox   chan domain.SteerRequest
	receipt domain.SteerReceipt
	proof   bool
}

func (p *steerFixtureProvider) ActiveSteerTarget(session domain.ID, claim string) (domain.SteerTarget, bool) {
	request := p.active.Load()
	if request == nil || request.SessionID != session || request.ClaimToken != claim {
		return domain.SteerTarget{}, false
	}
	return fixtureSteerTarget, true
}

func (p *steerFixtureProvider) Steer(ctx context.Context, request domain.SteerRequest) domain.SteerReceipt {
	select {
	case p.inbox <- request:
		return p.receipt
	case <-ctx.Done():
		return domain.SteerReceipt{Outcome: domain.SteerUnknown}
	}
}

func (p *steerFixtureProvider) ReconcileSteer(_ context.Context, request domain.SteerRequest) domain.SteerReceipt {
	if p.proof && request.Target == fixtureSteerTarget {
		return p.receipt
	}
	return domain.SteerReceipt{Outcome: domain.SteerUnknown}
}

type steerStoreFixture struct {
	domain.Store
	failReceipt atomic.Bool
}

func (s *steerStoreFixture) Update(ctx context.Context, apply func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return apply(steerTransactionFixture{Transaction: tx, failReceipt: &s.failReceipt})
	})
}

type steerTransactionFixture struct {
	domain.Transaction
	failReceipt *atomic.Bool
}

func (t steerTransactionFixture) UpdateMessageSteer(id domain.ID, expected, state domain.SteerState, at time.Time) error {
	if state == domain.SteerStateAccepted && t.failReceipt.CompareAndSwap(true, false) {
		return errors.New("中断追加接受回执提交")
	}
	return t.Transaction.UpdateMessageSteer(id, expected, state, at)
}

func TestChatSteerBindsMessageToOneNativeTurn(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		receipt domain.SteerReceipt
		state   domain.SteerState
		queued  bool
		fault   bool
	}{
		{"accepted", domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: fixtureSteerTarget.NativeTurnID}, domain.SteerStateAccepted, false, false},
		{"rejected", domain.SteerReceipt{Outcome: domain.SteerRejected}, domain.SteerStateRejected, true, false},
		{"unknown", domain.SteerReceipt{Outcome: domain.SteerUnknown}, domain.SteerStateUnknown, false, false},
		{"wrong native turn", domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: "another-turn"}, domain.SteerStateUnknown, false, false},
		{"acceptance commit lost", domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: fixtureSteerTarget.NativeTurnID}, domain.SteerStateUnknown, false, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "导出开发", domain.Permanent)
			driver := &steerFixtureProvider{testProvider: f.p, inbox: make(chan domain.SteerRequest, 4), receipt: scenario.receipt, proof: scenario.fault}
			firstRun := make(chan struct{})
			var runs atomic.Int32
			f.p.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				first := runs.Add(1) == 1
				if first {
					driver.active.Store(&request)
					defer driver.active.Store(nil)
				}
				at := time.Now().UTC()
				for _, event := range []domain.ProviderEvent{{Process: &process}, {AcceptedAt: &at, NativeSessionID: fixtureSteerTarget.NativeSessionID}} {
					if err := emit(event); err != nil {
						return domain.ExecutionReceipt{}, err
					}
				}
				if first {
					select {
					case <-firstRun:
					case <-ctx.Done():
						return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, AcceptedAt: &at}, ctx.Err()
					}
				}
				end := time.Now().UTC()
				return domain.ExecutionReceipt{State: domain.RunSucceeded, NativeSessionID: fixtureSteerTarget.NativeSessionID,
					Text: "已核对 CSV", Process: process, AcceptedAt: &at, FinishedAt: &end}, nil
			}
			disk := &steerStoreFixture{Store: f.db}
			disk.failReceipt.Store(scenario.fault)
			service, err := platform.New(f.serviceConfig, disk, driver)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := service.Close(); err != nil {
					t.Error(err)
				}
			})
			f.s = service
			if err := service.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.message(t, domain.MessageInput{Content: "检查旧版 CSV", RecipientMemberIDs: []domain.ID{member.ID}}, key("csv-status"))
			request := nextRun(t, f.p)
			var turn domain.AgentRun
			waitFor(t, func() bool {
				result, err := service.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{Limit: 10})
				if err == nil && len(result.Items) == 1 && result.Items[0].State == domain.RunRunning {
					turn = result.Items[0]
					return true
				}
				return false
			})
			input := domain.MessageInput{Content: "空导出也要保留旧版 CSV 表头", SteerTurnID: turn.ID}
			message := f.message(t, input, key("csv-append")).Message
			if duplicate := f.message(t, input, key("csv-append")).Message; duplicate.ID != message.ID {
				t.Fatalf("replayed send created a second message: %s and %s", message.ID, duplicate.ID)
			}
			select {
			case got := <-driver.inbox:
				if got.MessageID != message.ID || got.Text != input.Content || got.Target != fixtureSteerTarget ||
					got.SessionID != request.SessionID || got.ClaimToken != request.ClaimToken {
					t.Fatalf("steer sent to wrong attempt: %+v", got)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("adapter never received the explicit append")
			}
			waitFor(t, func() bool {
				history, err := service.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: message.ID})
				return err == nil && len(history.Items) == 1 && history.Items[0].Route != nil &&
					history.Items[0].Route.SteerState == scenario.state
			})
			close(firstRun)
			if scenario.fault {
				waitFor(t, func() bool {
					history, err := service.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: message.ID})
					return err == nil && len(history.Items) == 1 && history.Items[0].Route != nil &&
						history.Items[0].Route.SteerState == domain.SteerStateAccepted
				})
			}
			f.message(t, domain.MessageInput{Content: "这条排到下一轮", RecipientMemberIDs: []domain.ID{member.ID}}, key("csv-followup"))
			next := nextRun(t, f.p)
			if contains := strings.Contains(next.Prompt, input.Content); contains != scenario.queued {
				t.Fatalf("next prompt contains append %v, want %v", contains, scenario.queued)
			}
			select {
			case <-driver.inbox:
				t.Fatal("same append was sent twice")
			default:
			}
		})
	}
}
