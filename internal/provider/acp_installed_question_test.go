package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestACPOpenCodeQuestionInstalled(t *testing.T) {
	binary := os.Getenv("AW_TEST_OPENCODE_ACP_BINARY")
	if binary == "" {
		t.Skip("设置 AW_TEST_OPENCODE_ACP_BINARY 核对实际 OpenCode ACP")
	}
	var responses atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Tools    []struct{ Function struct{ Name string } }
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "question-fixture" {
			t.Error("模型请求未命中合成模型")
			http.Error(w, "bad request", 400)
			return
		}
		offered, answered := false, false
		for _, tool := range req.Tools {
			offered = offered || tool.Function.Name == "question"
		}
		for _, m := range req.Messages {
			if m.Role != "tool" {
				continue
			}
			got := string(m.Content)
			answered = strings.Contains(got, "CSV") && strings.Contains(got, "首行表头") && strings.Contains(got, "华北") && strings.Contains(got, "华南") && strings.Contains(got, "排除北京")
			if !answered {
				t.Error("模型没有收到用户选择和补充")
			}
		}
		reason := "stop"
		delta := map[string]any{"role": "assistant", "content": "已收到"}
		if offered && responses.Add(1) == 1 {
			reason = "tool_calls"
			args := `{"questions":[{"header":"格式","question":"选择文件格式","options":[{"label":"CSV","description":"便于查看"},{"label":"ZIP","description":"压缩归档"}]},{"header":"范围","question":"选择区域","multiple":true,"options":[{"label":"华北","description":"北方"},{"label":"华南","description":"南方"}]}]}`
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "call_select", "type": "function", "index": 0, "function": map[string]string{"name": "question", "arguments": args}}}}
		} else if offered && !answered {
			t.Error("同一轮后续模型请求缺少答复")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i, body := range []map[string]any{delta, {}} {
			var finish any
			if i == 1 {
				finish = reason
			}
			chunk := map[string]any{"id": "oc-question", "object": "chat.completion.chunk", "created": 1, "model": req.Model, "choices": []any{map[string]any{"index": 0, "delta": body, "finish_reason": finish}}}
			raw, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	home := t.TempDir()
	cfg := filepath.Join(home, "config", "opencode")
	if err := os.MkdirAll(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{"model":"local/question-fixture","autoupdate":false,"share":"disabled","permission":{"*":"deny","read":"allow","question":"allow"},"providers":{"local":{"package":"@opencode/ai/providers/openai-compatible","name":"隔离模型","settings":{"apiKey":"synthetic","baseURL":%q,"timeout":5000},"models":{"question-fixture":{"name":"问答","limit":{"context":16000,"output":2000},"capabilities":{"toolCall":true}}}}}}`, model.URL+"/v1")
	if err := os.WriteFile(filepath.Join(cfg, "opencode.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + os.Getenv("PATH"), "XDG_CONFIG_HOME=" + home + "/config", "XDG_DATA_HOME=" + home + "/data", "XDG_STATE_HOME=" + home + "/state", "XDG_CACHE_HOME=" + home + "/cache", "NO_PROXY=127.0.0.1,localhost", "OPENCODE_DISABLE_DEFAULT_PLUGINS=true", "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_MODELS_FETCH=true", "DO_NOT_TRACK=1"}
	registry := NewDriverRegistry()
	t.Cleanup(func() { _ = registry.Close() })
	addTestAdapter(t, registry, AdapterDescriptor{ID: "acp-question", Transport: TransportACP, Path: binary, Capabilities: domain.DriverCapabilities{Workspace: true}, Args: []string{"acp"}, Env: env, Timeout: 50 * time.Second})
	req := domain.RunRequest{ProviderID: "acp-question", SessionID: "platform-session", CWD: home, Trust: domain.TrustedLocal, Prompt: "请选择格式和范围", ClaimToken: fixtureClaim}
	var accepted string
	var claimed, closed int
	var evidence []domain.NativeReplyState
	req.OpenQuestion = func(_ context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
		if accepted == "" || accepted != q.NativeSessionID || len(q.Items) != 2 || q.Items[0].Kind != domain.QuestionSingle || q.Items[1].Kind != domain.QuestionMultiple || q.Items[0].Options[0].Impact != "便于查看" {
			return domain.NativePrompt{}, domain.Invalid
		}
		ready := make(chan struct{})
		close(ready)
		return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
			claimed++
			return domain.NativeAnswer{Answers: []domain.QuestionAnswer{
				{QuestionID: q.Items[0].ID, OptionIDs: []domain.ID{q.Items[0].Options[0].ID}, Text: "首行表头"},
				{QuestionID: q.Items[1].ID, OptionIDs: []domain.ID{q.Items[1].Options[0].ID, q.Items[1].Options[1].ID}, Text: "排除北京"},
			}}, nil
		}, Record: func(_ context.Context, s domain.NativeReplyState) error { evidence = append(evidence, s); return nil }, Close: func() { closed++ }}, nil
	}
	receipt, err := registry.Run(t.Context(), req, func(e domain.ProviderEvent) error {
		if e.AcceptedAt != nil {
			accepted = e.NativeSessionID
		}
		return nil
	})
	if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "已收到" || responses.Load() != 2 || claimed != 1 || closed != 1 || !slices.Equal(evidence, []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed}) {
		t.Fatalf("state=%s requests=%d claimed=%d closed=%d evidence=%v err=%v", receipt.State, responses.Load(), claimed, closed, evidence, err)
	}
}
