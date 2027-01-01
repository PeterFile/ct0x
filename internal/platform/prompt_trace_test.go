package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPromptTrace(t *testing.T) {
	var out bytes.Buffer
	prior := promptTraceLog
	promptTraceLog = slog.New(slog.NewJSONHandler(&out, nil))
	t.Cleanup(func() { promptTraceLog = prior })
	req := domain.RunRequest{
		ProviderID: "pi", Model: "private-model", SessionID: "private-session", NativeSessionID: "private-native",
		PromptCacheKey: "private-key", ClaimToken: "private-claim", SystemPrompt: "private-system", CWD: "/private-dir",
		Prompt: `{"role":"private-role","messages":[{"text":"private-value"}],"private-field":true,"collaboration_budget":{"available":1}}`,
	}
	receipt := domain.ExecutionReceipt{
		State: domain.RunSucceeded, NativeSessionID: req.NativeSessionID, Text: "private-output",
		FirstCallUsage: &domain.Usage{InputTokens: 100, CacheReadTokens: 15},
		Usage:          &domain.Usage{InputTokens: 200, CacheReadTokens: 80, OutputTokens: 9},
		Accounting:     &domain.InferenceAccounting{CacheWriteTokens: new(int64(5)), ResponseIDs: []string{"private-response"}},
		Provider:       &domain.ProviderRunEvidence{PromptCacheKeyApplied: new(false)},
	}
	run := func(enabled string, body bool) map[string]any {
		t.Helper()
		t.Setenv("AW_PROMPT_TRACE", enabled)
		out.Reset()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		events := turnEvents{sessionReason: sessionResumed}
		failure := errors.New("private-error")
		r, err := events.execute(ctx, cancel, func(_ context.Context, in domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			if in.Prompt != req.Prompt || in.NativeSessionID != req.NativeSessionID {
				t.Fatal("诊断改变了输入")
			}
			for _, activity := range []domain.ProviderActivity{{Phase: domain.LiveThinking, Text: "private-thought"}, {Tool: &domain.ProviderToolActivity{}, Text: "private-tool"}} {
				if err := emit(domain.ProviderEvent{Activity: &activity}); err != nil {
					t.Fatal(err)
				}
			}
			if body {
				if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "private-answer"}}); err != nil {
					t.Fatal(err)
				}
			}
			return receipt, failure
		}, req, func(domain.ProviderEvent) error { return nil })
		if r.Text != receipt.Text || err != failure {
			t.Fatal("诊断改变了回执")
		}
		if enabled != "1" {
			if out.Len() != 0 {
				t.Fatal("未开启诊断时写入了日志")
			}
			return nil
		}
		var row map[string]any
		if strings.Contains(out.String(), "private") || json.Unmarshal(out.Bytes(), &row) != nil || row["msg"] != "prompt_trace" {
			t.Fatal("日志包含明文或格式错误")
		}
		return row
	}
	run("", true)
	run("true", true)
	first := run("1", true)
	if first["provider_hash"] == "" || first["provider_hash"] == "pi" || first["driver_state"] != string(domain.RunSucceeded) || first["session_reason"] != "resumed" || first["resumed"] != true || first["native_in"] != first["native_out"] ||
		first["first_text_us"] == nil || first["elapsed_us"].(float64) < first["first_text_us"].(float64) || first["key_applied"] != false ||
		first["first_usage"].(map[string]any)["cache_read_tokens"] != float64(15) || first["usage"].(map[string]any)["cache_read_tokens"] != float64(80) ||
		first["cache_write_tokens"] != float64(5) {
		t.Fatalf("首轮诊断不符 %v", first)
	}
	req.Prompt = strings.Replace(req.Prompt, "private-value", "private-other", 1)
	receipt.Provider.PromptCacheKeyApplied = new(true)
	second := run("1", false)
	for _, field := range []string{"provider_hash", "session", "native_in", "cache_key", "system_hash"} {
		if first[field] == nil || first[field] == "" || first[field] != second[field] {
			t.Errorf("未变的 %s 无法比较", field)
		}
	}
	segments := first["segments"].([]any)
	next := second["segments"].([]any)
	for i, name := range []string{"role", "messages", "other", "collaboration_budget"} {
		a, b := segments[i].(map[string]any), next[i].(map[string]any)
		if a["field"] != name || a["hash"] == nil || (a["hash"] != b["hash"]) != (i == 1) {
			t.Errorf("分段 %d 有误 %v", i, a)
		}
	}
	if second["first_text_us"] != nil || second["key_applied"] != true || first["prompt_hash"] == second["prompt_hash"] ||
		segments[1].(map[string]any)["start"] != float64(strings.Index(req.Prompt, `"messages"`)) {
		t.Fatalf("续轮诊断不符 %v", second)
	}
	req.SessionID, req.NativeSessionID, req.PromptCacheKey = "private-other-session", "", "private-other-key"
	req.Prompt = "private-instruction\n" + `{"question":"private-question"}`
	other := run("1", false)
	fields := other["segments"].([]any)
	if first["session"] == other["session"] || first["cache_key"] == other["cache_key"] || first["system_hash"] != other["system_hash"] ||
		other["resumed"] != false || len(fields) != 2 || fields[0].(map[string]any)["field"] != "instruction" ||
		fields[1].(map[string]any)["start"] != float64(strings.Index(req.Prompt, `"question"`)) {
		t.Fatalf("跨会话比较或委派上下文分段有误 %v", other)
	}
	req.ProviderID, req.Prompt = "private-driver", "private-invalid-json"
	receipt = domain.ExecutionReceipt{State: "private-state", Reason: "private-reason"}
	unknown := run("1", false)
	if first["provider_hash"] == unknown["provider_hash"] || unknown["driver_state"] != string(domain.RunUnknown) {
		t.Fatal("未隔离驱动标识或未识别未知状态")
	}
	for _, key := range []string{"key_applied", "usage", "first_usage", "cache_write_tokens", "first_text_us", "segments"} {
		if v, ok := unknown[key]; !ok || v != nil {
			t.Errorf("未知的 %s 应为 null，得到 %v", key, v)
		}
	}
}
