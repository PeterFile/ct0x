package provider

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeProviderLiveActivityAndReceipt(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(fixture(t, "pi", "stream"), fixture(t, "codex", "stream"), t.TempDir())
	for _, tc := range []struct {
		provider, toolKey string
	}{{"pi", "call-pi"}, {"codex", "cmd-1"}} {
		t.Run(tc.provider, func(t *testing.T) {
			req := domain.RunRequest{ProviderID: tc.provider, SessionID: "native-progress-test", Prompt: "only new input", CWD: t.TempDir()}
			accepted := false
			var activity []domain.ProviderActivity
			receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
				if event.AcceptedAt != nil {
					accepted = true
				}
				if event.Activity != nil {
					if !accepted {
						t.Fatal("live reply preceded the input receipt")
					}
					activity = append(activity, *event.Activity)
				}
				return nil
			})
			tool := func(state domain.LiveToolState) domain.ProviderActivity {
				return domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &domain.ProviderToolActivity{
					Key: tc.toolKey, Kind: domain.LiveCommand, State: state,
				}}
			}
			want := []domain.ProviderActivity{
				{Phase: domain.LiveThinking},
				{Phase: domain.LiveResponding, Text: "答", ReplaceText: true},
				tool(domain.LiveToolRunning),
				tool(domain.LiveToolRunning),
				tool(domain.LiveToolFailed),
				{Phase: domain.LiveResponding, Text: "复"},
				{Phase: domain.LiveResponding, Text: "答复", ReplaceText: true},
			}
			if !reflect.DeepEqual(activity, want) {
				t.Fatalf("activity = %+v, want %+v", activity, want)
			}
			if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "答复" ||
				receipt.AcceptedAt == nil || receipt.FinishedAt == nil ||
				receipt.Usage == nil || *receipt.Usage != (domain.Usage{InputTokens: 100, CacheReadTokens: 75, OutputTokens: 6}) {
				t.Fatalf("terminal receipt = %+v, err = %v", receipt, err)
			}
		})
	}
}

func TestACPLiveActivityAndReceipt(t *testing.T) {
	t.Run("current prompt", func(t *testing.T) {
		p, req := genericFixture(t, "acp", "tool-progress")
		var accepted bool
		var activity []domain.ProviderActivity
		receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
			if event.AcceptedAt != nil {
				accepted = true
			}
			if event.Activity != nil {
				if (event.Activity.Text != "") != accepted {
					t.Fatal("only the first valid text update confirms prompt acceptance")
				}
				activity = append(activity, *event.Activity)
			}
			return nil
		})
		tool := func(kind domain.LiveToolKind, state domain.LiveToolState) domain.ProviderActivity {
			phase := domain.LiveWorking
			if state == domain.LiveToolPending {
				phase = ""
			}
			return domain.ProviderActivity{Phase: phase, Tool: &domain.ProviderToolActivity{
				Key: "fixture-progress", Kind: kind, State: state,
			}}
		}
		want := []domain.ProviderActivity{
			{Phase: domain.LiveThinking},
			tool(domain.LiveRead, domain.LiveToolPending),
			tool("", domain.LiveToolRunning),
			tool("", domain.LiveToolSucceeded),
			{Phase: domain.LiveResponding, Text: "hello "},
			{Phase: domain.LiveResponding, Text: "world"},
		}
		if !reflect.DeepEqual(activity, want) {
			t.Fatalf("activity = %+v, want %+v", activity, want)
		}
		if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "hello world" || !accepted {
			t.Fatalf("terminal receipt = %+v, err = %v", receipt, err)
		}
	})
	t.Run("post-terminal text only contributes to the receipt", func(t *testing.T) {
		p, req := genericFixture(t, "acp", "trailing-update")
		var streamed string
		receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
			if event.Activity != nil {
				streamed += event.Activity.Text
			}
			return nil
		})
		if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "hello world after stop" || streamed != "hello world" {
			t.Fatalf("terminal receipt = %+v, live text = %q, err = %v", receipt, streamed, err)
		}
	})
	t.Run("callback failure leaves completion unknown", func(t *testing.T) {
		p, req := genericFixture(t, "acp", "tool-progress")
		rejected := errors.New("activity sink invalidated")
		receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
			if event.Activity != nil {
				return rejected
			}
			return nil
		})
		if !errors.Is(err, rejected) || receipt.State != domain.RunUnknown || receipt.AcceptedAt != nil || receipt.FinishedAt != nil {
			t.Fatalf("receipt = %+v, err = %v", receipt, err)
		}
	})
}

func TestLiveActivityDoesNotLeakMCPTokenAcrossChunks(t *testing.T) {
	var streamed string
	activity := activitySink{token: "secret-token", event: func(event domain.ProviderEvent) error {
		if event.Activity.ReplaceText {
			streamed = ""
		}
		streamed += event.Activity.Text
		return nil
	}}
	for _, text := range []string{"中文sec", "ret-to", "ken末尾"} {
		if err := activity.emit(domain.ProviderActivity{Text: text}); err != nil {
			t.Fatal(err)
		}
		if len(streamed) >= len("中文s") && streamed[len("中文"):len("中文s")] == "s" {
			t.Fatalf("partial authorization appeared in %q", streamed)
		}
	}
	if streamed != "中文[已脱敏]末尾" {
		t.Fatalf("live text = %q", streamed)
	}
	if err := activity.emit(domain.ProviderActivity{Text: "最终secret-token", ReplaceText: true}); err != nil {
		t.Fatal(err)
	}
	if streamed != "最终[已脱敏]" {
		t.Fatalf("replacement text = %q", streamed)
	}
}
