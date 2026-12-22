package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestNativeProviderLiveActivityAndReceipt(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := testRegistry(t, map[string]string{"pi": fixture(t, "pi", "stream"), "codex": fixture(t, "codex", "stream")}, t.TempDir())
	for _, tc := range []struct {
		provider, toolKey, name, summary string
	}{{"pi", "call-pi", "bash", "go test"}, {"codex", "cmd-1", "commandExecution", "git diff"}} {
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
			tool := func(state domain.LiveToolState, summary string) domain.ProviderActivity {
				return domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &domain.ProviderToolActivity{
					Key: tc.toolKey, Kind: domain.LiveCommand, State: state,
					LiveToolDetails: domain.LiveToolDetails{Name: tc.name, Summary: summary},
				}}
			}
			want := []domain.ProviderActivity{
				{Phase: domain.LiveThinking},
				{Phase: domain.LiveResponding, Text: "答", ReplaceText: true},
				tool(domain.LiveToolRunning, tc.summary),
				tool(domain.LiveToolRunning, ""),
				tool(domain.LiveToolFailed, ""),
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
			var details domain.LiveToolDetails
			if state == domain.LiveToolPending {
				phase = ""
				details = domain.LiveToolDetails{Name: "read_file", Summary: "docs/fixture.md"}
			}
			return domain.ProviderActivity{Phase: phase, Tool: &domain.ProviderToolActivity{
				Key: "fixture-progress", Kind: kind, State: state, LiveToolDetails: details,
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

func TestNonInteractiveProgressPrecedesAcceptance(t *testing.T) {
	p, req := genericFixture(t, "non-interactive", "progress")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var stages []domain.LivePhase
	accepted := false
	receipt, err := p.Run(ctx, req, func(event domain.ProviderEvent) error {
		if event.AcceptedAt != nil {
			accepted = true
		}
		if event.Activity == nil {
			return nil
		}
		if accepted {
			t.Error("delivery accepted before non-interactive receipt verification")
		}
		stage := event.Activity.Phase
		stages = append(stages, stage)
		if stage == domain.LiveAwaitingReceipt {
			if !awaitFixture(ctx, req.CWD, "input-received") {
				return errors.New("fixture did not receive input")
			}
			return os.WriteFile(filepath.Join(req.CWD, "release"), nil, 0600)
		}
		return nil
	})
	if want := []domain.LivePhase{domain.LiveAwaitingReceipt, domain.LiveCheckingReceipt}; !reflect.DeepEqual(stages, want) {
		t.Fatalf("live stages = %v, want %v", stages, want)
	}
	if err != nil || !accepted || receipt.AcceptedAt == nil || receipt.State != domain.RunSucceeded || receipt.Text != "reply" {
		t.Fatalf("terminal receipt = %+v, err = %v", receipt, err)
	}
}

func TestNativeToolCorrelationAndErrorSignals(t *testing.T) {
	var seen []domain.ProviderToolActivity
	sink := activitySink{cwd: t.TempDir(), event: func(e domain.ProviderEvent) error {
		if e.Activity.Tool != nil {
			seen = append(seen, *e.Activity.Tool)
		}
		return nil
	}}
	for _, raw := range []string{
		`{"type":"tool_execution_start","toolCallId":"send","toolName":"mcp__aw_member__send_message","args":{"content":"private","target":"other"}}`,
		`{"type":"tool_execution_end","toolCallId":"send","toolName":"mcp__aw_member__send_message","isError":true}`,
		`{"type":"tool_execution_end","toolCallId":"external","toolName":"mcp__other__send_message","isError":false}`,
		`{"type":"tool_execution_start","toolCallId":"read","toolName":"read","args":{"path":"config/token.pem"}}`,
	} {
		var frame piFrame
		if err := json.Unmarshal([]byte(raw), &frame); err != nil {
			t.Fatal(err)
		}
		if err := publishPiTool(&sink, frame); err != nil {
			t.Fatal(err)
		}
	}
	events := codexTurnEvents{thread: "chat", turn: "turn", activity: sink}
	for _, raw := range []string{
		`{"id":"a","type":"mcpToolCall","server":"aw_member","tool":"send_message","status":"completed","error":{"message":"private"}}`,
		`{"id":"b","type":"mcpToolCall","server":"other","tool":"send_message","status":"completed"}`,
		`{"id":"c","type":"commandExecution","status":"completed","commandActions":[{"type":"read","path":"notes.md"}]}`,
		`{"id":"d","type":"dynamicToolCall","status":"completed","success":false,"tool":"private"}`,
	} {
		params := json.RawMessage(`{"threadId":"chat","turnId":"turn","item":` + raw + `}`)
		if err := events.consume(codexFrame{Method: "item/completed", Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	if err := events.consume(codexFrame{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"chat","turn":{"id":"turn","status":"completed","items":[{"id":"f","type":"mcpToolCall","server":"aw_member","tool":"send_message","status":"failed"}]}}`)}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 9 || seen[0].Key != seen[1].Key || seen[1].State != domain.LiveToolFailed || seen[1].Operation != domain.ToolSendMessage ||
		seen[2].Operation != "" || seen[2].Name != "" || seen[2].Kind != domain.LiveConnector || seen[3].Summary != "" ||
		seen[4].Operation != domain.ToolSendMessage || seen[4].State != domain.LiveToolFailed || seen[5].Operation != "" || seen[5].Name != "" ||
		seen[6].Kind != domain.LiveRead || seen[6].Summary != "notes.md" || seen[7].State != domain.LiveToolFailed || seen[7].Name != "" ||
		seen[8].Operation != domain.ToolSendMessage || seen[8].State != domain.LiveToolFailed {
		t.Fatalf("native activity = %+v", seen)
	}
}

func TestPiCommandActivityReceipt(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	for _, tc := range []struct{ command, summary string }{
		{"cd /private/path && ls -la | head", "ls"},
		{"cd '/private && path' && head -40 private.txt && echo private", "head"},
		{"cd -- \"/private path\"; sed -n '1,3p' private.txt", "sed"},
		{"cd /private/path&&grep private file | wc -l", "grep"},
		{"/bin/zsh -lc 'cd /private && git diff -- private'", "git diff"},
		{"sleep 12", "sleep"},
		{"cd /private && unknown private && ls", ""},
		{"cd '/private && ls -la'", ""},
		{"cd /private || grep private file", ""},
		{"cd $(private) && head private", ""},
	} {
		events := coordination.NewEvents()
		sink := activitySink{event: func(event domain.ProviderEvent) error {
			events.PublishLiveActivity(scope, "turn", "member", *event.Activity)
			return nil
		}}
		args, err := json.Marshal(map[string]string{"command": tc.command})
		if err != nil {
			t.Fatal(err)
		}
		frame := piFrame{Type: "tool_execution_start", ToolName: "bash", ToolCallID: "call", Args: args}
		if err := publishPiTool(&sink, frame); err != nil {
			t.Fatal(err)
		}
		frame.Type, frame.Args, frame.IsError = "tool_execution_end", nil, new(bool)
		if err := publishPiTool(&sink, frame); err != nil {
			t.Fatal(err)
		}
		tools := events.ActivityReceipt(scope, "turn", "member", "", nil).Tools
		if len(tools) != 1 || tools[0].State != domain.LiveToolSucceeded || tools[0].Summary != tc.summary {
			t.Errorf("command %q: expected summary %q, got %+v", tc.command, tc.summary, tools)
		}
	}
}
