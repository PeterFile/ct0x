//go:build darwin || linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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

func TestWorkspaceRunsConfiguredOfflineTransports(t *testing.T) {
	file := filepath.Join(t.TempDir(), "approved-offline-program")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", file, "../../internal/provider/testdata/offlineadapter")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build offline adapter fixture: %v\n%s", err, out)
	}
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	transports := []string{"acp", "non-interactive"}
	adapters := make([]map[string]string, 0, len(transports))
	for _, transport := range transports {
		path := file
		if transport == "acp" {
			path = filepath.Join(t.TempDir(), "missing")
		}
		adapters = append(adapters, map[string]string{
			"id": "local-" + transport, "path": path, "version": "1.0.0", "transport": transport,
			"sha256": hex.EncodeToString(sum[:]),
		})
	}
	raw, err := json.Marshal(adapters)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_PROVIDER_ADAPTERS", string(raw))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	p := launchInstance(t, t.TempDir(), "127.0.0.1:0", "--provider-path", "local-acp="+file)
	endpoint := p.url(t)
	client := &http.Client{Timeout: 5 * time.Second}
	var statuses []domain.ProviderStatus
	offlineHTTP(t, client, http.MethodGet, endpoint+"/api/v1/providers", "", "", http.StatusOK, &statuses)
	configured := make(map[string]domain.ProviderStatus, len(transports))
	for _, status := range statuses {
		if strings.HasPrefix(status.ID, "local-") {
			configured[status.ID] = status
		}
	}
	for _, transport := range transports {
		status := configured["local-"+transport]
		if status.Transport != transport || status.MCPToolRoute || status.Trust != domain.TrustedLocal ||
			status.Connectivity != domain.ConnectivityUnchecked || status.ObservedCapabilities != (domain.AdapterCapabilities{}) {
			t.Fatalf("unexpected configured status: %+v", status)
		}
		if status.Install != domain.InstallPresent {
			if runtime.GOOS == "linux" && os.Getenv("AW_REQUIRE_OFFLINE_SANDBOX_TEST") != "1" && status.Install == domain.InstallIncompatible {
				t.Skip("offline kernel sandbox is unavailable")
			}
			t.Fatalf("offline adapter not ready: %+v", status)
		}
		if status.Account != domain.AccountNotRequired {
			t.Fatalf("offline adapter requires an account: %+v", status)
		}
	}
	var project domain.Project
	offlineHTTP(t, client, http.MethodPost, endpoint+"/api/v1/projects", `{"name":"离线传输回归"}`, "project", http.StatusCreated, &project)
	projectURL := endpoint + "/api/v1/projects/" + string(project.ID)
	for _, transport := range transports {
		var channel domain.Channel
		offlineHTTP(t, client, http.MethodPost, projectURL+"/channels", fmt.Sprintf(`{"name":%q}`, transport), transport+"-channel", http.StatusCreated, &channel)
		channelURL := projectURL + "/channels/" + string(channel.ID)
		var member domain.Member
		id := "local-" + transport
		offlineHTTP(t, client, http.MethodPost, channelURL+"/members", fmt.Sprintf(`{"name":"离线成员","provider_id":%q}`, id), transport+"-member", http.StatusCreated, &member)
		var sent domain.MessageResult
		offlineHTTP(t, client, http.MethodPost, channelURL+"/messages", fmt.Sprintf(`{"content":"请确认离线协作探针","recipient_member_ids":[%q]}`, member.ID), transport+"-message", http.StatusCreated, &sent)
		requirePendingOfflineChat(t, sent)
		run := waitOfflineRun(t, client, endpoint, sent.Message.ID)
		if run.State != domain.RunSucceeded || run.MemberID != member.ID || run.AcceptedAt == nil || run.Process.PID <= 1 ||
			run.Receipt == nil || run.Receipt.Provider == nil || run.Receipt.Provider.Selection != configured[id].Selection() ||
			run.Receipt.Provider.Trust != domain.OSKernelSandbox || run.Reply == nil || run.Reply.Content != "离线适配器已回复" {
			t.Fatalf("%s chat run did not settle with the bound transport: %+v", transport, run)
		}
		t.Logf("%s settled as %s with a persisted reply and kernel sandbox receipt", transport, run.State)
	}
	statuses = nil
	offlineHTTP(t, client, http.MethodGet, endpoint+"/api/v1/providers", "", "", http.StatusOK, &statuses)
	for _, status := range statuses {
		if _, ok := configured[status.ID]; ok && (status.MCPToolRoute || status.ObservedCapabilities.MCP) {
			t.Errorf("a text-only run recorded MCP access: %+v", status)
		}
	}
	p.stop(t, false)
}

func offlineHTTP(t *testing.T, client *http.Client, method, url, body, key string, want int, out any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		data, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		t.Fatalf("%s %s returned %d, want %d: %s", method, url, res.StatusCode, want, data)
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

func requirePendingOfflineChat(t *testing.T, sent domain.MessageResult) {
	t.Helper()
	if sent.Message.ID == "" || sent.Message.Route == nil || sent.Message.Route.Status != domain.MessageRoutePending ||
		len(sent.Deliveries) != 0 || sent.Task != nil || sent.Decision != nil {
		t.Fatalf("chat send did not return a durable message awaiting routing: %+v", sent)
	}
}

func waitOfflineRun(t *testing.T, client *http.Client, endpoint string, message domain.ID) domain.AgentRun {
	t.Helper()
	deadline := time.Now().Add(9 * time.Second)
	for {
		var runs domain.Page[domain.AgentRun]
		offlineHTTP(t, client, http.MethodGet, endpoint+"/api/v1/me/agent-runs", "", "", http.StatusOK, &runs)
		for _, run := range runs.Items {
			if run.Trigger != nil && run.Trigger.ID == message && run.State != domain.RunStarting && run.State != domain.RunRunning {
				return run
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("offline chat delivery did not settle: %+v", runs.Items)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
