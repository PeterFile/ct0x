package provider

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const codexContextFirst = `{"method":"thread/tokenUsage/updated","params":{"threadId":"window-thread","turnId":"window-turn","tokenUsage":{"last":{"totalTokens":8474,"inputTokens":8370,"cachedInputTokens":0,"cacheWriteInputTokens":0,"outputTokens":104,"reasoningOutputTokens":0},"total":{"totalTokens":8474,"inputTokens":8370,"cachedInputTokens":0,"cacheWriteInputTokens":0,"outputTokens":104,"reasoningOutputTokens":0},"modelContextWindow":258400}}}`
const codexContextSecond = `{"method":"thread/tokenUsage/updated","params":{"threadId":"window-thread","turnId":"window-turn","tokenUsage":{"last":{"totalTokens":8619,"inputTokens":8518,"cachedInputTokens":8192,"cacheWriteInputTokens":0,"outputTokens":101,"reasoningOutputTokens":0},"total":{"totalTokens":17093,"inputTokens":16888,"cachedInputTokens":8192,"cacheWriteInputTokens":0,"outputTokens":205,"reasoningOutputTokens":0},"modelContextWindow":258400}}}`

func TestCodexContextWindowFromCurrentTurn(t *testing.T) {
	cases := []struct {
		mode    string
		latest  int64
		peak    int64
		settled bool
	}{
		{"raw", 8619, 8619, true},
		{"latest_below_peak", 7000, 8619, true},
		{"missing_sample", 0, 0, true},
		{"missing_last", 0, 0, true},
		{"compacted", 0, 0, true},
		{"rerouted", 0, 0, true},
		{"different_model", 0, 0, true},
		{"missing_generation", 0, 0, true},
		{"unsettled", 0, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestCodexContextWindowFixture$")
			cmd.Env = []string{"AW_CODEX_CONTEXT_FIXTURE=" + tc.mode, "GORACE=atexit_sleep_ms=0"}
			cmd.Stderr = os.Stderr
			w, err := startWire(t.Context(), cmd, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer w.close()
			request := domain.RunRequest{CWD: t.TempDir(), Prompt: "current turn", Model: "configured-model", ContextGeneration: "engine-generation"}
			if tc.mode == "missing_generation" {
				request.ContextGeneration = ""
			}
			var receipt domain.ExecutionReceipt
			err = runCodex(&codexProtocol{w: w}, request, &receipt, nil, false, false)
			if tc.settled && (err != nil || receipt.State != domain.RunSucceeded) ||
				!tc.settled && (err == nil || receipt.State != domain.RunUnknown) {
				t.Fatalf("receipt=%+v error=%v", receipt, err)
			}
			if receipt.Usage == nil || *receipt.Usage != (domain.Usage{InputTokens: 16888, CacheReadTokens: 8192, OutputTokens: 205}) {
				t.Fatalf("billing usage changed: %+v", receipt.Usage)
			}
			sample := receipt.ContextWindow
			if tc.latest == 0 {
				if sample != nil {
					t.Fatalf("unexpected current window: %+v", sample)
				}
				return
			}
			if sample == nil || sample.NativeSessionID != "window-thread" || sample.Generation != "engine-generation" ||
				sample.Model != "gpt-6-luna" || sample.Basis != domain.ContextWindowSampled || sample.WindowTokens != 258400 ||
				sample.LatestTokens == nil || *sample.LatestTokens != tc.latest || sample.PeakTokens == nil || *sample.PeakTokens != tc.peak ||
				sample.ObservedAt.IsZero() || sample.ObservedAt.After(time.Now()) {
				t.Fatalf("window=%+v, wanted latest=%d peak=%d", sample, tc.latest, tc.peak)
			}
		})
	}
}

func TestCodexContextWindowFixture(t *testing.T) {
	mode := os.Getenv("AW_CODEX_CONTEXT_FIXTURE")
	if mode == "" {
		return
	}
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		var frame codexFrame
		if err := json.Unmarshal(input.Bytes(), &frame); err != nil {
			t.Fatal(err)
		}
		reply := func(value any) { emit(map[string]any{"id": frame.ID, "result": value}) }
		switch frame.Method {
		case "initialize":
			reply(map[string]string{"userAgent": "window-fixture"})
		case "initialized":
		case "thread/start":
			model := "gpt-6-luna"
			if mode == "different_model" {
				model = "other-model"
			}
			reply(map[string]any{"model": model, "thread": map[string]any{"id": "window-thread",
				"model": "gpt-6-luna", "ephemeral": false, "status": map[string]string{"type": "idle"}}})
		case "turn/start":
			emit(json.RawMessage(codexContextFirst))
			reply(map[string]any{"turn": map[string]string{"id": "window-turn", "status": "inProgress"}})
			emit(json.RawMessage(codexContextSecond))
			emit(json.RawMessage(strings.ReplaceAll(strings.ReplaceAll(codexContextSecond, "window-thread", "foreign-thread"), "8619", "408000")))
			emit(json.RawMessage(strings.ReplaceAll(strings.ReplaceAll(codexContextSecond, "window-turn", "old-turn"), "8619", "407000")))
			switch mode {
			case "latest_below_peak":
				emit(json.RawMessage(strings.Replace(codexContextSecond,
					`"totalTokens":8619,"inputTokens":8518,"cachedInputTokens":8192,"cacheWriteInputTokens":0,"outputTokens":101`,
					`"totalTokens":7000,"inputTokens":6900,"cachedInputTokens":4096,"cacheWriteInputTokens":0,"outputTokens":100`, 1)))
			case "missing_sample":
				emit(json.RawMessage(strings.ReplaceAll(codexContextSecond, `"modelContextWindow":258400`, `"modelContextWindow":null`)))
			case "missing_last":
				emit(json.RawMessage(strings.Replace(codexContextSecond, `"totalTokens":8619,`, "", 1)))
			case "compacted":
				emit(json.RawMessage(`{"method":"item/completed","params":{"threadId":"window-thread","turnId":"window-turn","item":{"type":"contextCompaction"}}}`))
			case "rerouted":
				emit(json.RawMessage(`{"method":"model/rerouted","params":{"threadId":"window-thread","turnId":"window-turn","fromModel":"gpt-6-luna","toModel":"other-model"}}`))
			case "unsettled":
				return
			}
			emit(json.RawMessage(`{"method":"turn/completed","params":{"threadId":"window-thread","turn":{"id":"window-turn","status":"completed","items":[{"type":"agentMessage","id":"answer","text":"答复"}]}}}`))
			return
		default:
			t.Fatalf("unexpected command %q", frame.Method)
		}
	}
	if err := input.Err(); err != nil {
		t.Fatal(err)
	}
}
