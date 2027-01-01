package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestStreamingContinuation(t *testing.T) {
	requireBoundaryOrSkip(t)
	for _, test := range []struct {
		id, config, program string
	}{
		{"claude", ".claude.json", `#!/bin/sh
read -r init || exit 1
echo '{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{}}}'
n=0
while read -r prompt; do
  case "$prompt" in *stale*) echo '{"type":"result","subtype":"success","session_id":"session","result":"late"}'; exit 0 ;; esac
  n=$((n+1))
  echo '{"type":"system","subtype":"init","session_id":"session"}'
  printf '{"type":"assistant","session_id":"session","message":{"content":[{"type":"text","text":"answer-%d"}]}}\n' "$n"
  echo '{"type":"result","subtype":"success","session_id":"session"}'
done
`},
		{"opencode", "opencode/opencode.json", `#!/bin/sh
read -r init || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"2.5.1"},"agentCapabilities":{"loadSession":true}}}'
read -r session || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"session"}}'
n=0
while read -r prompt; do
  case "$prompt" in *stale*) echo '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'; exit 0 ;; esac
  n=$((n+1))
  printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"answer-%d"}}}}\n' "$n"
  case "$prompt" in *trailing*) /bin/sleep 5 & child=$! ;; esac
  printf '{"jsonrpc":"2.0","id":%d,"result":{"stopReason":"end_turn"}}\n' "$((n+2))"
done
if [ -n "$child" ]; then
  kill "$child"
  wait "$child" 2>/dev/null
  echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"-tail"}}}}'
fi
`},
	} {
		t.Run(test.id, func(t *testing.T) {
			cfg, work, data := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("HOME", cfg)
			t.Setenv("XDG_CONFIG_HOME", cfg)
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(cfg, "config"))
			config := filepath.Join(cfg, test.config)
			if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), test.id)
			if err := os.WriteFile(path, []byte(test.program), 0700); err != nil {
				t.Fatal(err)
			}
			registry := testRegistry(t, map[string]string{test.id: path}, filepath.Join(data, "run"))
			entry, _ := registry.lookup(test.id)
			binding := inspectExecutable(test.id, path)
			if binding == nil {
				t.Fatal("test executable not found")
			}
			binding.selection.Transport, binding.selection.Version, binding.selection.ExecutableIdentity = entry.spec.Transport, "2.5.1", binding.identity("")
			entry.driver.(interface{ rememberExecutable(*executableBinding) }).rememberExecutable(binding)
			ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
			defer stop()
			req := domain.RunRequest{ProviderID: test.id, SessionID: "chat", CWD: work, Boundary: &domain.RunBoundary{DataDir: data, ProjectWorkDir: work}, Trust: domain.TrustedLocal}
			var first domain.ProcessIdentity
			for i, want := range []string{"answer-1", "answer-2", "answer-1", ""} {
				req.ClaimToken, req.Prompt = fmt.Sprintf("authority-%d", i), fmt.Sprintf("prompt-%d", i)
				if i == 2 {
					if err := os.WriteFile(config, []byte("{}"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if i == 3 {
					req.Prompt = "stale"
				}
				var announced domain.ProcessIdentity
				var text string
				r, err := registry.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						if announced.PID != 0 || e.Selection != binding.selection {
							return domain.Invalid
						}
						announced = *e.Process
					}
					if e.Activity != nil {
						text += e.Activity.Text
					}
					return nil
				})
				if i == 3 {
					if !errors.Is(err, protocolError) || r.State != domain.RunUnknown || r.AcceptedAt != nil || text != "" || r.Text != "" {
						t.Fatalf("stale reply accepted: %+v err=%v", r, err)
					}
					break
				}
				if err != nil || r.State != domain.RunSucceeded || r.NativeSessionID != "session" || r.AcceptedAt == nil || r.Process != announced || r.Text != want || text != want {
					t.Fatalf("turn %d: %+v text=%q err=%v", i, r, text, err)
				}
				if i == 0 {
					first = r.Process
				} else if (i == 1) != (first == r.Process) {
					t.Fatalf("turn %d: inconsistent process ownership", i)
				}
				req.NativeSessionID = r.NativeSessionID
			}
			if test.id == "opencode" {
				req.ClaimToken, req.Prompt = "last-claim", "trailing"
				out, err := registry.Run(ctx, req, func(domain.ProviderEvent) error { return nil })
				if err != nil || out.State != domain.RunSucceeded || out.Text != "answer-1-tail" || registry.ParkedSession(req, out) != nil {
					t.Fatalf("fallback did not drain the final frame: %+v %v", out, err)
				}
			}
		})
	}
}
