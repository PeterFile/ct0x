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

func TestInstalledCodexContinuation(t *testing.T) {
	testInstalledCodexContinuation(t, false)
}

func TestInstalledCodexColdContinuation(t *testing.T) {
	testInstalledCodexContinuation(t, true)
}

func testInstalledCodexContinuation(t *testing.T, singleUse bool) {
	path := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if path == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to an installed Codex binary")
	}
	home, work, data := canonicalPath(t.TempDir()), canonicalPath(t.TempDir()), canonicalPath(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	t.Setenv("AW_TEST_LOCAL_KEY", "synthetic")
	var calls atomic.Int32
	type modelRequest struct {
		at       time.Time
		Input    json.RawMessage
		CacheKey string `json:"prompt_cache_key"`
	}
	requests := make(chan modelRequest, 3)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := modelRequest{at: time.Now()}
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer synthetic" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("unexpected model request")
			http.Error(w, "invalid request", 400)
			return
		}
		n := calls.Add(1)
		if n > 3 || strings.Count(string(body.Input), fmt.Sprintf("probe-input-%d", n)) != 1 ||
			n > 1 && !strings.Contains(string(body.Input), fmt.Sprintf("probe-answer-%d", n-1)) {
			t.Errorf("unexpected input or missing history in request %d", n)
			http.Error(w, "wrong turn", 400)
			return
		}
		requests <- body
		id := fmt.Sprintf("response-%d", n)
		item := map[string]any{"type": "message", "id": fmt.Sprintf("msg_%d", n), "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": fmt.Sprintf("probe-answer-%d", n)}}}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]string{"id": id}},
			{"type": "response.output_item.done", "item": item},
			{"type": "response.completed", "response": map[string]any{"id": id, "usage": map[string]int{"input_tokens": 21, "output_tokens": 12, "total_tokens": 33}}},
		} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer model.Close()
	cfg := fmt.Sprintf(`model_provider="fixture"
model="gpt-5.5"
[features]
plugins=false
[model_providers.fixture]
name="fixture"
base_url="%s/v1"
wire_api="responses"
env_key="AW_TEST_LOCAL_KEY"
`, model.URL)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	p := testRegistry(t, map[string]string{"codex": path}, filepath.Join(data, "runtime"))
	status, err := p.ProbeProvider(ctx, "codex")
	if err != nil || status.Install != domain.InstallPresent || !status.Selection().Bound() || !status.ObservedCapabilities.Resume {
		t.Fatalf("Codex probe failed: %s, %v", status.Evidence, err)
	}
	t.Log(status.Version)
	req := domain.RunRequest{ProviderID: "codex", SessionID: "chat", CWD: work, Trust: domain.TrustedLocal,
		SingleUse:    singleUse,
		SystemPrompt: "Reply only to the current private message.",
		Boundary:     &domain.RunBoundary{DataDir: data, ProjectWorkDir: work, ProtectedHomes: []string{home}}}
	var cacheKey string
	saveSkill := func(name string) {
		t.Helper()
		dir := filepath.Join(work, ".agents", "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: Check exports\n---\nCheck field names.\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if singleUse {
		saveSkill("original-skill")
	}
	for n := 1; n <= 3; n++ {
		if singleUse && n == 3 {
			saveSkill("probe-skill")
		}
		req.ClaimToken = fmt.Sprintf("fixture-claim-%d", n)
		req.Prompt = fmt.Sprintf("probe-input-%d", n)
		want := fmt.Sprintf("probe-answer-%d", n)
		var process domain.ProcessIdentity
		var launch, accepted, first time.Duration
		start := time.Now()
		result, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
			if e.Process != nil {
				if process.PID != 0 || e.Selection != status.Selection() {
					return domain.PreconditionFailed
				}
				process, launch = *e.Process, time.Since(start)
			}
			if e.AcceptedAt != nil {
				if process.PID <= 1 || accepted != 0 || e.NativeSessionID == "" || req.NativeSessionID != "" && e.NativeSessionID != req.NativeSessionID {
					return domain.PreconditionFailed
				}
				accepted = time.Since(start)
			}
			if a := e.Activity; a != nil && a.Text != "" && first == 0 {
				if accepted == 0 || !strings.HasPrefix(want, a.Text) {
					return domain.PreconditionFailed
				}
				first = time.Since(start)
			}
			return nil
		})
		total := time.Since(start)
		if err != nil || result.State != domain.RunSucceeded || result.Text != want || first == 0 || result.Process != process ||
			result.NativeSessionID == "" || req.NativeSessionID != "" && req.NativeSessionID != result.NativeSessionID ||
			result.AcceptedAt == nil || result.FinishedAt == nil || result.Provider == nil || result.Provider.Selection != status.Selection() ||
			result.BoundaryEnforcement != domain.BoundaryEnforced || int(calls.Load()) != n {
			t.Fatalf("turn %d: result=%+v, calls=%d, error=%v", n, result, calls.Load(), err)
		}
		req.NativeSessionID = result.NativeSessionID
		request := <-requests
		if singleUse {
			if n == 1 {
				cacheKey = request.CacheKey
			}
			if cacheKey == "" || request.CacheKey != cacheKey {
				t.Errorf("turn %d: missing or changed prompt_cache_key", n)
			}
			input := string(request.Input)
			original, paths := strings.Count(input, "original-skill/SKILL.md"), strings.Count(input, "probe-skill/SKILL.md")
			if n < 3 && (original != 1 || paths != 0) || n == 3 && paths != 1 {
				t.Errorf("turn %d: original paths=%d new skill paths=%d", n, original, paths)
			}
		}
		t.Logf("turn=%d pid=%d launch=%v accept=%v model=%v first=%v done=%v", n, process.PID, launch, accepted, request.at.Sub(start), first, total)
	}
}
