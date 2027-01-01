package platform_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestChannelNativeContinuationIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, accepted, repeated, final string
		conflict                        bool
	}{
		{"same", "original", "original", "original", false},
		{"absent", "", "", "", false},
		{"late", "", "", "original", false},
		{"wrong_acceptance", "other", "", "original", true},
		{"combined", "other", "", "original", true},
		{"wrong_retry", "original", "other", "original", true},
		{"wrong_receipt", "original", "", "other", true},
		{"wrong_late_receipt", "", "", "other", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "助手", domain.Permanent)
			f.p.run = func(_ context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				accepted, final, reply := "original", "original", "已核对"
				second := req.NativeSessionID != "" && strings.Contains(req.Prompt, "核对第二项")
				if second {
					accepted, final, reply = tc.accepted, tc.final, "第二轮回执"
				}
				ack := domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: accepted}
				if second && tc.name == "combined" {
					ack.Process = &process
				} else if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				err := emit(ack)
				if ack.Process != nil && err != nil {
					return domain.ExecutionReceipt{}, err
				}
				if err == nil && tc.repeated != "" && second {
					err = emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: tc.repeated})
				}
				return domain.ExecutionReceipt{Process: process, State: domain.RunSucceeded, NativeSessionID: final,
					Text: reply, AcceptedAt: &at, FinishedAt: &at}, err
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			send := func(text string) (domain.RunRequest, domain.AgentRun) {
				t.Helper()
				m := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(text))
				req := nextRun(t, f.p)
				var run domain.AgentRun
				waitFor(t, func() bool {
					page, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
					if err != nil {
						t.Fatal(err)
					}
					run = page.Items[0]
					return run.Trigger != nil && run.Trigger.ID == m.Message.ID && (run.Receipt != nil || run.State == domain.RunUnknown)
				})
				return req, run
			}
			send("核对第一项")
			second, run := send("核对第二项")
			if second.NativeSessionID != "original" {
				t.Fatalf("第二轮未续接 %q", second.NativeSessionID)
			}
			if tc.conflict {
				if run.State != domain.RunUnknown || run.Reply != nil || run.Receipt != nil && run.Receipt.Text != "" {
					t.Fatalf("原生会话冲突仍采信执行结果 %+v", run)
				}
				f.p.inspect.Store(domain.ProcessAbsent)
				if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, run.ID, domain.ReconcileInput{
					Process: process, Mode: domain.ReconcileNoWriteOps}, key("reconcile")); err != nil {
					t.Fatal(err)
				}
			} else if run.State != domain.RunSucceeded {
				t.Fatalf("合法回执被拒绝 %s", run.State)
			}
			next, _ := send("核对第三项")
			if tc.conflict || tc.accepted == "" {
				if next.NativeSessionID != "" || !strings.Contains(next.Prompt, "核对第一项") || !strings.Contains(next.Prompt, "核对第二项") || tc.conflict && next.PromptCacheKey == second.PromptCacheKey {
					t.Fatalf("未重建上下文，续接 %q，提示 %s", next.NativeSessionID, next.Prompt)
				}
			} else if next.NativeSessionID != "original" || strings.Contains(next.Prompt, "核对第一项") {
				t.Fatal("合法续接没有按增量发送")
			}
		})
	}
}
