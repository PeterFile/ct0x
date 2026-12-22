package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func futurePackageFixture(t *testing.T, provider, version string) string {
	t.Helper()
	pkg := "@earendil-works/pi-coding-agent"
	if provider == "codex" {
		pkg = "@openai/codex"
	}
	root := filepath.Join(t.TempDir(), "node_modules", pkg)
	path := filepath.Join(root, "bin", provider)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"name":%q,"version":%q,"bin":%q}`, pkg, version, "bin/"+provider)
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestFutureProviderFixtureProcess$' -- %s %s \"$@\"\n", os.Args[0], provider, version)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFutureProviderFixtureProcess(t *testing.T) {
	separator := -1
	for i, arg := range os.Args {
		if arg == "--" {
			separator = i
			break
		}
	}
	if separator < 0 {
		return
	}
	providerID := os.Args[separator+1]
	version := os.Args[separator+2]
	args := os.Args[separator+3:]
	if len(args) == 1 && args[0] == "--version" {
		if providerID == "codex" {
			fmt.Printf("codex-cli %s\n", version)
		} else {
			fmt.Println(version)
		}
		os.Exit(0)
	}
	if len(args) > 0 && args[0] == "auth" {
		if strings.Join(args, " ") != "auth check --provider acme-llm --model acme-future-1 --json --no-refresh" {
			os.Exit(8)
		}
		emit(map[string]string{"status": "ready", "provider": "acme-llm", "authType": "api_key"})
		os.Exit(0)
	}
	sessionDir := ""
	sessionFile := ""
	for i, arg := range args {
		if arg == "--session-dir" && i+1 < len(args) {
			sessionDir = args[i+1]
			sessionFile = filepath.Join(sessionDir, "future.jsonl")
		}
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var msg map[string]any
		if json.Unmarshal(scan.Bytes(), &msg) != nil {
			os.Exit(9)
		}
		method, _ := msg["method"].(string)
		if method == "" {
			method, _ = msg["type"].(string)
		}
		id := msg["id"]
		switch method {
		case "initialize":
			emit(map[string]any{"id": id, "result": map[string]string{"userAgent": "future-codex"}})
		case "initialized":
		case "account/read":
			emit(map[string]any{"id": id, "result": map[string]any{
				"account":            map[string]string{"type": "apiKey"},
				"requiresOpenaiAuth": true,
			}})
		case "thread/list":
			emit(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "thread/start":
			emit(map[string]any{"id": id, "result": map[string]any{
				"thread": map[string]any{"id": "future-codex-1", "ephemeral": false, "status": map[string]any{"type": "idle"}},
			}})
		case "mcpServerStatus/list":
			emit(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "turn/start":
			emit(map[string]any{"id": id, "result": map[string]any{
				"turn": map[string]any{"id": "turn-1", "status": "inProgress"},
			}})
			emit(map[string]any{"method": "item/completed", "params": map[string]any{
				"threadId": "future-codex-1", "turnId": "turn-1",
				"item": map[string]string{"id": "item-1", "type": "agentMessage", "text": "future codex ok"},
			}})
			emit(map[string]any{"method": "turn/completed", "params": map[string]any{
				"threadId": "future-codex-1",
				"turn":     map[string]string{"id": "turn-1", "status": "completed"},
			}})
		case "get_state":
			emit(map[string]any{
				"id": id, "type": "response", "command": method, "success": true,
				"data": map[string]any{
					"sessionId": "future-pi-1", "sessionFile": sessionFile,
					"model": map[string]string{"provider": "acme-llm", "id": "acme-future-1"},
				},
			})
		case "get_entries":
			emit(map[string]any{
				"id": id, "type": "response", "command": method, "success": true,
				"data": map[string]any{"entries": []any{}},
			})
		case "prompt":
			if sessionFile != "" {
				_ = os.WriteFile(sessionFile, []byte(`{"type":"session","id":"future-pi-1"}`+"\n"), 0600)
			}
			emit(map[string]any{"id": id, "type": "response", "command": method, "success": true, "data": map[string]string{"disposition": "started"}})
			emit(map[string]any{
				"type": "message_end",
				"message": map[string]any{
					"role": "assistant", "stopReason": "stop", "provider": "acme-llm", "model": "acme-future-1",
					"content": []map[string]string{{"type": "text", "text": "future pi ok"}},
				},
			})
			emit(map[string]any{"type": "agent_settled", "aborted": false})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestFutureVersionsAndCustomProvidersDoNotPinCodex(t *testing.T) {
	const futureVersion = "9.9.9-future"
	codexHost := t.TempDir()
	piHost := t.TempDir()
	for _, f := range []struct{ path, body string }{
		{filepath.Join(codexHost, "auth.json"), `{"OPENAI_API_KEY":"sk-future"}`},
		{filepath.Join(piHost, "auth.json"), `{"acme-llm":{"type":"api_key","key":"sk-future"}}`},
		{filepath.Join(piHost, "settings.json"), `{"defaultProvider":"acme-llm","defaultModel":"acme-future-1"}`},
		{filepath.Join(piHost, "models.json"), `{"providers":{"acme-llm":{"models":[{"id":"acme-future-1"}]}}}`},
	} {
		if err := os.WriteFile(f.path, []byte(f.body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", codexHost)
	t.Setenv("PI_CODING_AGENT_DIR", piHost)

	p := testRegistry(t, map[string]string{
		"codex": futurePackageFixture(t, "codex", futureVersion),
		"pi":    futurePackageFixture(t, "pi", futureVersion),
	}, t.TempDir())
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})

	ctx := context.Background()
	codexStatus, err := p.ProbeProvider(ctx, "codex")
	if err != nil || codexStatus.Version != "codex-cli "+futureVersion || codexStatus.Install != domain.InstallPresent || codexStatus.Account != domain.AccountLoggedIn {
		t.Fatalf("future codex probe failed: %+v, err=%v", codexStatus, err)
	}
	piStatus, err := p.ProbeProvider(ctx, "pi")
	if err != nil || piStatus.Version != futureVersion || piStatus.Install != domain.InstallPresent ||
		piStatus.Account != domain.AccountLoggedIn || piStatus.Connection.AccountProvider != "acme-llm" ||
		piStatus.Connection.ResolvedModel.Model != "acme-future-1" {
		t.Fatalf("future non-Codex pi probe failed: %+v, err=%v", piStatus, err)
	}

	codexReceipt, err := p.Run(ctx, domain.RunRequest{
		ProviderID: "codex", SessionID: "future-codex-run", CWD: t.TempDir(),
		Prompt: "only new input", ClaimToken: "claim-codex", Trust: domain.TrustedLocal,
	}, nil)
	if err != nil || codexReceipt.State != domain.RunSucceeded || codexReceipt.Text != "future codex ok" ||
		codexReceipt.Provider == nil || codexReceipt.Provider.Selection.Version != "codex-cli "+futureVersion {
		t.Fatalf("future codex run failed: %+v, err=%v", codexReceipt, err)
	}

	piReceipt, err := p.Run(ctx, domain.RunRequest{
		ProviderID: "pi", SessionID: "future-pi-run", CWD: t.TempDir(),
		Model: "acme-llm/acme-future-1", Prompt: "hello", ClaimToken: "claim-pi", Trust: domain.TrustedLocal,
	}, nil)
	if err != nil || piReceipt.State != domain.RunSucceeded || piReceipt.Text != "future pi ok" ||
		piReceipt.Provider == nil || piReceipt.Provider.Selection.Version != futureVersion {
		t.Fatalf("future non-Codex pi run failed: %+v, err=%v", piReceipt, err)
	}
}
