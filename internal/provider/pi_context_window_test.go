package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const piContextStatsReplay = `{"sessionId":"native-1","userMessages":0,"assistantMessages":0,"toolCalls":0,"toolResults":0,"totalMessages":1,"tokens":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0},"cost":0,"contextUsage":{"tokens":357,"contextWindow":272000,"percent":0.13125}}`

func TestPiContextWindowAfterSettledTurn(t *testing.T) {
	for _, test := range []struct {
		mode        string
		commands    []string
		state       domain.RunState
		wantContext bool
	}{
		{"settled", []string{"prompt", "get_session_stats", "get_state"}, domain.RunSucceeded, true},
		{"late-stats", []string{"prompt", "get_session_stats", "get_state"}, domain.RunSucceeded, true},
		{"truncated", []string{"prompt", "get_session_stats", "get_state"}, domain.RunTruncated, true},
		{"changed-model", []string{"prompt", "get_session_stats", "get_state"}, domain.RunSucceeded, false},
		{"active-state", []string{"prompt", "get_session_stats", "get_state"}, domain.RunSucceeded, false},
		{"foreign-session", []string{"prompt", "get_session_stats"}, domain.RunSucceeded, false},
		{"missing-window", []string{"prompt", "get_session_stats"}, domain.RunSucceeded, false},
		{"null-tokens", []string{"prompt", "get_session_stats"}, domain.RunSucceeded, false},
		{"rejected", []string{"prompt", "get_session_stats"}, domain.RunSucceeded, false},
		{"no-response", []string{"prompt", "get_session_stats"}, domain.RunSucceeded, false},
		{"no-generation", []string{"prompt"}, domain.RunSucceeded, false},
		{"failed", []string{"prompt"}, domain.RunFailed, false},
	} {
		t.Run(test.mode, func(t *testing.T) {
			state := piState{SessionID: "native-1", SessionFile: filepath.Join(t.TempDir(), "session.jsonl")}
			state.Model.Provider, state.Model.ID = "openai-codex", "fixture"
			if err := os.WriteFile(state.SessionFile, []byte("{\"type\":\"session\",\"id\":\"native-1\"}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			stdin, input, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			defer input.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			incoming := make(chan json.RawMessage, 16)
			completed := make(chan piContextReplayResult, 1)
			go func() {
				defer close(incoming)
				completed <- replayPiContext(ctx, stdin, incoming, state, test.mode)
			}()

			generation := "context-generation"
			if test.mode == "no-generation" {
				generation = ""
			}
			w := &wire{ctx: ctx, input: input, incoming: incoming}
			var receipt domain.ExecutionReceipt
			err = runPi(w, domain.RunRequest{Prompt: "上下文统计测试"}, state, &receipt, nil, false, nil)
			var observation *domain.ContextWindowObservation
			var sampleErr, wantSampleErr error
			if err == nil && (receipt.State == domain.RunSucceeded || receipt.State == domain.RunTruncated) {
				observation, sampleErr = samplePiContextWindow(w, state, generation)
			}
			switch test.mode {
			case "rejected":
				wantSampleErr = piRejected
			case "no-response":
				wantSampleErr = context.DeadlineExceeded
			case "active-state", "changed-model":
				wantSampleErr = domain.Unavailable
			}
			if !errors.Is(sampleErr, wantSampleErr) {
				t.Fatalf("Pi sample error = %v, want %v", sampleErr, wantSampleErr)
			}
			_ = input.Close()
			replay := <-completed
			if replay.err != nil || !slices.Equal(replay.commands, test.commands) {
				t.Fatalf("Pi requests = %v, want %v: %v", replay.commands, test.commands, replay.err)
			}
			if err != nil || receipt.State != test.state || receipt.NativeSessionID != state.SessionID {
				t.Fatalf("receipt = %+v, error = %v", receipt, err)
			}
			if receipt.Usage == nil || *receipt.Usage != (domain.Usage{InputTokens: 100, CacheReadTokens: 75, OutputTokens: 6}) {
				t.Fatalf("billing usage changed: %+v", receipt.Usage)
			}
			if !test.wantContext {
				if observation != nil {
					t.Fatalf("unexpected window measurement: %+v", observation)
				}
				return
			}
			if observation == nil || observation.NativeSessionID != state.SessionID || observation.Generation != generation ||
				observation.Model != "openai-codex/fixture" || observation.Basis != domain.ContextWindowEstimated ||
				observation.WindowTokens != 272000 || observation.LatestTokens == nil || *observation.LatestTokens != 357 ||
				observation.PeakTokens != nil || observation.ObservedAt.IsZero() {
				t.Fatalf("wrong Pi context observation: %+v", observation)
			}
		})
	}
}

type piContextReplayResult struct {
	commands []string
	err      error
}

func replayPiContext(ctx context.Context, stdin *os.File, incoming chan<- json.RawMessage, state piState, mode string) (replay piContextReplayResult) {
	send := func(value any) {
		raw, err := json.Marshal(value)
		if err != nil {
			replay.err = err
			return
		}
		select {
		case incoming <- raw:
		case <-ctx.Done():
			replay.err = ctx.Err()
		}
	}
	reader := bufio.NewScanner(stdin)
	priorID := ""
	for reader.Scan() && replay.err == nil {
		var frame struct{ Type, ID string }
		if err := json.Unmarshal(reader.Bytes(), &frame); err != nil || frame.ID == "" {
			replay.err = fmt.Errorf("invalid Pi request %q: %w", reader.Bytes(), err)
			return
		}
		if frame.ID == priorID {
			replay.err = fmt.Errorf("Pi request reused correlation ID %q", frame.ID)
			return
		}
		priorID = frame.ID
		replay.commands = append(replay.commands, frame.Type)
		response := func(id string, success bool, data any) {
			send(map[string]any{"id": id, "type": "response", "command": frame.Type, "success": success, "data": data})
		}
		switch frame.Type {
		case "prompt":
			response(frame.ID, true, map[string]string{"disposition": "started"})
			stop := "stop"
			if mode == "truncated" {
				stop = "length"
			} else if mode == "failed" {
				stop = "error"
			}
			send(map[string]any{"type": "message_end", "message": map[string]any{
				"role": "assistant", "provider": state.Model.Provider, "model": state.Model.ID, "stopReason": stop,
				"content": []map[string]string{{"type": "text", "text": "答复"}},
				"usage":   map[string]int{"input": 25, "cacheRead": 75, "cacheWrite": 0, "output": 6},
			}})
			send(map[string]any{"type": "agent_settled", "aborted": false})
		case "get_session_stats":
			switch mode {
			case "no-response":
			case "rejected":
				response(frame.ID, false, nil)
			case "missing-window":
				response(frame.ID, true, json.RawMessage(`{"sessionId":"native-1","contextUsage":{"tokens":357}}`))
			case "null-tokens":
				response(frame.ID, true, json.RawMessage(`{"sessionId":"native-1","contextUsage":{"tokens":null,"contextWindow":272000}}`))
			case "foreign-session":
				response(frame.ID, true, json.RawMessage(`{"sessionId":"other","contextUsage":{"tokens":100,"contextWindow":100}}`))
			case "late-stats":
				response("earlier-stats", true, json.RawMessage(`{"sessionId":"native-1","contextUsage":{"tokens":100,"contextWindow":100}}`))
				response(frame.ID, true, json.RawMessage(piContextStatsReplay))
			default:
				response(frame.ID, true, json.RawMessage(piContextStatsReplay))
			}
		case "get_state":
			if mode == "changed-model" {
				state.Model.ID = "changed"
			} else if mode == "active-state" {
				state.IsStreaming = true
			}
			response(frame.ID, true, state)
		default:
			replay.err = fmt.Errorf("unexpected Pi command %q", frame.Type)
		}
	}
	if replay.err == nil {
		replay.err = reader.Err()
	}
	return
}
