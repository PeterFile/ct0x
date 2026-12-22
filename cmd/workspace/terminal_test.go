//go:build darwin || linux

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorkspaceRestrictedTerminal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "approved-terminal")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", file, "../../internal/provider/testdata/terminaladapter")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build terminal fixture: %v\n%s", err, output)
	}
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	raw, err := json.Marshal([]map[string]string{{"id": "local-terminal", "path": file, "version": "1.0", "transport": domain.TerminalTransport,
		"sha256": hex.EncodeToString(sum[:])}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_PROVIDER_ADAPTERS", string(raw))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	instance := launchInstance(t, t.TempDir(), "127.0.0.1:0")
	endpoint := instance.url(t)
	client := &http.Client{Timeout: 5 * time.Second}
	var statuses []domain.ProviderStatus
	offlineHTTP(t, client, http.MethodGet, endpoint+"/api/v1/providers", "", "", http.StatusOK, &statuses)
	present := false
	for _, status := range statuses {
		if status.ID != "local-terminal" {
			continue
		}
		if status.Transport != domain.TerminalTransport || status.MCPToolRoute || status.ObservedCapabilities != (domain.AdapterCapabilities{}) {
			t.Fatalf("unexpected terminal registration: %+v", status)
		}
		if runtime.GOOS == "linux" && status.Install == domain.InstallIncompatible && os.Getenv("AW_REQUIRE_OFFLINE_SANDBOX_TEST") != "1" {
			t.Skip("terminal kernel sandbox is unavailable")
		}
		present = status.Install == domain.InstallPresent
	}
	if !present {
		t.Fatal("workspace did not register the terminal")
	}
	var project domain.Project
	offlineHTTP(t, client, http.MethodPost, endpoint+"/api/v1/projects", `{"name":"人工终端回归"}`, "terminal-project", http.StatusCreated, &project)
	projectPath := endpoint + "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	offlineHTTP(t, client, http.MethodPost, projectPath+"/channels", `{"name":"终端群"}`, "terminal-channel", http.StatusCreated, &channel)
	path := projectPath + "/channels/" + string(channel.ID) + "/terminal-runs"
	var created domain.TerminalRun
	offlineHTTP(t, client, http.MethodPost, path, `{"provider_id":"local-terminal","rows":24,"cols":80}`, "terminal-start", http.StatusCreated, &created)
	if created.ID == "" || created.State != domain.TerminalStarting || created.Lease.Bound() {
		t.Fatalf("unexpected initial terminal result: %+v", created)
	}
	path += "/" + string(created.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("terminal stream status = %d", stream.StatusCode)
	}
	scanner := bufio.NewScanner(stream.Body)
	var output strings.Builder
	await := func(has string, want domain.TerminalState) domain.TerminalRun {
		t.Helper()
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var frame domain.TerminalFrame
				if err := json.Unmarshal([]byte(data), &frame); err != nil || frame.Run.ID != created.ID {
					t.Fatalf("bad terminal frame %q: %v", data, err)
				}
				output.Write(frame.Data)
				if frame.Run.State == want && strings.Contains(output.String(), has) {
					return frame.Run
				}
			}
		}
		t.Fatalf("missing terminal state %s and text %q in %q: %v", want, has, output.String(), scanner.Err())
		return domain.TerminalRun{}
	}
	control := func(method, suffix string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, method, path+suffix, strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s returned %d", suffix, res.StatusCode)
		}
	}
	await("ready=24x80\n", domain.TerminalRunning)
	control(http.MethodPut, "/size", domain.TerminalSize{Rows: 42, Cols: 132})
	await("size=42x132\n", domain.TerminalRunning)
	control(http.MethodPost, "/input", domain.TerminalInput{Sequence: 1, Data: []byte("x\x1b[Aé\n")})
	await("input=781b5b41c3a9\n", domain.TerminalRunning)
	control(http.MethodPost, "/input", domain.TerminalInput{Sequence: 2, Data: []byte("finish\n")})
	final := await("TASK SUCCEEDED", domain.TerminalExited)
	if final.Code == nil || *final.Code != 0 || final.Lease.Bound() {
		t.Fatalf("unexpected final terminal result: %+v", final)
	}
	_ = stream.Body.Close()
	instance.stop(t, false)
}
