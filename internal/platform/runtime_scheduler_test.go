package platform_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type schedulerProbe struct {
	*testProvider
	ready atomic.Bool
}

func (p *schedulerProbe) Probe(context.Context) ([]domain.ProviderStatus, error) {
	status := installedProvider
	status.ID, status.Path = "transitioning", "/provider/transitioning"
	if !p.ready.Load() {
		status.Account = domain.AccountLoggedOut
	}
	return []domain.ProviderStatus{installedProvider, status}, nil
}

type wakeupCycleCounts struct{ reads, claims int64 }

type wakeupCycleStore struct {
	domain.Store
	boundary      chan wakeupCycleCounts
	advance       chan struct{}
	reads, claims atomic.Int64
}

func (s *wakeupCycleStore) View(ctx context.Context, fn func(domain.Reader) error) error {
	return s.Store.View(ctx, func(r domain.Reader) error {
		return fn(wakeupCycleReader{Reader: r, ctx: ctx, store: s})
	})
}

func (s *wakeupCycleStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(wakeupCycleTx{Transaction: tx, store: s})
	})
}

type wakeupCycleReader struct {
	domain.Reader
	ctx   context.Context
	store *wakeupCycleStore
}

func (r wakeupCycleReader) WakeupQueue(n int, after domain.Wakeup, providers ...domain.WakeupProvider) ([]domain.Wakeup, error) {
	r.store.reads.Add(1)
	return r.Reader.WakeupQueue(n, after, providers...)
}

func (r wakeupCycleReader) DispatchQueue(n int, after int64) ([]domain.DispatchIntent, error) {
	counts := wakeupCycleCounts{reads: r.store.reads.Load(), claims: r.store.claims.Load()}
	select {
	case r.store.boundary <- counts:
	case <-r.ctx.Done():
		return nil, r.ctx.Err()
	}
	select {
	case <-r.store.advance:
	case <-r.ctx.Done():
		return nil, r.ctx.Err()
	}
	r.store.reads.Store(0)
	r.store.claims.Store(0)
	return r.Reader.DispatchQueue(n, after)
}

type wakeupCycleTx struct {
	domain.Transaction
	store *wakeupCycleStore
}

func (tx wakeupCycleTx) ActiveTurns() ([]domain.Turn, error) {
	tx.store.claims.Add(1)
	return tx.Transaction.ActiveTurns()
}

func TestSchedulerSkipsOfflineProviderBacklogUntilReprobe(t *testing.T) {
	const backlog = 1200
	const first = "用户解除阻塞"
	const independent = "独立会话可以继续"
	f := newFixture(t)
	usable := f.member(t, "可运行成员", domain.Permanent)
	offline, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "未登录成员", Role: "协作", ProviderID: "transitioning"}, key("offline scheduler"))
	if err != nil {
		t.Fatal(err)
	}
	scope := f.scope
	other := runtimeFixtureChannel(t, f, "独立频道")
	usable = runtimeFixtureMember(t, f, other, usable)
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	inputs := []queuedInput{
		{offline.ID, "仍在等待的后台输入", "background_dispatch", at},
		{offline.ID, first, "decision_answer", at.Add(time.Second)},
	}
	for i := range backlog - len(inputs) {
		inputs = append(inputs, queuedInput{offline.ID, fmt.Sprintf("积压 %04d", i), "message", at.Add(10*time.Second + time.Duration(i))})
	}
	persistQueuedInputs(t, f, scope, inputs)
	persistQueuedInputs(t, f, other, []queuedInput{{usable.ID, independent, "message", at.Add(20 * time.Second)}})

	gate := &wakeupCycleStore{Store: f.db, boundary: make(chan wakeupCycleCounts), advance: make(chan struct{})}
	p := &schedulerProbe{testProvider: f.p}
	finish := make(chan struct{})
	p.run = func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		select {
		case <-finish:
			at := time.Now().UTC()
			return domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, FinishedAt: &at}, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{State: domain.RunNotStarted}, ctx.Err()
		}
	}
	s, err := platform.New(platform.Config{DataDir: t.TempDir(), MaxActive: 3}, gate, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	watch, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	nextBoundary := func() wakeupCycleCounts {
		select {
		case counts := <-gate.boundary:
			return counts
		case <-watch.Done():
			t.Fatal("scheduler did not finish the cycle")
			return wakeupCycleCounts{}
		}
	}
	cycle := func(label string, maxReads, claims int64) {
		t.Helper()
		select {
		case gate.advance <- struct{}{}:
		case <-watch.Done():
			t.Fatal("scheduler did not start the cycle")
		}
		counts := nextBoundary()
		t.Logf("%s: %d queue read transactions, %d claim write transactions", label, counts.reads, counts.claims)
		if counts.reads > maxReads || counts.claims != claims {
			t.Errorf("%s: want at most %d queue reads and exactly %d claims", label, maxReads, claims)
		}
	}
	assertRun := func(provider, input string) {
		t.Helper()
		req := nextRun(t, f.p)
		if got := runInput(t, req); req.ProviderID != provider || got != input {
			t.Fatalf("provider %q received %q, want %q to receive %q", req.ProviderID, got, provider, input)
		}
	}
	nextBoundary()
	cycle("offline with independent work", 1, 1)
	assertRun("test", independent)
	cycle("still offline", 1, 0)
	if runs, err := s.AgentRuns(f.ctx, scope, offline.ID, domain.PageQuery{}); err != nil || len(runs.Items) != 0 {
		t.Fatalf("expected no offline turns, got %v, %v", runs.Items, err)
	}
	p.ready.Store(true)
	if statuses, err := s.ReprobeProviders(f.ctx); err != nil || len(statuses) != 2 || statuses[1].ID != "transitioning" || statuses[1].Account != domain.AccountLoggedIn {
		t.Fatalf("provider did not become ready: %v, %v", statuses, err)
	}
	cycle("verified ready", 2, 1)
	assertRun("transitioning", first)
	cycle("both sessions still active", 1, 0)
	close(finish)
	for _, member := range []domain.Member{offline, usable} {
		waitFor(t, func() bool {
			runs, err := s.AgentRuns(f.ctx, domain.Scope{ProjectID: member.ProjectID, ChannelID: member.ChannelID}, member.ID, domain.PageQuery{})
			return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
		})
	}
}
