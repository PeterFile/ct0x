package platform_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRunInterruptionPersistsBeforeAcceptanceAndRedactsLiveReason(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
		want   string
	}{
		{"before acceptance", false, "断开"},
		{"after stop request", true, "已请求停止"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "导出助手", domain.Permanent)
			setChatDefault(t, f, member.ID, "interrupted default")
			stopped := make(chan struct{})
			stop := sync.OnceFunc(func() { close(stopped) })
			f.p.cancelRun = func(string, domain.ProcessIdentity, string) error {
				stop()
				return nil
			}
			f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				out := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, Interruption: domain.RunDriverDisconnected, Reason: "private-reason"}
				if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
					return out, err
				}
				if !tc.cancel {
					return out, emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "正在处理"}})
				}
				at := time.Now().UTC()
				out.AcceptedAt, out.NativeSessionID = &at, "accepted"
				if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: out.NativeSessionID}); err != nil {
					return out, err
				}
				select {
				case <-ctx.Done():
					return out, ctx.Err()
				case <-stopped:
					return out, nil
				}
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.message(t, domain.MessageInput{Content: "查询进展"}, key("interrupted request"))
			if tc.cancel {
				run := waitProviderRun(t, f, member.ID, domain.RunRunning)
				if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, run.ID, key("request stop")); err != nil {
					t.Fatal(err)
				}
			}
			run := waitProviderRun(t, f, member.ID, domain.RunUnknown)
			stored, err := f.s.AgentRun(f.ctx, run.ID)
			if err != nil || (stored.AcceptedAt != nil) != tc.cancel || stored.Receipt == nil || stored.Receipt.Interruption != domain.RunDriverDisconnected {
				t.Fatalf("execution receipt: %+v %v", stored.Receipt, err)
			}
			waitFor(t, func() bool {
				for _, frame := range f.s.Events().(domain.LiveActivityBus).LiveActivityFrames(f.scope, nil) {
					if frame.TurnID == run.ID && frame.State == domain.RunUnknown {
						if strings.Contains(frame.Reason, "private") || !strings.Contains(frame.Reason, tc.want) || !strings.Contains(frame.Reason, "核对") ||
							!strings.Contains(frame.Reason, "暂时无法确认是否完成") || !strings.Contains(frame.Reason, "不会自动重做") {
							t.Fatalf("unexpected visible reason: %q", frame.Reason)
						}
						return true
					}
				}
				return false
			})
		})
	}
}
