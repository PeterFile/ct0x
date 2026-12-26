package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiUsageLedger(t *testing.T) {
	var state piState
	if err := json.Unmarshal([]byte(`{"sessionId":"native-1","model":{"provider":"test","id":"m","api":"openai-codex-responses","baseUrl":"https://chatgpt.com/backend-api","cost":{"input":1,"output":3,"cacheRead":0.1,"cacheWrite":2,"tiers":[{"inputTokensAbove":100,"input":2,"output":6,"cacheRead":0.2,"cacheWrite":4}]}}}`), &state); err != nil {
		t.Fatal(err)
	}
	state.SessionFile = filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(state.SessionFile, []byte("{\"type\":\"session\",\"id\":\"native-1\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stdin, input, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	defer input.Close()
	w := &wire{ctx: t.Context(), input: input, incoming: make(chan json.RawMessage, 12)}
	w.incoming <- json.RawMessage(`{"id":"prompt","type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}`)
	first := `{"type":"message_end","message":{"role":"assistant","provider":"test","model":"m","stopReason":"toolUse","timestamp":1,"responseId":"private-id","content":[],"usage":{"input":15,"output":8,"reasoning":3,"cacheRead":80,"cacheWrite":10,"totalTokens":113}}}`
	w.incoming <- json.RawMessage(first)
	w.incoming <- json.RawMessage(first)
	w.incoming <- json.RawMessage(strings.Replace(first, "private-id", "private-id-2", 1))
	w.incoming <- json.RawMessage(`{"type":"message_end","message":{"role":"assistant","provider":"test","model":"m","stopReason":"stop","content":[{"type":"text","text":"完成"}],"usage":{"input":2,"output":3,"cacheRead":0,"cacheWrite":0,"cost":{"total":0.125}}}}`)
	w.incoming <- json.RawMessage(`{"type":"agent_settled","aborted":false}`)
	close(w.incoming)
	var receipt domain.ExecutionReceipt
	if err := runPi(w, domain.RunRequest{Prompt: "用量"}, state, &receipt, nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if receipt.State != domain.RunSucceeded || len(receipt.UsageCalls) != 3 || receipt.Usage == nil ||
		*receipt.Usage != (domain.Usage{InputTokens: 212, CacheReadTokens: 160, OutputTokens: 19}) ||
		receipt.FirstCallUsage == nil || receipt.FirstCallUsage.InputTokens != 105 {
		t.Fatalf("usage = %+v", receipt)
	}
	for _, call := range receipt.UsageCalls[:2] {
		if call.Model != "m" || call.Time.IsZero() || call.Input != 15 || call.Output != 8 || call.CacheRead != 80 || call.CacheWrite != 10 ||
			call.CostBasis != domain.UsageEstimated || call.CostUSD == nil || *call.CostUSD != 134.0/1e6 {
			t.Fatalf("tiered cost or cache split = %+v", call)
		}
	}
	if call := receipt.UsageCalls[2]; call.CostUSD == nil || *call.CostUSD != 0.125 || call.CostBasis != domain.UsageEstimated {
		t.Fatalf("CLI estimate = %+v", call)
	}
	if data, err := json.Marshal(receipt); err != nil || strings.Contains(string(data), "private-id") {
		t.Fatalf("native identity escaped into usage: %v", err)
	}
}
