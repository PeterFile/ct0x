package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func piSteerFixture(scan *bufio.Scanner, mode string) {
	emit(map[string]string{"type": "agent_start"})
	emit(map[string]any{"type": "message_end", "message": map[string]string{"role": "user", "content": "only new input"}})
	emit(map[string]any{"type": "tool_execution_start", "toolName": "read", "toolCallId": "reading"})
	var input struct{ Type, ID, Message string }
	if !scan.Scan() || json.Unmarshal(scan.Bytes(), &input) != nil || input.Type != "steer" ||
		input.ID == "" || input.Message != "保留原有计分" {
		os.Exit(40)
	}
	ack := map[string]any{"type": "response", "command": "steer", "id": input.ID, "success": true, "data": map[string]string{"disposition": "queued"}}
	switch mode {
	case "pi-steer-rejected":
		ack["success"], ack["data"] = false, nil
	case "pi-steer-handled":
		ack["data"] = map[string]string{"disposition": "handled"}
	case "pi-steer-wrong-id":
		ack["id"] = "unrelated"
	case "pi-steer-late":
		emit(map[string]string{"type": "agent_end"})
	}
	if mode == "pi-steer-early" {
		emit(map[string]any{"type": "message_end", "message": map[string]string{"role": "user", "content": input.Message}})
	}
	emit(ack)
	emit(map[string]any{"type": "tool_execution_end", "toolName": "read", "toolCallId": "reading", "isError": false})
	if mode != "pi-steer-queued-only" && mode != "pi-steer-rejected" && mode != "pi-steer-early" {
		text := input.Message
		if mode == "pi-steer-changed" {
			text = "不同的指令"
		}
		emit(map[string]any{"type": "message_end", "message": map[string]any{
			"role": "user", "content": []any{map[string]string{"type": "text", "text": text}},
		}})
	}
	if mode == "pi-steer-consumed" {
		firstID := input.ID
		if !scan.Scan() || json.Unmarshal(scan.Bytes(), &input) != nil || input.ID == firstID ||
			input.Type != "steer" || input.Message != "再加一条" {
			os.Exit(41)
		}
		ack["id"] = input.ID
		emit(ack)
		emit(map[string]any{"type": "message_end", "message": map[string]string{"role": "user", "content": input.Message}})
	}
}

func TestPiSteerBindsInputToActiveTurn(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		outcome domain.SteerOutcome
	}{
		{"pi-steer-consumed", domain.SteerAccepted},
		{"pi-steer-early", domain.SteerAccepted},
		{"pi-steer-rejected", domain.SteerRejected},
		{"pi-steer-handled", domain.SteerUnknown},
		{"pi-steer-wrong-id", domain.SteerUnknown},
		{"pi-steer-late", domain.SteerUnknown},
		{"pi-steer-queued-only", domain.SteerUnknown},
		{"pi-steer-changed", domain.SteerUnknown},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
			dir := t.TempDir()
			paths := map[string]string{"pi": fixture(t, "pi", tc.mode)}
			driver := testRegistry(t, paths, dir)
			probe, err := driver.ProbeProvider(t.Context(), "pi")
			if err != nil || !probe.Capabilities.Steer || !probe.ObservedCapabilities.AppendInput {
				t.Fatalf("RPC steering unavailable, declared=%t observed=%t error=%v", probe.Capabilities.Steer, probe.ObservedCapabilities.AppendInput, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			req := domain.RunRequest{SessionID: "task-turn", ProviderID: "pi", Prompt: "only new input", ClaimToken: "this-claim", SingleUse: true, CWD: t.TempDir()}
			started := make(chan struct{}, 1)
			done := make(chan error, 1)
			var result domain.ExecutionReceipt
			go func() {
				var runErr error
				result, runErr = driver.Run(ctx, req, func(ev domain.ProviderEvent) error {
					if ev.Activity != nil && ev.Activity.Tool != nil {
						if ev.Activity.Tool.State == domain.LiveToolRunning {
							started <- struct{}{}
						} else if tc.mode == "pi-steer-late" {
							if _, ok := driver.ActiveSteerTarget(req.SessionID, req.ClaimToken); ok {
								t.Error("steer target remained open after agent_end")
							}
						}
					}
					return nil
				})
				done <- runErr
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("run ended before tool: %s %v", result.State, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			target, ok := driver.ActiveSteerTarget(req.SessionID, req.ClaimToken)
			if !ok || target.NativeSessionID != "native-1" || target.NativeTurnID == "" || target.Selection != probe.Selection() {
				t.Fatalf("missing target on live task: %+v", target)
			}
			if _, ok := driver.ActiveSteerTarget(req.SessionID, "stale-claim"); ok {
				t.Fatal("foreign claim could steer")
			}
			in := domain.SteerRequest{SessionID: req.SessionID, Target: target, ClaimToken: req.ClaimToken, MessageID: "message-1", Text: "保留原有计分"}
			stale := in
			stale.Target.NativeTurnID = "other-turn"
			if got := driver.Steer(ctx, stale); got.Outcome != domain.SteerRejected {
				t.Fatalf("stale target: %+v", got)
			}
			stopped, stop := context.WithCancel(ctx)
			stop()
			if got := driver.Steer(stopped, in); got.Outcome != domain.SteerRejected {
				t.Fatalf("cancelled before send: %+v", got)
			}
			got := driver.Steer(ctx, in)
			if got.Outcome != tc.outcome || (got.Outcome == domain.SteerAccepted && got.NativeTurnID != target.NativeTurnID) {
				t.Errorf("steer = %+v, want %s", got, tc.outcome)
			}
			if tc.mode == "pi-steer-consumed" {
				if repeated := driver.Steer(ctx, in); repeated != got {
					t.Errorf("retry changed the receipt: %+v", repeated)
				}
				another := in
				another.MessageID, another.Text = "message-2", "再加一条"
				if receipt := driver.Steer(ctx, another); receipt != got {
					t.Errorf("second message: %+v", receipt)
				}
			}
			if err := <-done; err != nil || result.State != domain.RunSucceeded || result.Text != "答复" {
				t.Fatalf("original task: %+v %v", result, err)
			}
			if _, ok := driver.ActiveSteerTarget(req.SessionID, req.ClaimToken); ok {
				t.Fatal("settled turn still steerable")
			}
			if got := driver.Steer(ctx, in); got.Outcome != domain.SteerRejected {
				t.Fatal("late request not rejected")
			}
			cold := testRegistry(t, paths, dir)
			if got := cold.ReconcileSteer(ctx, in); got.Outcome != tc.outcome {
				t.Fatalf("recovered receipt: %+v", got)
			}
			changed := in
			changed.Text += "！"
			for _, other := range []domain.SteerRequest{changed, stale} {
				if got := cold.ReconcileSteer(ctx, other); got.Outcome != domain.SteerUnknown {
					t.Fatalf("foreign receipt: %+v", got)
				}
			}
		})
	}
}

func TestDriversWithoutSteerCannotReportAcceptance(t *testing.T) {
	registry := testRegistry(t, nil, t.TempDir())
	addTestAdapter(t, registry, AdapterDescriptor{ID: "external", Path: "/bin/false", Transport: TransportNonInteractive, Timeout: time.Second})
	for _, name := range []string{"claude", "opencode", "external"} {
		spec, ok := registry.Spec(name)
		if !ok || spec.Capabilities.Steer {
			t.Errorf("invalid declaration: %s", name)
		}
		in := domain.SteerRequest{Target: domain.SteerTarget{Selection: domain.ProviderSelection{ID: name}}}
		if registry.Steer(t.Context(), in).Outcome != domain.SteerRejected || registry.ReconcileSteer(t.Context(), in).Outcome != domain.SteerUnknown {
			t.Errorf("unsupported target: %s", name)
		}
	}
}
