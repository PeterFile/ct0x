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
	"agentworkspace/internal/proc"
)

const claudeQuestionBody = `{"questions":[{"header":"格式","question":"选择格式？","multiSelect":true,"options":[{"label":"CSV","description":"便于排序"},{"label":"JSON","description":"保留嵌套字段"}]},{"header":"编码","question":"选择编码？","multiSelect":false,"options":[{"label":"UTF-8 (Recommended)","description":"支持中文"},{"label":"ASCII","description":"仅英文"}]}]}`

func TestClaudeQuestionInstalledInSandbox(t *testing.T) {
	if !offlineSandboxAvailable() || proc.FindTool("claude") == "" {
		t.Skip("需要已安装的 Claude Code 和本机沙箱")
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/messages/count_tokens":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"input_tokens":32}`)
			return
		case "/v1/messages":
		default:
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model    string
			Tools    []struct{ Name string }
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "bad request", 400)
			return
		}
		n := calls.Add(1)
		if n > 3 {
			http.Error(w, "too many calls", 400)
			return
		}
		offered := false
		for _, tool := range req.Tools {
			offered = offered || tool.Name == "AskUserQuestion"
		}
		if !offered {
			t.Error("未向受权会话提供原生提问")
		}
		if n > 1 {
			var results []struct {
				ID      string `json:"tool_use_id"`
				Content string
				IsError bool `json:"is_error"`
			}
			if json.Unmarshal(req.Messages[len(req.Messages)-1].Content, &results) != nil || len(results) != 1 || results[0].ID != fmt.Sprintf("toolu_%d", n-1) || results[0].IsError {
				t.Errorf("推理 %d 未收到对应工具答复", n)
			} else {
				want := []string{"CSV, JSON", "需要表头", "UTF-8 (Recommended)"}
				if n == 3 {
					want = []string{"请保留两种格式，采用默认编码。"}
				}
				for _, text := range want {
					if strings.Count(results[0].Content, text) != 1 {
						t.Errorf("推理 %d 的答复丢失或重复", n)
					}
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(kind string, props map[string]any) {
			props["type"] = kind
			raw, _ := json.Marshal(props)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
		}
		write("message_start", map[string]any{"message": map[string]any{
			"id": fmt.Sprintf("msg_local_%d", n), "type": "message", "role": "assistant", "model": req.Model, "content": []any{},
			"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 35, "output_tokens": 1, "cache_read_input_tokens": 5, "cache_creation_input_tokens": 0},
		}})
		stop := "tool_use"
		block := map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", n), "name": "AskUserQuestion", "input": map[string]any{}}
		delta := map[string]string{"type": "input_json_delta", "partial_json": claudeQuestionBody}
		if n == 3 {
			block = map[string]any{"type": "text", "text": ""}
			delta = map[string]string{"type": "text_delta", "text": "格式已确定"}
			stop = "end_turn"
		}
		write("content_block_start", map[string]any{"index": 0, "content_block": block})
		write("content_block_delta", map[string]any{"index": 0, "delta": delta})
		write("content_block_stop", map[string]any{"index": 0})
		write("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 7}})
		write("message_stop", map[string]any{})
	}))
	defer server.Close()
	home, config := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	for _, key := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	settings := fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q,"ANTHROPIC_AUTH_TOKEN":"local-synthetic-question"}}`, server.URL)
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	p := New("", "", t.TempDir())
	defer p.Close()
	var accepted string
	var opened, closed, claimed int
	var states []domain.NativeReplyState
	req := domain.RunRequest{ProviderID: "claude", SessionID: "chat", ClaimToken: "local-question-binding", CWD: t.TempDir(), Prompt: "请确认格式和编码"}
	req.OpenQuestion = func(ctx context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
		opened++
		if accepted == "" || q.NativeSessionID != accepted || len(q.Items) != 2 || q.Items[0].Kind != domain.QuestionMultiple || q.Items[1].Kind != domain.QuestionSingle || q.Items[1].Options[0].RecommendedReason != "支持中文" {
			t.Errorf("原生会话或题组未绑定")
			return domain.NativePrompt{}, domain.Invalid
		}
		ready := make(chan struct{})
		close(ready)
		return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
			claimed++
			if claimed == 2 {
				return domain.NativeAnswer{Text: "请保留两种格式，采用默认编码。"}, nil
			}
			return domain.NativeAnswer{Answers: []domain.QuestionAnswer{
				{QuestionID: q.Items[0].ID, OptionIDs: []domain.ID{q.Items[0].Options[0].ID, q.Items[0].Options[1].ID}, Text: "需要表头"},
				{QuestionID: q.Items[1].ID, OptionIDs: []domain.ID{q.Items[1].Options[0].ID}},
			}}, nil
		}, Record: func(_ context.Context, s domain.NativeReplyState) error { states = append(states, s); return nil }, Close: func() { closed++ }}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	receipt, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
		if e.AcceptedAt != nil {
			accepted = e.NativeSessionID
		}
		return nil
	})
	if err != nil || receipt.State != domain.RunSucceeded || receipt.NativeSessionID != accepted || !strings.Contains(receipt.Text, "格式已确定") ||
		receipt.Provider == nil || receipt.Provider.Trust != domain.ProviderSandbox || calls.Load() != 3 || opened != 2 || claimed != 2 || closed != 2 ||
		!slices.Equal(states, []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed, domain.NativeReceived, domain.NativeResumed}) {
		t.Fatalf("原轮答复结果不符，state=%s err=%v calls=%d opened=%d claimed=%d closed=%d progress=%v", receipt.State, err, calls.Load(), opened, claimed, closed, states)
	}
	t.Logf("同一受控会话：模型请求 %d，提问 %d，认领 %d，关闭 %d，回执 %v", calls.Load(), opened, claimed, closed, states)
}
