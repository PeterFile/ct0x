package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestChatContextProbe(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "默认接话人", domain.Permanent)
	setChatDefault(t, f, member.ID, "default")
	handler := mcpEvidenceHandler(t, f.s)
	ready, finish := make(chan struct{}), make(chan string)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case ready <- struct{}{}:
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
		select {
		case text := <-finish:
			end := time.Now().UTC()
			return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: text, AcceptedAt: &at, FinishedAt: &end}, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for i, input := range []string{"把欢迎文案改成早上好", "刚才改了什么？"} {
		start := time.Now()
		msg := f.message(t, domain.MessageInput{Content: input}, key(input))
		req := nextRun(t, f.p)
		dispatch := time.Since(start)
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("provider did not accept")
		}
		if !strings.Contains(req.Prompt, input) {
			t.Fatal("missing trigger")
		}
		if i == 1 {
			for _, field := range []string{"excerpt_only", "excerpts", "overflow", "omitted messages", "Retrieve the original text from channel history"} {
				if !strings.Contains(req.SystemPrompt, field) {
					t.Errorf("缺少短摘与历史回读指引 %s", field)
				}
			}
		}
		r := httptest.NewRequest(http.MethodPost, req.MCPURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Header.Set("Authorization", "Bearer "+req.MCPToken)
		r.Header.Set("MCP-Protocol-Version", domain.MemberMCPVersion)
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		var result struct {
			Result struct{ Tools []struct{ Name string } }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Result.Tools) == 0 {
			t.Fatalf("tools/list HTTP %d", w.Code)
		}
		var tools []string
		for _, tool := range result.Result.Tools {
			tools = append(tools, tool.Name)
		}
		reply := "把欢迎文案改成了早上好。"
		if i == 0 {
			reply += strings.Repeat("测试通过。", 512)
		}
		finish <- reply
		run := waitProviderRun(t, f, member.ID, domain.RunSucceeded)
		elapsed := time.Since(start)
		if run.Trigger == nil || run.Trigger.ID != msg.Message.ID || run.Reply == nil || run.Reply.Content != reply {
			t.Fatal("reply or trigger mismatch")
		}
		runs, err := f.s.AgentRuns(f.ctx, f.scope, "", domain.PageQuery{})
		if err != nil || len(runs.Items) != i+1 {
			t.Fatalf("runs %d %v", len(runs.Items), err)
		}
		var wakes int
		if err := f.db.View(f.ctx, func(r domain.Reader) error { items, err := r.TurnWakeups(run.ID); wakes = len(items); return err }); err != nil || wakes != 1 {
			t.Fatalf("wakeups %d %v", wakes, err)
		}
		t.Logf("turn=%d dispatch_us=%d reply_us=%d prompt_bytes=%d system_bytes=%d wakeups=%d cumulative_runs=%d tools=%v", i+1, dispatch.Microseconds(), elapsed.Microseconds(), len(req.Prompt), len(req.SystemPrompt), wakes, len(runs.Items), tools)
	}
}
