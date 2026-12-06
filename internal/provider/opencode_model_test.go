package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
)

func TestOpenCodeLocalModelBroker(t *testing.T) {
	var approved, other atomic.Int32
	unexpected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
	}))
	defer unexpected.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		approved.Add(1)
		if r.URL.RequestURI() != openCodeModelRoute || r.Method != http.MethodPost || r.Header.Get("Authorization") != "" ||
			r.Header.Get("X-Host-Credential") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected upstream request metadata")
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(b), `"redirect"`) {
			http.Redirect(w, r, unexpected.URL, http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: synthetic fragment\n\n")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	model, err := parseOpenCodeLocalModel(upstream.URL, "scoped-model")
	if err != nil {
		t.Fatal(err)
	}
	var delivered atomic.Bool
	broker, transport := model.broker("per-run-fixture", &delivered)
	defer transport.CloseIdleConnections()
	for _, test := range []struct {
		method, path, data, auth string
		want                     int
	}{
		{http.MethodGet, openCodeModelRoute, `{}`, "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/different-model-endpoint", `{}`, "per-run-fixture", http.StatusForbidden},
		{http.MethodPost, openCodeModelRoute + "?key=external", `{}`, "per-run-fixture", http.StatusForbidden},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":true}`, "another-run", http.StatusForbidden},
		{http.MethodPost, openCodeModelRoute, `{"model":"another-model","stream":true}`, "per-run-fixture", http.StatusBadRequest},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","model":"another-model","stream":true}`, "per-run-fixture", http.StatusBadRequest},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":false}`, "per-run-fixture", http.StatusBadRequest},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":true,"redirect":true}`, "per-run-fixture", http.StatusBadGateway},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":true}`, "per-run-fixture", http.StatusOK},
	} {
		req := httptest.NewRequest(test.method, test.path, strings.NewReader(test.data))
		req.Header.Set("Authorization", "Bearer "+test.auth)
		req.Header.Set("X-Host-Credential", "synthetic-host-token")
		req.Header.Set("Cookie", "private=synthetic")
		res := httptest.NewRecorder()
		broker.Handler.ServeHTTP(res, req)
		if res.Code != test.want {
			t.Errorf("%s %s with %s returned %d, want %d", test.method, test.path, test.data, res.Code, test.want)
		}
		if test.want == http.StatusOK && (res.Body.String() != "data: synthetic fragment\n\ndata: [DONE]\n\n" || !delivered.Load()) {
			t.Errorf("stream returned %q delivered=%v", res.Body.String(), delivered.Load())
		}
	}
	if approved.Load() != 2 || other.Load() != 0 {
		t.Fatalf("upstream requests=%d redirect requests=%d", approved.Load(), other.Load())
	}
}

func TestOpenCodeProductionConfig(t *testing.T) {
	dir := t.TempDir()
	entry := map[string]string{
		"id": "opencode-local", "path": filepath.Join(dir, "missing"), "transport": string(TransportACP),
		"version": openCodeVersion, "sha256": strings.Repeat("1", 64),
		"profile": openCodeProfile, "model_endpoint": "http://127.0.0.1:8371", "model_id": "fixture-chat",
	}
	base := New("", "", dir)
	register := func() (*Registry, error) {
		data, err := json.Marshal([]map[string]string{entry})
		if err != nil {
			t.Fatal(err)
		}
		return NewProductionRegistry(base, dir, string(data))
	}
	r, err := register()
	if err != nil || r.selected[entry["id"]].production.openCode.id != "fixture-chat" {
		t.Fatalf("valid OpenCode registration: %v", err)
	}
	for _, invalid := range []struct{ key, value string }{
		{"profile", ""}, {"profile", "generic-account"}, {"version", "2.4.0"}, {"transport", "non-interactive"},
		{"model_id", ""}, {"model_id", "external/model"}, {"model_endpoint", "http://127.0.0.1:8341/"},
		{"model_endpoint", "http://user:token@127.0.0.1:8341"}, {"model_endpoint", "http://localhost:8341"},
		{"model_endpoint", "http://[::1]:8341"}, {"model_endpoint", "http://127.0.0.2:8341"},
		{"model_endpoint", "http://127.0.0.1:0"}, {"model_endpoint", "https://127.0.0.1:8341"},
	} {
		old := entry[invalid.key]
		entry[invalid.key] = invalid.value
		if _, err := register(); err == nil {
			t.Errorf("accepted invalid registration field %s=%q", invalid.key, invalid.value)
		}
		entry[invalid.key] = old
	}
	if r.selected[entry["id"]].production.openCode.allows("another-model") {
		t.Fatal("accepted an unbound model")
	}
}

func TestOpenCodeReconciliationRetainsUnverifiedNamespace(t *testing.T) {
	dir := t.TempDir()
	base := New("", "", dir)
	r, err := NewProductionRegistry(base, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	process := domain.ProcessIdentity{PID: 2, PGID: 2, StartedAt: "synthetic", BootID: "test"}
	if err := writeSandboxProcessMarker(dir, "opencode", sandboxProcessRecord{Process: process}); err != nil {
		t.Fatal(err)
	}
	if got, err := r.inspectSandboxProcess(t.Context(), process, "opencode"); got != domain.ProcessAbsent || err != nil {
		t.Fatalf("restart before model permit = %s, %v", got, err)
	}
	if err := writeSandboxProcessMarker(dir, "opencode", sandboxProcessRecord{Process: process, Worker: &domain.NativeWorkerIdentity{}}); err != nil {
		t.Fatal(err)
	}
	if got, err := r.inspectSandboxProcess(t.Context(), process, "opencode"); got == domain.ProcessAbsent {
		t.Fatalf("restart released an unverified namespace: %s, %v", got, err)
	}
}
