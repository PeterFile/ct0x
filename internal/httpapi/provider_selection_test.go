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

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

func TestRESTProviderInstallationsAndSelection(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	var dirs []string
	makeStub := func(installation, id, pkg, version string) (domain.ProviderBinary, string) {
		t.Helper()
		bin := filepath.Join(root, installation, "bin")
		path := filepath.Join(bin, id)
		if err := os.MkdirAll(bin, 0700); err != nil {
			t.Fatal(err)
		}
		executable := path
		if pkg != "" {
			module := filepath.Join(root, installation, "node_modules", pkg)
			executable = filepath.Join(module, id)
			if err := os.MkdirAll(module, 0700); err != nil {
				t.Fatal(err)
			}
			manifest := fmt.Sprintf(`{"name":%q,"version":%q,"bin":%q}`, pkg, version, id)
			if err := os.WriteFile(filepath.Join(module, "package.json"), []byte(manifest), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(executable, path); err != nil {
				t.Fatal(err)
			}
		}
		marker := filepath.Join(root, installation, "started")
		if err := os.WriteFile(executable, []byte(fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$1\" >> %q\n", marker)), 0700); err != nil {
			t.Fatal(err)
		}
		physical, err := filepath.EvalSymlinks(executable)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, bin)
		return domain.ProviderBinary{Path: physical, Version: version}, marker
	}
	latest, latestMarker := makeStub("latest", "codex", "@openai/codex", "0.173.0")
	prior, priorMarker := makeStub("prior", "codex", "@openai/codex", "0.172.0")
	claude, claudeMarker := makeStub("claude", "claude", "@anthropic-ai/claude-code", "2.3.4")
	opencode, opencodeMarker := makeStub("opencode", "opencode", "@opencode/cli", "1.2.3")
	gemini, geminiMarker := makeStub("gemini", "gemini", "@google/gemini-cli", "0.9.0")
	config := `{"model":"local/test","providers":{"local":{"settings":{"baseURL":"http://127.0.0.1:1/v1"}}}}`
	if err := os.WriteFile(filepath.Join(root, "opencode", "opencode.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(root, "hardlink")
	if err := os.Mkdir(duplicate, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(latest.Path, filepath.Join(duplicate, "codex")); err != nil {
		t.Fatal(err)
	}
	dirs = append(dirs, duplicate)
	t.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
	noExecProbe := testBuiltinRegistry(t, map[string]string{"pi": filepath.Join(root, "missing", "pi")}, filepath.Join(root, "no-exec"))
	discovered, err := noExecProbe.ProviderInstallations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, wantID := range []string{"claude", "opencode", "gemini"} {
		if !slices.ContainsFunc(discovered, func(g domain.ProviderInstallations) bool { return g.ID == wantID }) {
			t.Fatalf("ProviderInstallations missing %s: %+v", wantID, discovered)
		}
	}
	for _, marker := range []string{latestMarker, priorMarker, claudeMarker, opencodeMarker, geminiMarker} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("ProviderInstallations started %s: %v", marker, err)
		}
	}
	foreign := testBuiltinRegistry(t, map[string]string{"pi": filepath.Join(root, "missing", "pi"), "codex": claude.Path}, filepath.Join(root, "foreign"))
	foreignStatus, err := foreign.ProbeProvider(ctx, "codex")
	if err != nil || foreignStatus.Install != domain.InstallIncompatible || foreignStatus.Path != "" {
		t.Fatalf("配置成 Codex 的第三方程序未被拒绝：%+v，%v", foreignStatus, err)
	}
	if _, err := os.Stat(claudeMarker); !os.IsNotExist(err) {
		t.Fatalf("核对 Codex 身份时启动了 Claude Code：%v", err)
	}
	data := filepath.Join(root, "data")
	var adapter *provider.DriverRegistry
	open := func() (*http.Server, func()) {
		t.Helper()
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		adapter = testBuiltinRegistry(t, map[string]string{"pi": filepath.Join(root, "missing", "pi")}, filepath.Join(data, "providers"))
		s, err := platform.New(platform.Config{DataDir: data}, db, adapter)
		if err != nil {
			t.Fatal(err)
		}
		active := adapter
		closeServer := sync.OnceFunc(func() {
			if err := errors.Join(s.Close(), active.Close(), db.Close()); err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(closeServer)
		if err := s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return serverFor(t, s, DefaultAddress), closeServer
	}
	server, closeServer := open()
	const candidatesPath = "/api/v1/providers/candidates"
	const choicePath = "/api/v1/providers/codex/selection"
	call := func(method, path, body, key string, want int) []byte {
		t.Helper()
		var headers http.Header
		if key != "" {
			headers = http.Header{"Idempotency-Key": {key}}
		}
		w := callHTTP(t, server, method, path, body, headers)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	group := func(id string) domain.ProviderInstallations {
		t.Helper()
		var groups []domain.ProviderInstallations
		if err := json.Unmarshal(call(http.MethodGet, candidatesPath, "", "", 200), &groups); err != nil {
			t.Fatal(err)
		}
		for _, group := range groups {
			if group.ID == id {
				return group
			}
		}
		t.Fatalf("no discovered %s", id)
		return domain.ProviderInstallations{}
	}
	status := func(want domain.InstallState, binary domain.ProviderBinary) {
		t.Helper()
		var list []domain.ProviderStatus
		if err := json.Unmarshal(call(http.MethodGet, "/api/v1/providers", "", "", 200), &list); err != nil {
			t.Fatal(err)
		}
		for _, got := range list {
			if got.ID == "codex" {
				if got.Install != want || got.Path != binary.Path || strings.TrimPrefix(got.Version, "codex-cli ") != binary.Version {
					t.Errorf("Codex status = %+v, want %s %+v", got, want, binary)
				}
				return
			}
		}
		t.Fatal("no Codex status")
	}
	selectBody := func(binary domain.ProviderBinary) string {
		t.Helper()
		data, err := json.Marshal(binary)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	status(domain.InstallPresent, latest)
	probeStarts, err := os.ReadFile(opencodeMarker)
	if err != nil || !strings.Contains(string(probeStarts), "acp\n") {
		t.Fatalf("主动探测没有启动 OpenCode ACP，记录 %q，错误 %v", probeStarts, err)
	}
	candidates := group("codex").Candidates
	if len(candidates) < 2 || candidates[0].ProviderBinary != latest || candidates[1].ProviderBinary != prior ||
		slices.ContainsFunc(candidates, func(c domain.ProviderCandidate) bool { return filepath.Base(filepath.Dir(c.Path)) == "hardlink" }) {
		t.Fatalf("Codex candidates not prioritized or deduplicated: %+v", candidates)
	}
	for _, id := range []string{"claude", "opencode"} {
		wantBin := claude
		if id == "opencode" {
			wantBin = opencode
		}
		if got := group(id); got.DiscoveryOnly || got.Choice != nil || len(got.Candidates) == 0 || got.Candidates[0].ProviderBinary != wantBin {
			t.Errorf("managed extra %s = %+v, want %+v", id, got, wantBin)
		}
	}
	if got := group("gemini"); !got.DiscoveryOnly || got.Choice != nil || len(got.Candidates) == 0 || got.Candidates[0].ProviderBinary != gemini {
		t.Errorf("discovery-only gemini = %+v, want %+v", got, gemini)
	}
	if starts, err := os.ReadFile(opencodeMarker); err != nil || string(starts) != string(probeStarts) {
		t.Fatalf("列出候选安装时 OpenCode 启动记录从 %q 变为 %q，错误 %v", probeStarts, starts, err)
	}
	for _, marker := range []string{priorMarker, geminiMarker} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("listing installations started %s: %v", marker, err)
		}
	}
	call(http.MethodGet, candidatesPath+"?project_id=forged", "", "", 400)
	call(http.MethodPost, "/api/v1/providers/gemini/selection", selectBody(gemini), "third-party-discovery", 400)
	call(http.MethodPost, "/api/v1/providers/claude/selection", selectBody(claude), "select-claude", 200)
	call(http.MethodPost, "/api/v1/providers/opencode/selection", selectBody(opencode), "select-opencode", 200)
	if got := group("claude"); got.Choice == nil || *got.Choice != claude {
		t.Errorf("chosen claude = %+v, want %+v", got.Choice, claude)
	}
	if got := group("opencode"); got.Choice == nil || *got.Choice != opencode {
		t.Errorf("chosen opencode = %+v, want %+v", got.Choice, opencode)
	}
	call(http.MethodPost, choicePath, selectBody(claude), "wrong-provider", 404)
	call(http.MethodPost, choicePath, selectBody(prior), "", 400)
	call(http.MethodPost, choicePath, selectBody(domain.ProviderBinary{Path: filepath.Join(root, "unknown"), Version: prior.Version}), "unknown", 404)
	call(http.MethodPost, choicePath, selectBody(domain.ProviderBinary{Path: prior.Path, Version: "0.999.0"}), "stale", 409)
	first := call(http.MethodPost, choicePath, selectBody(prior), "first", 200)
	status(domain.InstallPresent, prior)
	if got := group("codex"); got.Choice == nil || *got.Choice != prior || got.Candidates[0].ProviderBinary != prior {
		t.Fatalf("chosen alternative isn't prioritized: %+v", got)
	}
	call(http.MethodPost, choicePath, selectBody(latest), "first", 409)
	call(http.MethodPost, choicePath, selectBody(latest), "second", 200)
	if replay := call(http.MethodPost, choicePath, selectBody(prior), "first", 200); string(replay) != string(first) {
		t.Errorf("replay body = %s, want %s", replay, first)
	}
	status(domain.InstallPresent, latest)
	call(http.MethodPost, choicePath, selectBody(prior), "third", 200)
	closeServer()
	t.Setenv("PATH", strings.Join(slices.Delete(slices.Clone(dirs), 1, 2), string(os.PathListSeparator)))
	server, _ = open()
	status(domain.InstallPresent, prior)
	if got := group("codex"); got.Choice == nil || *got.Choice != prior {
		t.Fatalf("choice after restart = %+v", got.Choice)
	}
	manifest := filepath.Join(filepath.Dir(prior.Path), "package.json")
	req := domain.RunRequest{ProviderID: "codex", SessionID: "stale", CWD: root, Prompt: "离线测试"}
	if err := os.WriteFile(manifest, []byte(`{"name":"@openai/codex","bin":"codex"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := adapter.Run(ctx, req, nil); got.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) {
		t.Fatalf("unverifiable version launched: %+v, %v", got, err)
	}
	if err := os.WriteFile(manifest, []byte(`{"name":"@openai/codex","version":"0.174.0","bin":"codex"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := adapter.Run(ctx, req, nil); got.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) {
		t.Fatalf("stale version launched: %+v, %v", got, err)
	}
	call(http.MethodPost, "/api/v1/providers/reprobe", "", "", 200)
	status(domain.InstallIncompatible, domain.ProviderBinary{Path: prior.Path, Version: "0.174.0"})
	call(http.MethodPost, choicePath, selectBody(prior), "old-manifest", 409)
	if err := os.Remove(prior.Path); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, "/api/v1/providers/reprobe", "", "", 200)
	status(domain.InstallMissing, domain.ProviderBinary{})
	if got := group("codex"); got.Choice == nil || *got.Choice != prior {
		t.Fatalf("missing installation silently changed choice: %+v", got.Choice)
	}
	if replay := call(http.MethodPost, choicePath, selectBody(prior), "first", 200); string(replay) != string(first) {
		t.Errorf("replay after disappearance = %s, want %s", replay, first)
	}
	call(http.MethodPost, choicePath, selectBody(domain.ProviderBinary{}), "clear", 200)
	status(domain.InstallPresent, latest)
	if _, err := os.Stat(geminiMarker); !os.IsNotExist(err) {
		t.Errorf("discovery-only stub was started: %s: %v", geminiMarker, err)
	}
}
