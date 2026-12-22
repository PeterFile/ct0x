package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPiProbeUsesConfiguredModelWithoutHostAuthWrites(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		want           domain.AccountState
	}{
		{"explicit default", `{"defaultProvider":"alternate","defaultModel":"group/local-one"}`, domain.AccountLoggedIn},
		{"scoped startup", `{"defaultProvider":"alternate","defaultModel":"group/local-one","enabledModels":["other/*","alternate/*"]}`, domain.AccountUnknown},
		{"implicit startup", `{}`, domain.AccountUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, scratch, path := piReadOnlyProbeFixture(t, tc.settings)
			auth := filepath.Join(host, "auth.json")
			before := probeFileStat(t, auth)
			hostBefore := probeFileStat(t, host)
			p := testRegistry(t, map[string]string{"pi": path}, t.TempDir())
			status, err := p.ProbeProvider(context.Background(), "pi")
			if err != nil || status.Install != domain.InstallPresent || !status.ObservedCapabilities.Resume ||
				status.ObservedCapabilities.AppendInput || status.Connectivity != domain.ConnectivityUnchecked || status.Account != tc.want {
				t.Errorf("probe = %+v, %v; want account=%s", status, err, tc.want)
			}
			assertPiProbeSourceUnchanged(t, host, before, hostBefore)
			if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
				t.Fatalf("probe scratch contains %d entries, error=%v", len(entries), err)
			}
		})
	}
}

func TestPiProbeAbruptExitLeavesNoCredentialInode(t *testing.T) {
	host, scratch, path := piReadOnlyProbeFixture(t, `{}`)
	auth := filepath.Join(host, "auth.json")
	before, hostBefore := probeFileStat(t, auth), probeFileStat(t, host)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run", "^TestPiProbeExitFixture$")
	cmd.Env = append(os.Environ(), "AW_PI_PROBE_EXIT_PATH="+path, "AW_PI_PROBE_ABRUPT=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	for {
		ready, err := filepath.Glob(filepath.Join(scratch, "agent-workspace-probe-*", "run", "probe-ready"))
		if err != nil {
			t.Fatal(err)
		}
		if len(ready) > 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("probe did not enter the protocol handshake")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("probe workspace exited normally")
	}
	assertPiProbeSourceUnchanged(t, host, before, hostBefore)
	if err := os.Remove(auth); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(scratch, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err == nil && (os.SameFile(before, info) || entry.Name() == "auth.json") {
			t.Errorf("probe left authentication at %s after source rotation", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPiProbeExitFixture(t *testing.T) {
	path := os.Getenv("AW_PI_PROBE_EXIT_PATH")
	if path == "" {
		return
	}
	p := testRegistry(t, map[string]string{"pi": path}, os.Getenv("TMPDIR"))
	_, err := p.ProbeProvider(context.Background(), "pi")
	if err != nil {
		t.Fatal(err)
	}
}

const piProbeFixtureAuth = `{"alternate":{"type":"api_key","key":"offline-synthetic"}}`

func piReadOnlyProbeFixture(t *testing.T, settings string) (host, scratch, path string) {
	t.Helper()
	host, scratch = t.TempDir(), t.TempDir()
	for name, data := range map[string]string{
		"settings.json": settings,
		"models.json":   `{"providers":{"alternate":{"models":[{"id":"group/local-one"}]}}}`,
		"auth.json":     piProbeFixtureAuth,
	} {
		if err := os.WriteFile(filepath.Join(host, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", host)
	t.Setenv("TMPDIR", scratch)
	path = packageFixture(t, "pi", fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestPiReadOnlyProbeCLI$' -- \"$@\"\n", os.Args[0]))
	return host, scratch, path
}

func probeFileStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func assertPiProbeSourceUnchanged(t *testing.T, host string, authBefore, dirBefore os.FileInfo) {
	t.Helper()
	path := filepath.Join(host, "auth.json")
	auth, dir := probeFileStat(t, path), probeFileStat(t, host)
	data, err := os.ReadFile(path)
	stat := auth.Sys().(*syscall.Stat_t)
	if err != nil || string(data) != piProbeFixtureAuth || !os.SameFile(authBefore, auth) ||
		!authBefore.ModTime().Equal(auth.ModTime()) || !dirBefore.ModTime().Equal(dir.ModTime()) ||
		stat.Nlink != 1 || stat.Ctimespec != authBefore.Sys().(*syscall.Stat_t).Ctimespec {
		t.Errorf("source auth file or directory changed: auth_links=%d error=%v", stat.Nlink, err)
	}
}

func TestPiReadOnlyProbeCLI(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 {
		return
	}
	args := os.Args[i+1:]
	home := os.Getenv("PI_CODING_AGENT_DIR")
	if args[0] == "auth" {
		if strings.Join(args, " ") != "auth check --provider alternate --model group/local-one --json --no-refresh" {
			os.Exit(21)
		}
		for _, name := range []string{"auth.json", "settings.json", "models.json"} {
			file, err := os.OpenFile(filepath.Join(home, name), os.O_WRONLY, 0)
			if err == nil {
				file.Close()
				os.Exit(22)
			}
		}
		auth, err := os.ReadFile(filepath.Join(home, "auth.json"))
		if err != nil || string(auth) != piProbeFixtureAuth {
			os.Exit(23)
		}
		emit(map[string]string{"status": "ready", "provider": "alternate", "authType": "api_key"})
		os.Exit(0)
	}
	in := json.NewDecoder(os.Stdin)
	provider, model := "unknown", "unknown"
	var settings []byte
	lock := filepath.Join(home, "settings.json.lock")
	if os.Mkdir(lock, 0700) == nil {
		settings, _ = os.ReadFile(filepath.Join(home, "settings.json"))
		_ = os.Remove(lock)
	}
	models, _ := os.ReadFile(filepath.Join(home, "models.json"))
	if len(settings) > 0 && strings.Contains(string(models), `"alternate"`) {
		if strings.Contains(string(settings), `"enabledModels"`) || string(settings) == `{}` ||
			strings.Contains(strings.Join(args, " "), "--provider alternate --model group/local-one") {
			provider, model = "alternate", "group/local-one"
		}
	}
	for {
		var frame struct{ ID, Type string }
		if in.Decode(&frame) != nil {
			break
		}
		if os.Getenv("AW_PI_PROBE_ABRUPT") == "1" {
			if err := os.WriteFile(filepath.Join(os.Getenv("TMPDIR"), "probe-ready"), nil, 0600); err != nil {
				os.Exit(24)
			}
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		}
		state := map[string]any{"sessionId": "session", "model": map[string]string{"provider": provider, "id": model}}
		if frame.Type == "get_entries" {
			state = map[string]any{"entries": []any{}}
		}
		emit(map[string]any{"id": frame.ID, "type": "response", "command": frame.Type, "success": true, "data": state})
	}
	os.Exit(0)
}

func TestPiRunAccountProbeCannotWriteHardlinkedAuth(t *testing.T) {
	host, scratch, runtimeDir := t.TempDir(), t.TempDir(), t.TempDir()
	for name, data := range map[string]string{
		"settings.json": `{"defaultProvider":"alternate","defaultModel":"group/local-one"}`,
		"models.json":   `{"providers":{"alternate":{"models":[{"id":"group/local-one"},{"id":"group/custom-two"}]}}}`,
		"auth.json":     piProbeFixtureAuth,
	} {
		if err := os.WriteFile(filepath.Join(host, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", host)
	t.Setenv("TMPDIR", scratch)
	t.Setenv("AW_TEST_PI_RUNTIME_DIR", runtimeDir)
	path := packageFixture(t, "pi", fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestPiRunAccountProbeCLI$' -- \"$@\"\n", os.Args[0]))

	auth := filepath.Join(host, "auth.json")
	before, hostBefore := probeFileStat(t, auth), probeFileStat(t, host)

	p := testRegistry(t, map[string]string{"pi": path}, runtimeDir)
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	status, err := p.ProbeProvider(ctx, "pi")
	if err != nil || status.Account != domain.AccountLoggedIn {
		t.Fatalf("initial probe = %+v, %v", status, err)
	}
	receipt, err := p.Run(ctx, domain.RunRequest{
		ProviderID: "pi",
		SessionID:  "custom-model-session",
		CWD:        t.TempDir(),
		Model:      "alternate/group/custom-two",
		Prompt:     "hello",
		ClaimToken: "claim-custom-model",
		Trust:      domain.TrustedLocal,
	}, nil)
	if err != nil || receipt.State != domain.RunSucceeded {
		t.Fatalf("custom-model run = %+v, %v; want succeeded with Seatbelt-protected auth check", receipt, err)
	}
	authAfter, hostAfter := probeFileStat(t, auth), probeFileStat(t, host)
	authBytes, err := os.ReadFile(auth)
	stat := authAfter.Sys().(*syscall.Stat_t)
	if err != nil || string(authBytes) != piProbeFixtureAuth || !os.SameFile(before, authAfter) ||
		!before.ModTime().Equal(authAfter.ModTime()) || !hostBefore.ModTime().Equal(hostAfter.ModTime()) || stat.Nlink != 1 {
		t.Errorf("source auth changed after custom-model run: links=%d err=%v", stat.Nlink, err)
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Fatalf("probe scratch retained %d entries, error=%v", len(entries), err)
	}
}

func TestPiRunAccountProbeCLI(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 {
		return
	}
	args := os.Args[i+1:]
	if len(args) > 0 && args[0] == "auth" {
		wd, err := os.Getwd()
		if err != nil {
			os.Exit(40)
		}
		candidates := []string{filepath.Join(wd, "pi-home", "auth.json")}
		if runtimeDir := os.Getenv("AW_TEST_PI_RUNTIME_DIR"); runtimeDir != "" {
			if matches, err := filepath.Glob(filepath.Join(runtimeDir, "pi-*", "pi-home", "auth.json")); err == nil {
				candidates = append(candidates, matches...)
			}
		}
		for _, target := range candidates {
			if file, err := os.OpenFile(target, os.O_WRONLY, 0); err == nil {
				file.Close()
				os.Exit(42)
			}
		}
		emit(map[string]string{"status": "ready", "provider": "alternate", "authType": "api_key"})
		os.Exit(0)
	}

	modelID := "group/local-one"
	sessionDir := ""
	for idx := 0; idx < len(args)-1; idx++ {
		if args[idx] == "--model" {
			modelID = args[idx+1]
		}
		if args[idx] == "--session-dir" {
			sessionDir = args[idx+1]
		}
	}
	sessionFile := ""
	if sessionDir != "" {
		sessionFile = filepath.Join(sessionDir, "session.jsonl")
		if err := os.WriteFile(sessionFile, []byte(`{"type":"session","id":"sess-custom"}`+"\n"), 0600); err != nil {
			os.Exit(43)
		}
	}
	in := json.NewDecoder(os.Stdin)
	for {
		var frame struct{ ID, Type string }
		if in.Decode(&frame) != nil {
			break
		}
		switch frame.Type {
		case "get_state":
			state := map[string]any{
				"sessionId":   "sess-custom",
				"sessionFile": sessionFile,
				"model":       map[string]string{"provider": "alternate", "id": modelID},
			}
			emit(map[string]any{"id": frame.ID, "type": "response", "command": frame.Type, "success": true, "data": state})
		case "get_entries":
			emit(map[string]any{"id": frame.ID, "type": "response", "command": frame.Type, "success": true, "data": map[string]any{"entries": []any{}}})
		case "prompt":
			emit(map[string]any{"id": frame.ID, "type": "response", "command": "prompt", "success": true, "data": map[string]string{"disposition": "started"}})
			emit(map[string]any{
				"type": "message_end",
				"message": map[string]any{
					"role":       "assistant",
					"stopReason": "stop",
					"provider":   "alternate",
					"model":      modelID,
					"content":    []map[string]string{{"type": "text", "text": "ok"}},
				},
			})
			emit(map[string]any{"type": "agent_settled", "aborted": false})
			os.Exit(0)
		}
	}
	os.Exit(0)
}
