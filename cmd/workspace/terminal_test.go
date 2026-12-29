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
	"strconv"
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
	const launch = `{"provider_id":"local-terminal","rows":24,"cols":80}`
	offlineHTTP(t, client, http.MethodPost, path, launch, "terminal-start", http.StatusForbidden, &struct{}{})
	var grant domain.TerminalControl
	offlineHTTP(t, client, http.MethodPost, path+"/control", `{"action":"prepare","window_id":"local"}`, "prepare", http.StatusOK, &grant)
	withControl := func(req *http.Request, proof domain.TerminalControl) {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CT0X-Terminal-Window", "local")
		req.Header.Set("X-CT0X-Terminal-Stream", proof.StreamID)
		req.Header.Set("X-CT0X-Terminal-Generation", strconv.FormatUint(proof.Generation, 10))
	}
	start, err := http.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(launch))
	if err != nil {
		t.Fatal(err)
	}
	withControl(start, grant)
	start.Header.Set("Idempotency-Key", "terminal-start")
	res, err := client.Do(start)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var created domain.TerminalRun
	if res.StatusCode != http.StatusCreated || json.NewDecoder(res.Body).Decode(&created) != nil {
		t.Fatalf("terminal start returned %d", res.StatusCode)
	}
	if created.ID == "" || created.State != domain.TerminalStarting || created.Lease.Bound() {
		t.Fatalf("unexpected initial terminal result: %+v", created)
	}
	var receipt domain.TerminalRun
	offlineHTTP(t, client, http.MethodPost, path+"/receipt", launch, "terminal-start", http.StatusOK, &receipt)
	if receipt.ID != created.ID || receipt.State != created.State || receipt.Lease.Bound() {
		t.Fatal("startup receipt did not match the original launch")
	}
	path += "/" + string(created.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-CT0X-Terminal-Window", "local")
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
	var owner domain.TerminalControl
	await := func(has string, want domain.TerminalState) domain.TerminalRun {
		t.Helper()
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var frame domain.TerminalFrame
				if err := json.Unmarshal([]byte(data), &frame); err != nil || frame.Run.ID != created.ID {
					t.Fatalf("invalid terminal frame: %v", err)
				}
				if frame.Run.State == domain.TerminalRunning {
					if frame.Control == nil || !frame.Control.Mine || frame.Control.StreamID == grant.StreamID {
						t.Fatal("running terminal did not bind the launching window to this stream")
					}
					owner = *frame.Control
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
		withControl(req, owner)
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
