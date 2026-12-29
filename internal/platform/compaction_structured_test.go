package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type summaryGatewayFunc func(context.Context, platform.SummaryModelRequest) (platform.SummaryModelReceipt, error)

func (f summaryGatewayFunc) Summarize(ctx context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
	return f(ctx, req)
}

type fixtureSummarySource struct {
	Handle   string
	Sequence int64
	Content  string
}

func fixtureSummarySources(req platform.SummaryModelRequest) ([]fixtureSummarySource, error) {
	var input struct{ Sources []fixtureSummarySource }
	err := json.Unmarshal(req.Prompt, &input)
	return input.Sources, err
}

func fixtureSummary(_ context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
	sources, err := fixtureSummarySources(req)
	if err != nil {
		return platform.SummaryModelReceipt{}, err
	}
	type claim struct {
		Kind string   `json:"kind"`
		Text string   `json:"text"`
		Refs []string `json:"refs"`
	}
	width := max(1, (len(sources)+15)/16)
	var claims []claim
	for offset := 0; offset < len(sources); offset += width {
		item := claim{Kind: "observation"}
		excerpts := make([]string, 0, width)
		for _, row := range sources[offset:min(offset+width, len(sources))] {
			text := []rune(row.Content)
			excerpts = append(excerpts, string(text[:min(35, len(text))]))
			item.Refs = append(item.Refs, row.Handle)
		}
		item.Text = strings.Join(excerpts, "\n")
		claims = append(claims, item)
	}
	proposal, err := json.Marshal(struct {
		Schema       int      `json:"schema"`
		Claims       []claim  `json:"claims"`
		KeepVerbatim []string `json:"keep_verbatim"`
	}{2, claims, []string{}})
	return platform.SummaryModelReceipt{
		RequestID: req.ID, State: domain.CompactionCompleted, ProviderID: "fixture-summary", Model: "fixture-small",
		Proposal: proposal, Accounting: &domain.InferenceAccounting{Usage: &domain.Usage{InputTokens: 37, OutputTokens: 11}, Complete: true},
	}, err
}

func startStructuredFixture(t *testing.T, f *fixture, gateway platform.SummaryGateway) {
	t.Helper()
	config := f.serviceConfig
	config.SummaryGateway = gateway
	s, err := platform.New(config, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f.s = s
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func postCompactionHistory(t *testing.T, f fixture, scope domain.Scope, member domain.ID, name string, count int, large bool) ([]domain.Message, domain.RunRequest) {
	t.Helper()
	messages := make([]domain.Message, 0, count)
	for index := range count {
		text := fmt.Sprintf("%s-%02d", name, index)
		if large && index < count/2 {
			text += " " + strings.Repeat("详", 1600)
		}
		var message domain.Message
		if index == count-1 {
			message = runtimeFixtureSend(t, f, scope, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member}}, key(name))
		} else {
			message = runtimeFixtureTimelineNote(t, f, scope, text)
		}
		messages = append(messages, message)
	}
	req := nextRun(t, f.p)
	waitForContextRun(t, f, scope, member, messages[len(messages)-1].ID)
	return messages, req
}

func successorSession(t *testing.T, f fixture, scope domain.Scope, previous domain.ID) domain.Session {
	t.Helper()
	var successor domain.Session
	waitFor(t, func() bool {
		page, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, session := range page.Items {
			if session.ResumedFromID == previous {
				successor = session
				return true
			}
		}
		return false
	})
	return successor
}

func noNativeFixture(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	at := time.Now().UTC()
	if err := emit(domain.ProviderEvent{AcceptedAt: &at}); err != nil {
		return domain.ExecutionReceipt{}, err
	}
	return domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, FinishedAt: &at}, nil
}

func TestFallbackCompactionPreservesHistoryOutsideSummarySources(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "压缩成员", domain.Permanent)
	f.p.run = noNativeFixture
	requests := make(chan platform.SummaryModelRequest, 1)
	startStructuredFixture(t, &f, summaryGatewayFunc(func(ctx context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
		requests <- req
		return fixtureSummary(ctx, req)
	}))
	messages, before := postCompactionHistory(t, f, f.scope, member.ID, "已认可长历史", 30, true)
	scope := messages[0].Scope
	var sent struct {
		History  []domain.Message     `json:"history"`
		Overflow []contextpack.Source `json:"overflow"`
		Pending  []domain.Message     `json:"pending"`
	}
	if err := json.Unmarshal([]byte(before.Prompt), &sent); err != nil || len(sent.Overflow) == 0 {
		t.Fatalf("fixture requires overflow: %d %v", len(sent.Overflow), err)
	}
	if _, err := f.s.CompactSession(f.ctx, scope, before.SessionID, key("long scope summary")); err != nil {
		t.Fatal(err)
	}
	successor := successorSession(t, f, scope, before.SessionID)
	bound, err := contextpack.DecodeSummary([]byte(successor.CompactionSummaryJSON))
	if err != nil || bound.Version != contextpack.StructuredSummaryVersion || bound.Binding.Snapshot.SessionID != before.SessionID {
		t.Fatalf("invalid v2 successor: %+v, %v", bound, err)
	}
	proved := make(map[int64]bool)
	for _, m := range append(sent.History, sent.Pending...) {
		proved[m.Sequence] = true
	}
	request := <-requests
	sources, err := fixtureSummarySources(request)
	if err != nil || len(sources) == 0 {
		t.Fatalf("no compactable delivered sources: %+v %v", sources, err)
	}
	for _, source := range sources {
		if !proved[source.Sequence] {
			t.Fatalf("only an overflow reference was sent for source %d", source.Sequence)
		}
	}
	anchor := bound.CoverageAnchor
	if anchor.Sequence != sources[len(sources)-1].Sequence || anchor.ID != successor.CompactedThroughMessageID {
		t.Fatalf("invalid coverage anchor %+v", anchor)
	}
	next := f.message(t, domain.MessageInput{Content: "下一轮需要保留",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("next after summary")).Message
	req := nextRun(t, f.p)
	if req.SessionID != successor.ID || !strings.Contains(req.Prompt, "下一轮需要保留") {
		t.Fatalf("pending input lost in %q", req.SessionID)
	}
	var packet struct {
		Summary  *contextpack.Summary `json:"summary"`
		History  []domain.Message     `json:"history"`
		Overflow []contextpack.Source `json:"overflow"`
		Pending  []domain.Message     `json:"pending"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || packet.Summary == nil ||
		packet.Summary.CoverageAnchor != anchor || len(packet.Pending) != 1 || packet.Pending[0].ID != next.ID {
		t.Fatalf("packet lost stored summary or pending %#v, %v", packet.Summary, err)
	}
	for _, recent := range messages[len(messages)-8:] {
		if !slices.ContainsFunc(packet.History, func(current domain.Message) bool { return current.ID == recent.ID && current.Content == recent.Content }) {
			t.Fatalf("recent message %d lost its full text", recent.Sequence)
		}
	}
}

func TestRepeatedFallbackCompactionCarriesScopedSources(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "压缩成员", domain.Permanent)
	f.p.run = noNativeFixture
	startStructuredFixture(t, &f, summaryGatewayFunc(fixtureSummary))
	first, before := postCompactionHistory(t, f, f.scope, member.ID, "首轮档案", 30, false)
	scope := first[0].Scope
	if _, err := f.s.CompactSession(f.ctx, scope, before.SessionID, key("round one summary")); err != nil {
		t.Fatal(err)
	}
	successor := successorSession(t, f, scope, before.SessionID)
	one, err := contextpack.DecodeSummary([]byte(successor.CompactionSummaryJSON))
	if err != nil {
		t.Fatal(err)
	}
	recent, req := postCompactionHistory(t, f, scope, member.ID, "次轮档案", 30, false)
	if req.SessionID != successor.ID || !strings.Contains(req.Prompt, "首轮档案-00") {
		t.Fatal("first summary did not travel to its verified successor")
	}
	if _, err := f.s.CompactSession(f.ctx, scope, req.SessionID, key("round two summary")); err != nil {
		t.Fatal(err)
	}
	replacement := successorSession(t, f, scope, req.SessionID)
	two, err := contextpack.DecodeSummary([]byte(replacement.CompactionSummaryJSON))
	if err != nil || two.Binding.Snapshot.PriorAnchor != one.CoverageAnchor ||
		two.CoverageAnchor.Sequence <= one.CoverageAnchor.Sequence ||
		!slices.ContainsFunc(two.SourceRefs(), func(source contextpack.Source) bool { return source.ID == first[0].ID }) ||
		two.CoverageAnchor.Sequence >= recent[len(recent)-1].Sequence {
		t.Fatalf("rolling summary failed: %+v, %v", two, err)
	}
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true}, key("change rolling summary authority")); err != nil {
		t.Fatal(err)
	}
	next := f.message(t, domain.MessageInput{Content: "继续复核",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("after source moved")).Message
	after := nextRun(t, f.p)
	if after.SessionID != replacement.ID || strings.Contains(after.Prompt, `"summary":`) || !strings.Contains(after.Prompt, string(next.ID)) {
		t.Fatal("a stale summary survived the authority change")
	}
}

func TestAutomaticCompactionNeedsCurrentWindowAndCommitsOneRequest(t *testing.T) {
	f := newFixture(t)
	f.serviceConfig.MaxActive = 1
	handle := newTestTerminalHandle()
	terminalProvider := &terminalFixtureProvider{testProvider: f.p}
	terminalProvider.open = func(ctx context.Context, _ domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
		handle.ctx = ctx
		if err := callbacks.Bind(fixtureTerminalLease); err != nil {
			return nil, err
		}
		return handle, nil
	}
	f.executor = terminalProvider
	member := f.member(t, "自动压缩成员", domain.Permanent)
	var calls atomic.Int32
	gatewayStarted := make(chan struct{})
	release := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, FinishedAt: &at, NativeSessionID: "native",
			Usage: &domain.Usage{InputTokens: 900_000}}
		fresh := strings.Contains(req.Prompt, "当前窗口过阈值")
		stale := strings.Contains(req.Prompt, "旧代次窗口样本")
		if fresh || stale {
			used := int64(85_000)
			generation := req.ContextGeneration
			if stale && !fresh {
				generation = "replayed-old-generation"
			}
			receipt.ContextWindow = &domain.ContextWindowObservation{NativeSessionID: "native", Generation: generation,
				Model: "fixture", Basis: domain.ContextWindowSampled, WindowTokens: 100_000, LatestTokens: &used, ObservedAt: at}
		}
		return receipt, nil
	}
	startStructuredFixture(t, &f, summaryGatewayFunc(func(ctx context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
		if calls.Add(1) == 1 {
			close(gatewayStarted)
		}
		select {
		case <-ctx.Done():
			return platform.SummaryModelReceipt{RequestID: req.ID, State: domain.CompactionRequested}, ctx.Err()
		case <-release:
		}
		return fixtureSummary(ctx, req)
	}))
	otherScope := runtimeFixtureChannel(t, f, "独立频道")
	otherMember := runtimeFixtureMember(t, f, otherScope, member)
	otherInputs, other := postCompactionHistory(t, f, otherScope, otherMember.ID, "独立历史样本", 18, false)
	otherScope = otherInputs[0].Scope
	messages, first := postCompactionHistory(t, f, f.scope, member.ID, "低占用样本", 18, false)
	scope := messages[0].Scope
	if got := calls.Load(); got != 0 {
		t.Fatalf("cumulative spend triggered compaction: %d", got)
	}
	stale := f.message(t, domain.MessageInput{Content: "旧代次窗口样本",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("old sample")).Message
	nextRun(t, f.p)
	waitForContextRun(t, f, scope, member.ID, stale.ID)
	if got := calls.Load(); got != 0 {
		t.Fatalf("a replayed older-generation observation triggered a request: %d", got)
	}
	source := f.message(t, domain.MessageInput{Content: "当前窗口过阈值",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("latest sample")).Message
	nextRun(t, f.p)
	waitForContextRun(t, f, scope, member.ID, source.ID)
	select {
	case <-gatewayStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("fresh same-generation window did not trigger compaction")
	}
	if _, err := f.s.CompactSession(f.ctx, scope, first.SessionID, key("overlap singleton")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("overlapping explicit compaction: %v", err)
	}
	if _, err := f.s.CompactSession(f.ctx, otherScope, other.SessionID, key("overlap across sessions")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("cross-session compaction exceeded global capacity: %v", err)
	}
	if _, err := f.s.StartTerminal(f.ctx, f.scope, terminalStartRequest(), prepareTerminal(t, f.s, f.scope, "main"), key("terminal while compacting")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("terminal started while compaction owned the only slot: %v", err)
	}
	queued := runtimeFixtureSend(t, f, otherScope, domain.MessageInput{Content: "压缩期间排队",
		RecipientMemberIDs: []domain.ID{otherMember.ID}}, key("queued across sessions"))
	select {
	case <-f.p.runs:
		t.Fatal("queued work exceeded global capacity during compaction")
	case <-time.After(650 * time.Millisecond):
	}
	close(release)
	successor := successorSession(t, f, scope, first.SessionID)
	history, err := f.s.SessionContext(f.ctx, scope, first.SessionID, domain.PageQuery{})
	if err != nil || history.Window != nil || len(history.Items) != 1 || history.Items[0].Trigger != domain.CompactionAutomatic ||
		history.Items[0].Mode != "structured" || history.Items[0].State != domain.CompactionReplaced ||
		history.Items[0].Before == nil || history.Items[0].Before.LatestTokens == nil || *history.Items[0].Before.LatestTokens != 85_000 {
		t.Fatalf("自动压缩记录与触发窗口不匹配 %+v %v", history, err)
	}
	nextRun(t, f.p)
	waitForContextRun(t, f, otherScope, otherMember.ID, queued.ID)
	if calls.Load() != 1 || successor.CompactionSummaryJSON == "" {
		t.Fatalf("expected one successful durable summary, calls=%d", calls.Load())
	}
	terminal, err := f.s.StartTerminal(f.ctx, f.scope, terminalStartRequest(), prepareTerminal(t, f.s, f.scope, "main"), key("terminal after compaction"))
	if err != nil {
		t.Fatal(err)
	}
	assertCapacityHeld := func(state domain.TerminalState) {
		t.Helper()
		waitTerminalState(t, f.s, f.scope, terminal.ID, state)
		if _, err := f.s.CompactSession(f.ctx, otherScope, other.SessionID, key("compaction while terminal "+string(state))); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("terminal in state %s released the compaction slot: %v", state, err)
		}
	}
	assertCapacityHeld(domain.TerminalRunning)
	_, proof := watchTerminal(t, t.Context(), f.s, f.scope, terminal.ID, "main")
	if _, err := f.s.CancelTerminal(f.ctx, f.scope, terminal.ID, proof, key("request terminal cancellation")); err != nil {
		t.Fatal(err)
	}
	terminalReceive(t, handle.cancels)
	assertCapacityHeld(domain.TerminalCancelRequested)
	handle.result <- domain.TerminalExit{}
	assertCapacityHeld(domain.TerminalUnknown)
}

func TestStructuredCompactionRejectsLateAuthorityChange(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "核验成员", domain.Permanent)
	f.p.run = noNativeFixture
	inFlight, release := make(chan platform.SummaryModelRequest, 1), make(chan struct{})
	startStructuredFixture(t, &f, summaryGatewayFunc(func(ctx context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
		inFlight <- req
		select {
		case <-ctx.Done():
			return platform.SummaryModelReceipt{RequestID: req.ID, State: domain.CompactionRequested}, ctx.Err()
		case <-release:
		}
		return fixtureSummary(ctx, req)
	}))
	history, before := postCompactionHistory(t, f, f.scope, member.ID, "候选重验", 22, false)
	scope := history[0].Scope
	if _, err := f.s.CompactSession(f.ctx, scope, before.SessionID, key("summary before authority change")); err != nil {
		t.Fatal(err)
	}
	var active platform.SummaryModelRequest
	select {
	case active = <-inFlight:
	case <-time.After(4 * time.Second):
		t.Fatal("gateway did not receive request")
	}
	if !strings.Contains(string(active.Prompt), history[0].Content) {
		t.Fatal("fixture failed to put the source in the request")
	}
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true}, key("change policy while summarizing")); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitFor(t, func() bool {
		page, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].CompactionState == domain.CompactionFailed &&
			page.Items[0].CompactionSummaryJSON == "" && page.Items[0].CompactedThroughMessageID == ""
	})
}

func TestStructuredCompactionDoesNotResendUnknownAfterRestart(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "重启成员", domain.Permanent)
	f.executor = routedInspectionProvider{f.p, "fixture-summary", t}
	f.p.run = noNativeFixture
	var calls atomic.Int32
	gateway := summaryGatewayFunc(func(ctx context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
		calls.Add(1)
		if err := req.Bind(domain.ProviderEvent{Process: &process, Selection: domain.ProviderSelection{ID: "fixture-summary"}}); err != nil {
			return platform.SummaryModelReceipt{RequestID: req.ID, State: domain.CompactionFailed}, err
		}
		return platform.SummaryModelReceipt{RequestID: req.ID, State: domain.CompactionRequested}, context.DeadlineExceeded
	})
	startStructuredFixture(t, &f, gateway)
	history, before := postCompactionHistory(t, f, f.scope, member.ID, "重启前历史", 19, false)
	scope := history[0].Scope
	request := key("maybe already metered")
	if _, err := f.s.CompactSession(f.ctx, scope, before.SessionID, request); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].CompactionState == domain.CompactionRequested &&
			page.Items[0].CompactionError != ""
	})
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	startStructuredFixture(t, &f, gateway)
	if state, err := f.s.CompactSession(f.ctx, scope, before.SessionID, request); err != nil ||
		state.CompactionState != domain.CompactionRequested || calls.Load() != 1 {
		t.Fatalf("replayed an unknown request: %+v %v calls=%d", state, err, calls.Load())
	}
	if _, err := f.s.CompactSession(f.ctx, scope, before.SessionID, key("different user retry")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("second request escaped the durable fence: %v", err)
	}
	if _, err := f.s.RecoverCompaction(f.ctx, scope, before.SessionID, key("still live")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("recovery released a compaction whose process group is still present: %v", err)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	if _, err := f.s.RecoverCompaction(f.ctx, scope, before.SessionID, key("explicit recovery")); err != nil {
		t.Fatal(err)
	}
	successor := successorSession(t, f, scope, before.SessionID)
	if successor.CompactionSummaryJSON != "" || successor.CompactedThroughMessageID != "" || calls.Load() != 1 {
		t.Fatalf("recovery claimed an unverified summary: %+v", successor)
	}
}

func TestStructuredCompactionRecoveryCarriesProvenPriorSummary(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "承接摘要成员", domain.Permanent)
	f.p.run = noNativeFixture
	var calls atomic.Int32
	startStructuredFixture(t, &f, summaryGatewayFunc(func(ctx context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
		if calls.Add(1) == 1 {
			return fixtureSummary(ctx, req)
		}
		return platform.SummaryModelReceipt{RequestID: req.ID, State: domain.CompactionRequested}, context.DeadlineExceeded
	}))
	initial, first := postCompactionHistory(t, f, f.scope, member.ID, "已核验早期历史", 25, false)
	scope := initial[0].Scope
	if _, err := f.s.CompactSession(f.ctx, scope, first.SessionID, key("known earlier compaction")); err != nil {
		t.Fatal(err)
	}
	prior := successorSession(t, f, scope, first.SessionID)
	_, second := postCompactionHistory(t, f, scope, member.ID, "后续未核验历史", 55, false)
	if prior.ID != second.SessionID || prior.CompactionSummaryJSON == "" {
		t.Fatal("fixture has no proven prior summary")
	}
	if _, err := f.s.CompactSession(f.ctx, scope, second.SessionID, key("uncertain second compaction")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		var session domain.Session
		err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
			session, err = r.Session(scope, second.SessionID)
			return err
		})
		return err == nil && session.CompactionState == domain.CompactionRequested && session.CompactionError != ""
	})
	if _, err := f.s.RecoverCompaction(f.ctx, scope, second.SessionID, key("recover with proven prior")); err != nil {
		t.Fatal(err)
	}
	replacement := successorSession(t, f, scope, second.SessionID)
	if replacement.CompactionSummaryJSON != prior.CompactionSummaryJSON ||
		replacement.CompactedThroughSequence != prior.CompactedThroughSequence ||
		replacement.CompactedThroughMessageID != prior.CompactedThroughMessageID || calls.Load() != 2 {
		t.Fatal("recovery changed previously proven coverage or sent the unknown request again")
	}
	f.message(t, domain.MessageInput{Content: "恢复后继续",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("use preserved summary"))
	resumed := nextRun(t, f.p)
	if resumed.SessionID != replacement.ID || !strings.Contains(resumed.Prompt, initial[0].Content) ||
		!strings.Contains(resumed.Prompt, `"summary":`) {
		t.Fatal("the resumed prompt did not use the proven summary from its source session")
	}
}
