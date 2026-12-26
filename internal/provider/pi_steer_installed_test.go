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

func TestInstalledPiSteerAfterCallerTimeout(t *testing.T) {
	binary := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if binary == "" {
		t.Skip("set AW_TEST_NATIVE_PI_BINARY to an installed standalone Pi")
	}
	home, runtimeDir, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	t.Setenv("HOME", home)
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")
	t.Setenv("no_proxy", "localhost,127.0.0.1")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	var calls atomic.Int32
	waiting := make(chan struct{})
	release := make(chan struct{})
	const prompt = "Collect the results"
	const extra = "Keep the original score"
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"test-model","object":"model"}]}`)
			return
		}
		var request piPromptCacheFixtureRequest
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer synthetic-fixture" ||
			json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != "test-model" {
			t.Error("unexpected request to test model")
			http.Error(w, "unexpected", 400)
			return
		}
		text := string(request.Messages)
		switch calls.Add(1) {
		case 1:
			if !strings.Contains(text, prompt) || strings.Contains(text, extra) {
				t.Error("unexpected first model input")
			}
			close(waiting)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		case 2:
			if !strings.Contains(text, prompt) || strings.Count(text, extra) != 1 {
				t.Error("steer missing or duplicated in the original run")
			}
		default:
			t.Error("unexpected additional model call")
		}
		writePiPromptCacheFixtureReply(w, request.Model)
	}))
	defer model.Close()
	defer cancel()
	for name, data := range map[string]string{
		"settings.json": `{"defaultProvider":"loopback","defaultModel":"test-model","retry":{"enabled":false}}`,
		"auth.json":     `{"loopback":{"type":"api_key","key":"synthetic-fixture"}}`,
		"models.json":   fmt.Sprintf(`{"providers":{"loopback":{"baseUrl":%q,"api":"openai-completions","models":[{"id":"test-model","contextWindow":128000}]}}}`, model.URL+"/v1"),
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	paths := map[string]string{"pi": canonicalPath(binary)}
	driver := testRegistry(t, paths, runtimeDir)
	probe, err := driver.ProbeProvider(ctx, "pi")
	if err != nil || !probe.ObservedCapabilities.AppendInput || probe.Account != domain.AccountLoggedIn {
		t.Fatalf("probe: %s %s %v", probe.Version, probe.Account, err)
	}
	t.Logf("Pi %s with local model", probe.Version)
	req := domain.RunRequest{SessionID: "single-use-pi", ClaimToken: "test-claim", ProviderID: "pi", Prompt: prompt, CWD: cwd, SingleUse: true}
	var result domain.ExecutionReceipt
	done := make(chan error, 1)
	go func() {
		var runErr error
		result, runErr = driver.Run(ctx, req, func(domain.ProviderEvent) error { return nil })
		done <- runErr
	}()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatalf("run ended before model request: state=%s err=%v", result.State, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	target, ok := driver.ActiveSteerTarget(req.SessionID, req.ClaimToken)
	if !ok {
		t.Fatal("running Pi did not expose a steer target")
	}
	in := domain.SteerRequest{SessionID: req.SessionID, MessageID: "input-2", ClaimToken: req.ClaimToken, Target: target, Text: extra}
	short, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if got := driver.Steer(short, in); got.Outcome != domain.SteerUnknown {
		t.Fatalf("unconsumed steer: %+v", got)
	}
	close(release)
	if err := <-done; err != nil || result.State != domain.RunSucceeded || calls.Load() != 2 {
		t.Fatalf("original run: state=%s model requests=%d err=%v", result.State, calls.Load(), err)
	}
	cold := testRegistry(t, paths, runtimeDir)
	if got := cold.ReconcileSteer(ctx, in); got.Outcome != domain.SteerAccepted || got.NativeTurnID != target.NativeTurnID {
		t.Fatalf("no proof after consumption: %+v", got)
	}
}
