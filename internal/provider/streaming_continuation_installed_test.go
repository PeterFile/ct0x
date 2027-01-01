package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestInstalledStreamingContinuation(t *testing.T) {
	for _, id := range []string{"claude", "opencode"} {
		t.Run(id, func(t *testing.T) {
			path := os.Getenv("AW_TEST_DIRECT_" + strings.ToUpper(id) + "_BINARY")
			if path == "" {
				t.Skipf("set AW_TEST_DIRECT_%s_BINARY to an installed executable", strings.ToUpper(id))
			}
			home, data, cwd := t.TempDir(), t.TempDir(), t.TempDir()
			requests := make(chan time.Time, 3)

			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
			t.Setenv("CLAUDE_CODE_TMPDIR", cwd)
			t.Setenv("ANTHROPIC_API_KEY", "")
			t.Setenv("NO_PROXY", "127.0.0.1,localhost")
			t.Setenv("no_proxy", "127.0.0.1,localhost")
			t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(home, "cfg", "opencode"))
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
			t.Setenv("OPENCODE_CONFIG", "")
			t.Setenv("OPENCODE_CONFIG_CONTENT", "")

			for _, leaf := range []string{"data", "state", "cache"} {
				if err := os.Mkdir(filepath.Join(home, leaf), 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
			t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
			t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
			t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
			t.Setenv("OPENCODE_DISABLE_AUTOUPDATE", "1")
			t.Setenv("OPENCODE_DISABLE_MODELS_FETCH", "1")
			t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				at := time.Now()
				if r.URL.Path == "/v1/messages/count_tokens" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"input_tokens":32}`)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" && r.URL.Path != "/v1/chat/completions" {
					http.NotFound(w, r)
					return
				}
				var req struct {
					Model    string
					Tools    []json.RawMessage
					Messages []struct {
						Role    string
						Content json.RawMessage
					}
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) == 0 {
					http.Error(w, "bad", 400)
					return
				}
				var users, replies strings.Builder
				for _, m := range req.Messages {
					switch m.Role {
					case "user":
						users.Write(m.Content)
					case "assistant":
						replies.Write(m.Content)
					}
				}
				var n int32
				if len(req.Tools) > 0 {
					n = calls.Add(1)
					if n > 3 || strings.Count(users.String(), fmt.Sprintf("PROMPT_%d", n)) != 1 || n > 1 && !strings.Contains(replies.String(), fmt.Sprintf("REPLY_%d", n-1)) {
						t.Errorf("missing input or prior reply at turn %d", n)
						http.Error(w, "bad input", http.StatusBadRequest)
						return
					}
					requests <- at
				}
				content := fmt.Sprintf("REPLY_%d", n)
				w.Header().Set("Content-Type", "text/event-stream")
				if id == "claude" {
					write := func(kind string, props map[string]any) {
						props["type"] = kind
						raw, _ := json.Marshal(props)
						fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
					}
					write("message_start", map[string]any{"message": map[string]any{"id": fmt.Sprintf("msg_local_%d", n), "type": "message", "role": "assistant", "model": req.Model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 35 + int(n), "output_tokens": 1, "cache_read_input_tokens": 5, "cache_creation_input_tokens": 0}}})
					write("content_block_start", map[string]any{"index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
					write("content_block_delta", map[string]any{"index": 0, "delta": map[string]string{"type": "text_delta", "text": content}})
					write("content_block_stop", map[string]any{"index": 0})
					write("message_delta", map[string]any{"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 7}})
					write("message_stop", map[string]any{})
				} else {
					for i, c := range []any{map[string]any{"index": 0, "delta": map[string]string{"role": "assistant", "content": content}, "finish_reason": nil}, map[string]any{"index": 0, "delta": map[string]string{}, "finish_reason": "stop"}, nil} {
						chunk := map[string]any{"id": fmt.Sprintf("oc-%d", n), "object": "chat.completion.chunk", "created": 1, "model": req.Model, "choices": []any{c}}
						if i == 2 {
							chunk["choices"] = []any{}
							chunk["usage"] = map[string]any{"prompt_tokens": 35 + int(n), "completion_tokens": 5, "total_tokens": 40 + int(n), "prompt_tokens_details": map[string]int{"cached_tokens": 2}}
						}
						raw, _ := json.Marshal(chunk)
						fmt.Fprintf(w, "data: %s\n\n", raw)
					}
					fmt.Fprint(w, "data: [DONE]\n\n")
				}
			}))
			defer server.Close()
			if id == "claude" {
				t.Setenv("ANTHROPIC_BASE_URL", server.URL)
				t.Setenv("ANTHROPIC_AUTH_TOKEN", "local-synthetic-only")
			} else {
				cfg := filepath.Join(home, "cfg", "opencode")
				if err := os.MkdirAll(cfg, 0700); err != nil {
					t.Fatal(err)
				}
				config := fmt.Sprintf(`{"model":"aw-fixture/fixture-chat","autoupdate":false,"share":"disabled","providers":{"aw-fixture":{"name":"AW synthetic","package":"@opencode/ai/providers/openai-compatible","settings":{"apiKey":"local-synthetic-only","baseURL":%q,"timeout":5000},"models":{"fixture-chat":{"name":"fixture-chat","limit":{"context":16000,"output":2000},"capabilities":{"toolCall":true}}}}}}`, server.URL+"/v1")
				if err := os.WriteFile(filepath.Join(cfg, "opencode.json"), []byte(config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, stop := context.WithTimeout(t.Context(), 50*time.Second)
			defer stop()
			p := testRegistry(t, map[string]string{id: path}, filepath.Join(data, "runtime"))
			status, err := p.ProbeProvider(ctx, id)
			if err != nil || status.Install != domain.InstallPresent || !status.Selection().Bound() || !status.MCPToolRoute {
				t.Fatalf("probe %s: %+v %v", id, status, err)
			}
			t.Logf("version=%s", status.Version)
			req := domain.RunRequest{ProviderID: id, SessionID: "private", CWD: cwd, Trust: domain.TrustedLocal,
				Boundary: &domain.RunBoundary{DataDir: data, ProjectWorkDir: cwd}, ContextGeneration: "test",
				PromptCacheKey: "private", SystemPrompt: "Reply to the current message."}
			for i := 1; i <= 3; i++ {
				req.ClaimToken = fmt.Sprintf("claim-round-%d", i)
				req.Prompt = fmt.Sprintf("PROMPT_%d", i)
				var proc domain.ProcessIdentity
				var bound, accepted, first time.Duration
				want := fmt.Sprintf("REPLY_%d", i)
				start := time.Now()
				out, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						if proc.PID != 0 || e.Selection != status.Selection() {
							return domain.PreconditionFailed
						}
						proc = *e.Process
						bound = time.Since(start)
					}
					if e.AcceptedAt != nil {
						if proc.PID <= 1 || accepted != 0 || e.NativeSessionID == "" || req.NativeSessionID != "" && e.NativeSessionID != req.NativeSessionID {
							return domain.PreconditionFailed
						}
						accepted = time.Since(start)
					}
					if e.Activity != nil && e.Activity.Text != "" && first == 0 {
						if accepted == 0 || !strings.HasPrefix(want, e.Activity.Text) {
							return domain.PreconditionFailed
						}
						first = time.Since(start)
					}
					return nil
				})
				done := time.Since(start)
				usage := domain.Usage{InputTokens: 35 + int64(i), CacheReadTokens: 2, OutputTokens: 5}
				if id == "claude" {
					usage = domain.Usage{InputTokens: 40 + int64(i), CacheReadTokens: 5, OutputTokens: 7}
				}
				if err != nil || out.State != domain.RunSucceeded || out.Process != proc || out.NativeSessionID == "" ||
					req.NativeSessionID != "" && out.NativeSessionID != req.NativeSessionID || out.Text != want || out.AcceptedAt == nil || out.FinishedAt == nil ||
					out.BoundaryEnforcement != domain.BoundaryEnforced || out.Usage == nil || *out.Usage != usage || calls.Load() != int32(i) || first == 0 {
					t.Fatalf("turn %d state=%s reply=%q usage=%+v requests=%d err=%v", i, out.State, out.Text, out.Usage, calls.Load(), err)
				}
				req.NativeSessionID = out.NativeSessionID
				t.Logf("agent=%s turn=%d pid=%d bound=%v accept=%v model=%v first=%v done=%v usage=%+v",
					id, i, proc.PID, bound, accepted, (<-requests).Sub(start), first, done, out.Usage)
			}
		})
	}
}
