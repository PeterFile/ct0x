package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestInstalledCodexProjectConfiguration(t *testing.T) {
	path := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if path == "" {
		t.Skip("需要已安装的 Codex")
	}
	home, work := canonicalPath(t.TempDir()), canonicalPath(t.TempDir())
	if err := exec.Command("git", "-C", work, "init", "-q").Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("CODEX_HOME", home)
	t.Setenv("AW_TEST_LOCAL_KEY", "synthetic")
	if err := os.WriteFile(filepath.Join(work, "source.txt"), []byte("本地项目内容"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var sawFile atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer synthetic" {
			http.Error(w, "unexpected endpoint", 400)
			return
		}
		var body struct {
			Input json.RawMessage
			Tools []struct{ Name string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", 400)
			return
		}
		n := calls.Add(1)
		item := map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": "检查完毕"}}}
		if n == 1 {
			offered := false
			for _, tool := range body.Tools {
				offered = offered || tool.Name == "exec_command"
			}
			if !offered {
				t.Error("原生命令工具不可用")
			}
			item = map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "exec_command", "arguments": `{"cmd":"cat source.txt > result.txt && cat result.txt"}`}
		} else {
			sawFile.Store(strings.Contains(string(body.Input), "本地项目内容"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		id := fmt.Sprintf("response-%d", n)
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": id}},
			{"type": "response.output_item.done", "item": item},
			{"type": "response.completed", "response": map[string]any{"id": id, "usage": map[string]int{"input_tokens": 21, "output_tokens": 12, "total_tokens": 33}}},
		} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer server.Close()
	cfg := fmt.Sprintf(`model_provider="fixture"
model="gpt-5.5"
approval_policy="on-request"
sandbox_mode="workspace-write"
[features]
plugins=false
[model_providers.fixture]
name="fixture"
base_url="%s/v1"
wire_api="responses"
env_key="AW_TEST_LOCAL_KEY"
`, server.URL)
	configPath := filepath.Join(home, "config.toml")
	if err := os.WriteFile(configPath, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	p := testRegistry(t, map[string]string{"codex": path}, t.TempDir())
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	r, err := p.Run(ctx, domain.RunRequest{ProviderID: "codex", SessionID: "local", CWD: work, Prompt: "在当前项目核对本地文件", ClaimToken: "fixture"}, func(domain.ProviderEvent) error { return nil })
	if err != nil || r.State != domain.RunSucceeded || r.Text != "检查完毕" || calls.Load() != 2 || !sawFile.Load() {
		t.Fatalf("状态 %s，原因 %s，调用 %d，读到原文 %t，错误 %v", r.State, r.Reason, calls.Load(), sawFile.Load(), err)
	}
	if data, err := os.ReadFile(filepath.Join(work, "result.txt")); err != nil || string(data) != "本地项目内容" {
		t.Fatal("运行器未在工作副本写入预期内容")
	}
	if data, err := os.ReadFile(configPath); err != nil || string(data) != cfg {
		t.Fatal("运行后配置发生变化")
	}
}
