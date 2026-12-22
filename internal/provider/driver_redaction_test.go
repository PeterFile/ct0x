package provider

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
)

type streamingDriver struct {
	contractDriver
}

func (d *streamingDriver) Run(_ context.Context, req domain.RunRequest, send func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	prefix := req.MCPToken[:5]
	for _, activity := range []domain.ProviderActivity{
		{Text: "draft" + prefix},
		{Text: "回复" + prefix, ReplaceText: true},
		{Phase: domain.LiveThinking, Text: "ignored", ReplaceText: true},
		{Text: req.MCPToken[5:9]},
		{Tool: &domain.ProviderToolActivity{Key: req.MCPToken}},
		{Text: req.MCPToken[9:] + "。"},
	} {
		if err := send(domain.ProviderEvent{Activity: &activity}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
	}
	return domain.ExecutionReceipt{
		State:         domain.RunSucceeded,
		Text:          "回复" + req.MCPToken + "。",
		UsageCalls:    []domain.UsageCall{{Model: req.MCPToken, CostBasis: domain.UsageCostBasis(req.MCPToken)}, {Model: "clean", CostBasis: domain.UsageActual}},
		ContextWindow: &domain.ContextWindowObservation{Model: req.MCPToken},
		Accounting:    &domain.InferenceAccounting{ResponseIDs: []string{"safe", req.MCPToken}, Cost: &domain.MonetaryCost{Amount: req.MCPToken}},
	}, nil
}

func (d *streamingDriver) Compact(_ context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	for _, text := range []string{req.MCPToken[:3], req.MCPToken[3:]} {
		if err := req.BindCompaction(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: text}}); err != nil {
			return domain.CompactionReceipt{}, err
		}
	}
	return domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: req.MCPToken, Reason: req.MCPToken,
		Accounting: &domain.InferenceAccounting{ResponseIDs: []string{req.MCPToken}, Cost: &domain.MonetaryCost{Currency: req.MCPToken}}}, nil
}

func TestDriverRegistryProtectsSplitTokensAndCompaction(t *testing.T) {
	r := NewDriverRegistry()
	defer r.Close()
	d := &streamingDriver{contractDriver{spec: DriverSpec{ID: "stream", DisplayName: "外部助手", Transport: "custom", Capabilities: domain.DriverCapabilities{MCPToolRoute: true, Compact: true}}}}
	if err := r.Register(d); err != nil {
		t.Fatal(err)
	}
	const token = "sensitive-fixture-only"
	req := domain.RunRequest{ProviderID: "stream", CWD: t.TempDir(), Prompt: "hello", SessionID: "turn", MCPURL: fixtureMCPURL, MCPToken: token, ClaimToken: token}
	var live string
	send := func(e domain.ProviderEvent) error {
		if e.Activity == nil {
			return nil
		}
		if e.Activity.ReplaceText {
			live = ""
		}
		live += e.Activity.Text
		if strings.Contains(live, token[:5]) || e.Activity.Tool != nil && strings.Contains(e.Activity.Tool.Key, token) {
			t.Error("token content reached the live stream")
		}
		return nil
	}
	got, err := r.Run(t.Context(), req, send)
	if err != nil || live != "回复[已脱敏]。" || got.Text != live {
		t.Errorf("stream redaction did not match final answer: %v", err)
	}
	if len(got.UsageCalls) != 2 || got.UsageCalls[0].CostBasis != domain.UsageUnknown || got.UsageCalls[1].CostBasis != domain.UsageActual ||
		got.UsageCalls[1].Model != "clean" || strings.Contains(got.UsageCalls[0].Model, token) ||
		got.ContextWindow != nil || got.Accounting == nil || got.Accounting.Cost != nil || len(got.Accounting.ResponseIDs) != 1 || got.Accounting.ResponseIDs[0] != "safe" {
		t.Error("unexpected usage metadata")
	}
	live = ""
	req.NativeSessionID, req.BindCompaction = "session", send
	compact, err := r.Compact(t.Context(), req)
	if err != nil || live != "[已脱敏]" || compact.NativeSessionID != "" || strings.Contains(compact.Reason, token) || compact.Accounting != nil && (compact.Accounting.Cost != nil || len(compact.Accounting.ResponseIDs) != 0) {
		t.Errorf("unexpected compaction receipt: %v", err)
	}
	req.NativeSessionID = token
	if invalid, err := r.Compact(t.Context(), req); !errors.Is(err, domain.Invalid) || invalid.NativeSessionID != "" {
		t.Errorf("invalid session id containing token: %v", err)
	}
}

func TestDriverActivityRedactionPreservesVisibleText(t *testing.T) {
	var live string
	send := redactedDriverEvents(func(e domain.ProviderEvent) error {
		if e.Activity.ReplaceText {
			live = ""
		}
		if e.Activity.Phase != domain.LiveThinking {
			live += e.Activity.Text
		}
		return nil
	}, "sensitive-fixture-only")
	for _, activity := range []domain.ProviderActivity{
		{Text: "status"},
		{Text: "x", Phase: domain.LiveThinking, ReplaceText: true},
		{Text: "!"},
	} {
		if err := send(domain.ProviderEvent{Activity: &activity}); err != nil {
			t.Fatal(err)
		}
	}
	if live != "status!" {
		t.Errorf("visible stream changed: %q", live)
	}
}

func TestDriverActivityRedactionSerializesDelivery(t *testing.T) {
	var active, delivered atomic.Int32
	send := redactedDriverEvents(func(domain.ProviderEvent) error {
		if active.Add(1) != 1 {
			t.Error("overlapping callbacks")
		}
		runtime.Gosched()
		delivered.Add(1)
		active.Add(-1)
		return nil
	}, "sensitive-fixture-only")
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			if err := send(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "item", ReplaceText: i%3 == 0}}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if delivered.Load() != 32 {
		t.Fatalf("lost activity events: %d", delivered.Load())
	}
}
