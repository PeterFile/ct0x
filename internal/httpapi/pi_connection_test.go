package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

const (
	piFixtureVendor = "offline-vendor"
	piFixtureModel  = "family/offline-one"
	piFixtureAuth   = `{"offline-vendor":{"type":"oauth","access":"synthetic-access","refresh":"synthetic-refresh","expires":4102444800000}}`
	piFixtureChoice = `{"provider":"offline-vendor","model":"family/offline-one"}`
)

func TestRESTPiManualConnectionDispatchesWithOriginalAuth(t *testing.T) {
	testRESTPiManualConnection(t, false)
}

func TestRESTRegistryPiManualConnection(t *testing.T) {
	testRESTPiManualConnection(t, true)
}

func testRESTPiManualConnection(t *testing.T, useRegistry bool) {
	t.Helper()
	type modelChoice struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	type piStatus struct {
		domain.ProviderStatus
		PiModel modelChoice `json:"pi_model"`
	}
	ctx := context.Background()
	root, host := t.TempDir(), t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PI_CODING_AGENT_DIR", host)
	t.Setenv("PI_CONNECTION_FIXTURE_SOURCE", host)
	authPath := filepath.Join(host, "auth.json")
	for name, body := range map[string]string{"settings.json": `{}`, "auth.json": piFixtureAuth} {
		if err := os.WriteFile(filepath.Join(host, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var authBefore unix.Stat_t
	if err := unix.Stat(authPath, &authBefore); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "node_modules", "@earendil-works", "pi-coding-agent", "pi")
	if err := os.MkdirAll(filepath.Dir(executable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(executable), "package.json"), []byte(`{"name":"@earendil-works/pi-coding-agent","version":"1.5.2","bin":"pi"}`), 0600); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestPiConnectionFixture$' -- \"$@\"\n", os.Args[0])
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	mcpURL := "http://" + DefaultAddress + domain.MemberMCPPath
	open := func() (*http.Server, domain.Provider, func()) {
		t.Helper()
		data := filepath.Join(root, "data")
		native := provider.New(executable, filepath.Join(root, "missing-codex"), filepath.Join(data, "providers"))
		var adapter interface {
			domain.Provider
			Close() error
		} = native
		if useRegistry {
			registry, err := provider.NewRegistry(native)
			if err != nil {
				t.Fatal(err)
			}
			adapter = registry
		}
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		s, err := platform.New(platform.Config{DataDir: data, MCPURL: mcpURL}, db, adapter)
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		closeServer := sync.OnceFunc(func() {
			if err := errors.Join(s.Close(), adapter.Close(), db.Close()); err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(closeServer)
		if err := s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return serverFor(t, s, DefaultAddress), adapter, closeServer
	}
	server, adapter, closeServer := open()
	call := func(method, path, body, key string, want int, out any) {
		t.Helper()
		headers := http.Header{}
		if key != "" {
			headers.Set("Idempotency-Key", key)
		}
		w := callHTTP(t, server, method, path, body, headers)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertStatus := func(want domain.AccountState) piStatus {
		t.Helper()
		var statuses []piStatus
		call(http.MethodGet, "/api/v1/providers", "", "", 200, &statuses)
		for _, status := range statuses {
			if status.ID != "pi" {
				continue
			}
			if status.Account != want || status.Install != domain.InstallPresent || status.Path != physical ||
				status.Version != "1.5.2" || status.Transport != "rpc" {
				t.Fatalf("Pi status = %+v, want account=%s on the selected installation", status, want)
			}
			t.Logf("GET providers: pi account=%s connectivity=%s evidence=%q", status.Account, status.Connectivity, status.Evidence)
			return status
		}
		t.Fatal("GET providers omitted Pi")
		return piStatus{}
	}
	assertStatus(domain.AccountUnknown)
	blocked := domain.RunRequest{ProviderID: "pi", SessionID: "blocked", CWD: root, Prompt: "unverified", MCPURL: mcpURL, MCPToken: "fixture"}
	if receipt, err := adapter.Run(ctx, blocked, nil); receipt.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) {
		t.Fatalf("unverified MCP run = %+v, %v", receipt, err)
	}
	t.Log("unverified Pi MCP execution refused before starting")

	const connectionPath = "/api/v1/providers/pi/connection"
	wantChoice := modelChoice{Provider: piFixtureVendor, Model: piFixtureModel}
	assertConnected := func() {
		t.Helper()
		status := assertStatus(domain.AccountLoggedIn)
		if status.PiModel != wantChoice || status.CheckedAt.IsZero() || status.Evidence == "" ||
			status.Connectivity != domain.ConnectivityUnchecked || status.ConnectivityEvidence != nil {
			t.Fatalf("Pi connection status = %+v, want probed model %+v with unchecked connectivity", status, wantChoice)
		}
	}
	var saved modelChoice
	call(http.MethodPost, connectionPath, piFixtureChoice, "connect", 200, &saved)
	if saved != wantChoice {
		t.Fatalf("connection response = %+v, want %+v", saved, wantChoice)
	}
	assertConnected()
	var authAfter unix.Stat_t
	if err := unix.Stat(authPath, &authAfter); err != nil || authAfter.Ino != authBefore.Ino || authAfter.Dev != authBefore.Dev ||
		authAfter.Mtim != authBefore.Mtim || authAfter.Ctim != authBefore.Ctim || authAfter.Nlink != authBefore.Nlink {
		t.Fatalf("original auth was replaced, modified or linked: %v", err)
	}
	if data, err := os.ReadFile(authPath); err != nil || string(data) != piFixtureAuth {
		t.Fatal("original auth contents changed")
	}
	if _, err := os.Stat(authPath + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("connection left an auth lock: %v", err)
	}
	if w := callHTTP(t, server, http.MethodPost, connectionPath, piFixtureChoice, http.Header{
		"Origin": {"http://unrelated.invalid"}, "Idempotency-Key": {"foreign"},
	}); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin connection returned %d: %s", w.Code, w.Body)
	}
	call(http.MethodPost, connectionPath, piFixtureChoice, "", 400, nil)
	call(http.MethodPost, connectionPath, `{"provider":"offline-vendor","model":"--help"}`, "invalid", 400, nil)
	call(http.MethodPost, connectionPath, `{"provider":"offline-vendor","model":"offline-one"}`, "connect", 409, nil)
	for _, tc := range []struct {
		key, choice string
		account     domain.AccountState
	}{
		{"alias", `{"provider":"offline-vendor","model":"offline-one"}`, domain.AccountUnknown},
		{"wrong-auth-vendor", `{"provider":"offline-other","model":"family/offline-one"}`, domain.AccountUnknown},
		{"missing-auth", `{"provider":"offline-unauthenticated","model":"family/offline-one"}`, domain.AccountLoggedOut},
	} {
		call(http.MethodPost, connectionPath, tc.choice, tc.key, 200, nil)
		t.Logf("connection %s", tc.key)
		assertStatus(tc.account)
		if receipt, err := adapter.Run(ctx, blocked, nil); receipt.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) {
			t.Fatalf("unverified %s allowed execution: %+v, %v", tc.key, receipt, err)
		}
	}
	call(http.MethodPost, connectionPath, piFixtureChoice, "connect-again", 200, nil)
	call(http.MethodPost, "/api/v1/providers/pi/selection", fmt.Sprintf(`{"path":%q,"version":"1.5.2"}`, physical), "pin-pi", 200, nil)
	call(http.MethodPost, "/api/v1/providers/reprobe", "", "", 200, nil)
	assertConnected()
	closeServer()
	server, adapter, closeServer = open()
	assertConnected()
	blocked.Model = "offline-other/another-model"
	if receipt, err := adapter.Run(ctx, blocked, nil); receipt.State != domain.RunNotStarted || receipt.AcceptedAt != nil || !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("different runtime vendor was allowed to prompt: %+v, %v", receipt, err)
	}

	var project domain.Project
	call(http.MethodPost, "/api/v1/projects", `{"name":"离线项目"}`, "project", 201, &project)
	projectURL := "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	call(http.MethodPost, projectURL+"/channels", `{"name":"离线群"}`, "channel", 201, &channel)
	channelURL := projectURL + "/channels/" + string(channel.ID)
	var member domain.Member
	call(http.MethodPost, channelURL+"/members", `{"name":"Pi 成员","role":"讨论","provider_id":"pi"}`, "member", 201, &member)
	var sent domain.MessageResult
	call(http.MethodPost, channelURL+"/messages", fmt.Sprintf(`{"content":"只讨论离线验证","recipient_member_ids":[%q]}`, member.ID), "message", 201, &sent)
	if len(sent.Deliveries) != 1 {
		t.Fatalf("message delivery = %+v", sent.Deliveries)
	}
	deadline := time.Now().Add(8 * time.Second)
awaitRun:
	for {
		var runs domain.Page[domain.AgentRun]
		call(http.MethodGet, "/api/v1/me/agent-runs", "", "", 200, &runs)
		if len(runs.Items) == 1 {
			run := runs.Items[0]
			switch run.State {
			case domain.RunStarting, domain.RunRunning:
			case domain.RunSucceeded:
				if run.DeliveryID != sent.Deliveries[0].ID || run.AcceptedAt == nil || run.Receipt == nil || run.Receipt.Provider == nil ||
					run.Receipt.Provider.Selection.Path != physical || run.Receipt.Text != "离线执行完成" {
					t.Fatalf("unexpected execution receipt: %+v", run)
				}
				t.Logf("scheduled Pi turn %s accepted its delivery and returned a model receipt", run.State)
				break awaitRun
			default:
				t.Fatalf("scheduled Pi execution ended in %s: %s", run.State, run.Reason)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("Pi delivery did not complete: %+v", runs.Items)
		}
		time.Sleep(20 * time.Millisecond)
	}
	status := assertStatus(domain.AccountLoggedIn)
	if status.PiModel != wantChoice || status.Connectivity != domain.ConnectivityAvailable ||
		status.ConnectivityEvidence == nil || status.ConnectivityEvidence.Outcome != domain.ModelResponse {
		t.Fatalf("first scheduled run did not record connectivity evidence: %+v", status)
	}
	closeServer()
	server, _, _ = open()
	if restored := assertStatus(domain.AccountLoggedIn); restored.PiModel != wantChoice || restored.Connectivity != status.Connectivity ||
		restored.ConnectivityEvidence == nil || *restored.ConnectivityEvidence != *status.ConnectivityEvidence {
		t.Fatalf("reload lost model selection or connectivity evidence: %+v", restored)
	}
	call(http.MethodPost, connectionPath, `{}`, "clear", 200, nil)
	call(http.MethodPost, connectionPath, piFixtureChoice, "connect", 200, &saved)
	if status := assertStatus(domain.AccountUnknown); status.PiModel != (modelChoice{}) || status.Connectivity != domain.ConnectivityUnchecked ||
		status.ConnectivityEvidence != nil || saved != wantChoice {
		t.Fatalf("replay restored the old model or evidence: %+v", status)
	}
}

func TestPiConnectionFixture(t *testing.T) {
	sep := slices.Index(os.Args, "--")
	if sep < 0 {
		return
	}
	args := os.Args[sep+1:]
	arg := func(key string) string {
		if i := slices.Index(args, key); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	emit := func(frame any) {
		if err := json.NewEncoder(os.Stdout).Encode(frame); err != nil {
			os.Exit(10)
		}
	}
	original := os.Getenv("PI_CONNECTION_FIXTURE_SOURCE")
	home := os.Getenv("PI_CODING_AGENT_DIR")
	vendor, model := arg("--provider"), arg("--model")
	if args[0] == "auth" {
		if !slices.Equal(args, []string{"auth", "check", "--provider", vendor, "--model", piFixtureModel, "--json", "--no-refresh"}) ||
			home != original || os.Getenv("PI_OFFLINE") != "1" {
			os.Exit(11)
		}
		data, err := os.ReadFile(filepath.Join(home, "auth.json"))
		if err != nil || string(data) != piFixtureAuth {
			os.Exit(12)
		}
		if vendor == "offline-unauthenticated" {
			emit(map[string]string{"status": "not_ready", "provider": vendor, "reason": "credentials_not_configured"})
			os.Exit(1)
		}
		emit(map[string]string{"status": "ready", "provider": piFixtureVendor, "authType": "oauth"})
		os.Exit(0)
	}
	if model == "offline-one" {
		model = piFixtureModel
	}
	if vendor == "" && model == "offline-other/another-model" {
		vendor, model = "offline-other", "another-model"
	} else if vendor == "" || model == "" {
		vendor, model = "unknown", "unknown"
	}
	sessionDir := arg("--session-dir")
	sessionFile := ""
	if sessionDir != "" {
		sessionFile = filepath.Join(sessionDir, "fixture.jsonl")
	} else if _, err := os.Lstat(filepath.Join(home, "auth.json")); home == original || !os.IsNotExist(err) {
		os.Exit(16)
	}
	in := json.NewDecoder(os.Stdin)
	for {
		var frame struct{ ID, Type, Message string }
		if in.Decode(&frame) != nil {
			os.Exit(0)
		}
		var data any
		switch frame.Type {
		case "get_state":
			data = map[string]any{"sessionId": "fixture-native", "sessionFile": sessionFile,
				"model": map[string]string{"provider": vendor, "id": model}}
		case "get_entries":
			data = map[string]any{"entries": []any{}}
		case "prompt":
			binding, err := os.ReadFile(os.Getenv("AW_MEMBER_MCP_BINDING_FILE"))
			if vendor != piFixtureVendor || model != piFixtureModel || sessionFile == "" || !strings.Contains(frame.Message, "只讨论离线验证") ||
				os.Getenv("AW_MEMBER_MCP_URL") != "http://"+DefaultAddress+domain.MemberMCPPath || err != nil || len(binding) == 0 {
				os.Exit(13)
			}
			if err := os.WriteFile(sessionFile, []byte("{\"type\":\"session\",\"id\":\"fixture-native\"}\n"), 0600); err != nil {
				os.Exit(14)
			}
			data = map[string]string{"disposition": "started"}
		default:
			os.Exit(15)
		}
		emit(map[string]any{"id": frame.ID, "type": "response", "command": frame.Type, "success": true, "data": data})
		if frame.Type == "prompt" {
			emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "stop",
				"content": []any{map[string]string{"type": "text", "text": "离线执行完成"}}}})
			emit(map[string]any{"type": "agent_settled", "aborted": false})
		}
	}
}
