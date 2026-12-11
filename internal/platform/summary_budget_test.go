package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func TestOverbudgetSummaryReusesNativeDelta(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "协作成员", domain.Permanent)
	scope := f.scope
	otherChannel := sliceChannel(t, f, false)
	foreign := otherChannel.message(t, domain.MessageInput{Content: "另一频道专属记录",
		RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("other channel")).Message
	otherMember := otherChannel.member(t, worker.Name, domain.Permanent)
	var moved domain.Message
	for i := range 15 {
		label := fmt.Sprintf("历史记录 %02d", i)
		m := f.message(t, domain.MessageInput{Content: label + strings.Repeat("a", 256),
			RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key(label)).Message
		if i == 0 {
			moved = m
		}
	}

	source := sliceChannel(t, f, true).scope
	const secret = "单独授权的成果正文"
	content := secret
	version, err := f.s.PublishArtifact(f.ctx, source, domain.PublishInput{Name: "限域成果", Content: &content}, key("source version"))
	if err != nil {
		t.Fatal(err)
	}
	ref := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	grant, err := f.s.GrantArtifactRead(f.ctx, scope, domain.ArtifactReadGrantInput{
		SourceChannel:     domain.SourceChannel{SourceProjectID: source.ProjectID, SourceChannelID: source.ChannelID},
		RecipientMemberID: worker.ID, ArtifactID: ref.ArtifactID, VersionID: ref.VersionID,
	}, key("grant source version"))
	if err != nil {
		t.Fatal(err)
	}
	ready, release := make(chan struct{}, 1), make(chan struct{})
	var calls atomic.Int32
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		native := req.NativeSessionID
		if count := calls.Add(1); count > 1 && native == "" {
			native = fmt.Sprintf("overflow-native-%d", count)
		}
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, NativeSessionID: native}, nil
	}
	startStructuredFixture(t, &f, summaryGatewayFunc(fixtureSummary))
	h := sliceRoutes(t, f)

	const budget = 64 << 10
	const largeRequest = 63 << 10
	type packet struct {
		Scope          domain.Scope         `json:"scope"`
		Responsibility string               `json:"responsibility"`
		AfterSequence  int64                `json:"after_sequence"`
		Summary        *contextpack.Summary `json:"summary"`
		History        []domain.Message     `json:"history"`
		Overflow       []contextpack.Source `json:"overflow"`
		Pending        []domain.Message     `json:"pending"`
	}
	run := func(scope domain.Scope, label string, size int, canRead bool) (domain.RunRequest, packet, string) {
		t.Helper()
		text := label + strings.Repeat("x", size)
		target := f
		target.scope = scope
		member := worker
		if scope == otherChannel.scope {
			member = otherMember
		}
		m := target.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(label)).Message
		req := nextRun(t, f.p)
		select {
		case <-ready:
		case <-time.After(4 * time.Second):
			t.Fatal("provider did not accept the turn")
		}
		var input packet
		if err := json.Unmarshal([]byte(req.Prompt), &input); err != nil {
			t.Fatal(err)
		}
		if len(req.Prompt) > budget || input.Scope != scope || req.PromptCacheKey != string(req.SessionID) ||
			len(input.Pending) != 1 || input.Pending[0].ID != m.ID || input.Pending[0].Content != text {
			t.Fatalf("%s: invalid scope, cache key, budget or pending message", label)
		}
		body := sliceMCP(t, h, req.MCPToken, domain.ToolReadArtifactInput{ArtifactRef: ref, ReadGrantID: grant.ID})
		if strings.Contains(body, secret) != canRead || strings.Contains(body, `"isError":true`) == canRead {
			t.Fatalf("%s: canRead=%t, got %s", label, canRead, body)
		}
		release <- struct{}{}
		saved := waitForContextRun(t, f, scope, member.ID, m.ID)
		if saved.Receipt == nil || saved.Receipt.AcceptedAt == nil {
			t.Fatalf("%s: missing accepted receipt", label)
		}
		return req, input, saved.Receipt.NativeSessionID
	}

	initial, _, _ := run(scope, "生成讨论摘要", 0, true)
	if _, err := f.s.CompactSession(f.ctx, scope, initial.SessionID, key("replace session")); err != nil {
		t.Fatal(err)
	}
	successor := successorSession(t, f, scope, initial.SessionID)
	if successor.ResumedFromID != initial.SessionID || !strings.Contains(successor.CompactionSummaryJSON, string(moved.ID)) ||
		len(successor.CompactionSummaryJSON)+largeRequest <= budget {
		t.Fatal("fixture did not persist a scoped summary large enough to exceed the budget with the pending input")
	}

	first, baseline, native := run(scope, "首轮长输入", largeRequest, true)
	if first.SessionID != successor.ID || first.NativeSessionID != "" || native != "overflow-native-2" ||
		baseline.AfterSequence != 0 || baseline.Responsibility != worker.Role || baseline.Summary != nil {
		t.Fatalf("overbudget baseline: session=%q native request=%q receipt=%q after=%d summary=%t",
			first.SessionID, first.NativeSessionID, native, baseline.AfterSequence, baseline.Summary != nil)
	}
	t.Logf("first overflow: prompt=%d bytes, pending=%d bytes, persisted summary=%d bytes, native=%q cache=%q",
		len(first.Prompt), len(baseline.Pending[0].Content), len(successor.CompactionSummaryJSON), native, first.PromptCacheKey)
	other, isolated, otherNative := run(foreign.Scope, "切到另一频道", 0, false)
	if other.NativeSessionID != "" || otherNative != "overflow-native-3" || other.PromptCacheKey == first.PromptCacheKey ||
		isolated.Summary != nil || strings.Contains(other.Prompt, string(moved.ID)) || !strings.Contains(other.Prompt, foreign.Content) ||
		strings.Contains(first.Prompt, foreign.Content) {
		t.Fatal("channel switch did not isolate native context, cache and source data")
	}
	next, delta, continued := run(scope, "回到原频道的长输入", largeRequest, true)
	if next.NativeSessionID != native || continued != native || next.PromptCacheKey != first.PromptCacheKey ||
		delta.AfterSequence != baseline.Pending[0].Sequence || delta.Responsibility != "" || delta.Summary != nil ||
		len(delta.History) != 0 || len(delta.Overflow) != 0 {
		t.Fatalf("repeat overflow: native request=%q receipt=%q want=%q cache=%q want=%q after=%d want=%d baseline=%t history=%d overflow=%d",
			next.NativeSessionID, continued, native, next.PromptCacheKey, first.PromptCacheKey, delta.AfterSequence, baseline.Pending[0].Sequence,
			delta.Responsibility != "", len(delta.History), len(delta.Overflow))
	}
	t.Logf("repeat overflow after channel switch: native=%q cache=%q after=%d", continued, next.PromptCacheKey, delta.AfterSequence)

	if revoked, err := f.s.RevokeArtifactRead(f.ctx, scope, grant.ID, key("revoke source version")); err != nil || revoked.Status != domain.GrantRevoked {
		t.Fatalf("revocation state=%s err=%v", revoked.Status, err)
	}
	reset, revoked, newNative := run(scope, "撤权后的长输入", largeRequest, false)
	if reset.NativeSessionID != "" || newNative != "overflow-native-5" || reset.PromptCacheKey != first.PromptCacheKey ||
		revoked.AfterSequence != 0 || revoked.Responsibility != worker.Role || revoked.Summary != nil || strings.Contains(reset.Prompt, string(grant.ID)) {
		t.Fatalf("revocation did not reset the overbudget context: native request=%q receipt=%q after=%d", reset.NativeSessionID, newNative, revoked.AfterSequence)
	}
	again, afterRevoke, _ := run(scope, "撤权后继续长输入", largeRequest, false)
	if again.NativeSessionID != newNative || again.PromptCacheKey != first.PromptCacheKey || afterRevoke.AfterSequence != revoked.Pending[0].Sequence {
		t.Fatalf("revoked context did not resume: native request=%q after=%d", again.NativeSessionID, afterRevoke.AfterSequence)
	}

	small, restored, restoredNative := run(scope, "预算恢复", 0, false)
	if small.NativeSessionID != newNative || restoredNative != newNative ||
		restored.AfterSequence != afterRevoke.Pending[0].Sequence ||
		strings.Contains(small.Prompt, foreign.Content) || strings.Contains(small.Prompt, string(grant.ID)) {
		t.Fatal("budget recovery left the authorized channel or restored a revoked artifact grant")
	}
	follow, tail, _ := run(scope, "继续普通讨论", 0, false)
	if follow.NativeSessionID != restoredNative || follow.PromptCacheKey != first.PromptCacheKey ||
		tail.AfterSequence != restored.Pending[0].Sequence || tail.Summary != nil || tail.Responsibility != "" {
		t.Fatal("restored summary context did not resume with a delta")
	}
	t.Logf("revocation denied the version and reset to native=%q; channel resumed on native=%q", newNative, restoredNative)
}
