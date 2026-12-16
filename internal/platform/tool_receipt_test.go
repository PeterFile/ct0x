package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestFailedMessageCallSurvivesSuccessfulReply(t *testing.T) {
	f := newFixture(t)
	owner, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "Yangjian", Role: "协调", ProviderID: "test", Lifecycle: domain.Permanent, Tools: []domain.ToolName{domain.ToolListMembers}}, key("owner"))
	if err != nil {
		t.Fatal(err)
	}
	peer := f.member(t, "codex", domain.Permanent)
	const reply = "联系未成功，暂时无法核实。"
	f.p.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{Process: process, NativeSessionID: "native", State: domain.RunUnknown, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, NativeSessionID: "native", AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		id, err := f.s.AuthenticateMember(ctx, request.MCPToken)
		if err != nil || id.MemberID != owner.ID {
			t.Errorf("member: %v", err)
			return receipt, err
		}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveThinking, Text: "private-thought"}}); err != nil {
			return receipt, err
		}
		call := domain.ProviderToolActivity{Key: "private-call", Kind: domain.LiveConnector, State: domain.LiveToolRunning, Operation: domain.ToolSendMessage}
		event := domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &call, Phase: domain.LiveWorking}}
		if err := emit(event); err != nil {
			return receipt, err
		}
		active, err := f.s.AgentRun(ctx, id.TurnID)
		if err != nil || len(active.ActiveTools) != 1 || active.ActiveTools[0].State != domain.LiveToolRunning || active.ActiveTools[0].Uncertain || active.Receipt != nil ||
			len(active.ActivePhases) != 2 || active.ActivePhases[1].StartedAt != active.ActiveTools[0].StartedAt || active.ActivePhases[1].FinishedAt != "" {
			t.Errorf("active call: %+v err=%v", active.ActiveTools, err)
			return receipt, domain.PreconditionFailed
		}
		_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("contact").PayloadSHA256, Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "contact"}, Content: "不应发送", RecipientMemberIDs: []domain.ID{peer.ID}}})
		if !errors.Is(err, domain.Forbidden) {
			t.Errorf("contact should fail: %v", err)
			return receipt, err
		}
		call.State = domain.LiveToolFailed
		for range 2 {
			if err := emit(event); err != nil {
				return receipt, err
			}
		}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveResponding, Text: reply}}); err != nil {
			return receipt, err
		}
		end := time.Now().UTC()
		receipt.State, receipt.Text, receipt.FinishedAt = domain.RunSucceeded, reply, &end
		return receipt, nil
	}
	f.message(t, domain.MessageInput{Content: "让 codex 自己介绍一下", RecipientMemberIDs: []domain.ID{owner.ID}}, key("question"))
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var turn domain.ID
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunSucceeded {
			return false
		}
		turn = runs.Items[0].ID
		return true
	})
	var run domain.AgentRun
	consoleREST(t, f, "/api/v1/me/agent-runs/"+string(turn), &run)
	if run.TaskID != "" || run.Reply == nil || run.Reply.Content != reply || run.Receipt == nil || len(run.Receipt.Tools) != 1 || len(run.Messages) != 0 {
		t.Fatalf("wrong reply/operation count: %+v", run)
	}
	tool := run.Receipt.Tools[0]
	raw, _ := json.Marshal(run.Receipt)
	if tool.Source != domain.LivePlatform || tool.Operation != domain.ToolSendMessage || tool.State != domain.LiveToolFailed || tool.StartedAt == "" ||
		tool.FinishedAt < tool.StartedAt || strings.Contains(string(raw), "private-") {
		t.Fatalf("invalid receipt: %+v", tool)
	}
	phases := run.Receipt.Phases
	if len(phases) != 3 || phases[0].Phase != domain.LiveThinking || phases[1].Phase != domain.LiveWorking || phases[2].Phase != domain.LiveResponding ||
		phases[0].FinishedAt != tool.StartedAt || phases[1].StartedAt != tool.StartedAt || tool.FinishedAt > phases[2].StartedAt || run.Receipt.FinishedAt == nil {
		t.Fatalf("incorrect public phase times: %+v", phases)
	}
	if end, err := time.Parse(time.RFC3339Nano, phases[2].FinishedAt); err != nil || !end.Equal(*run.Receipt.FinishedAt) {
		t.Fatalf("last phase did not use receipt end: %+v", phases[2])
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, peer.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Fatalf("target runs: %d err=%v", len(runs.Items), err)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 2 {
		t.Fatalf("expected only question and reply: %d err=%v", len(history.Items), err)
	}
	var published domain.Page[domain.Message]
	consoleREST(t, f, channelAPI(f.scope)+"/messages", &published)
	if len(published.Items) != 2 || published.Items[0].ID != run.Reply.ID || published.Items[1].ReplySteps != nil {
		t.Fatalf("invalid reply history: %+v", published)
	}
	if steps := published.Items[0].ReplySteps; steps == nil || steps.TurnID != turn || steps.Count != 1 || steps.Failed != 1 {
		t.Fatalf("missing failed operation: %+v", steps)
	}
	elapsed := run.Receipt.FinishedAt.Sub(run.CreatedAt).Milliseconds()
	if ms := published.Items[0].ReplySteps.ElapsedMS; ms == nil || *ms != elapsed || run.ElapsedMS == nil || *run.ElapsedMS != elapsed {
		t.Fatalf("回复摘要和本轮回执耗时不符，预期 %d 毫秒", elapsed)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	restarted, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err := restarted.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	history, err = restarted.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: run.Reply.ID})
	if err != nil || len(history.Items) != 1 || history.Items[0].ReplySteps == nil || !reflect.DeepEqual(history.Items[0].ReplySteps, published.Items[0].ReplySteps) {
		t.Fatalf("reply steps lost on restart: %+v, err=%v", history, err)
	}
	restored, err := restarted.AgentRun(f.ctx, turn)
	if err != nil || restored.Receipt == nil || len(restored.Receipt.Tools) != 1 || restored.Receipt.Tools[0] != tool || !slices.Equal(restored.Receipt.Phases, phases) || restored.Reply == nil || restored.Reply.ID != run.Reply.ID {
		t.Fatalf("reloaded receipt mismatch, err=%v", err)
	}
}
