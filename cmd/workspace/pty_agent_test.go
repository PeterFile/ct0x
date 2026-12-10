//go:build darwin || linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorkspaceSchedulesRestrictedPTYAgent(t *testing.T) {
	file := filepath.Join(t.TempDir(), "approved-pty-agent")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", file, "../../internal/provider/testdata/ptyagent")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build PTY fixture: %v\n%s", err, out)
	}
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	const providerID = "local-pty-agent"
	raw, err := json.Marshal([]map[string]string{{
		"id": providerID, "path": file, "version": "1.0", "transport": domain.TerminalTransport,
		"sha256": hex.EncodeToString(sum[:]), "profile": "pty-agent-v1",
	}})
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
	var selection domain.ProviderSelection
	for _, status := range statuses {
		if status.ID != providerID {
			continue
		}
		if status.Install == domain.InstallIncompatible && os.Getenv("AW_REQUIRE_OFFLINE_SANDBOX_TEST") != "1" {
			t.Skip("terminal kernel sandbox is unavailable")
		}
		if status.Transport != domain.TerminalTransport || !status.PTYAgent || status.MCPToolRoute || status.Install != domain.InstallPresent {
			t.Fatalf("unexpected terminal registration: %+v", status)
		}
		selection = status.Selection()
	}
	if !selection.Bound() {
		t.Fatal("workspace did not register the PTY agent")
	}
	var project domain.Project
	offlineHTTP(t, client, http.MethodPost, endpoint+"/api/v1/projects", `{"name":"终端调度回归"}`, "pty-agent-project", http.StatusCreated, &project)
	projectURL := endpoint + "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	offlineHTTP(t, client, http.MethodPost, projectURL+"/channels", `{"name":"终端调度群"}`, "pty-agent-channel", http.StatusCreated, &channel)
	channelURL := projectURL + "/channels/" + string(channel.ID)
	var member domain.Member
	offlineHTTP(t, client, http.MethodPost, channelURL+"/members",
		fmt.Sprintf(`{"name":"终端成员","provider_id":%q,"model":"reply"}`, providerID), "pty-agent-member", http.StatusCreated, &member)
	var sent domain.MessageResult
	offlineHTTP(t, client, http.MethodPost, channelURL+"/messages",
		fmt.Sprintf(`{"content":"请回复离线调度探针","recipient_member_ids":[%q],"routing":"direct"}`, member.ID),
		"pty-agent-message", http.StatusCreated, &sent)
	if len(sent.Deliveries) != 1 {
		t.Fatalf("scheduled PTY delivery = %+v", sent.Deliveries)
	}
	run := waitOfflineRun(t, client, endpoint, sent.Deliveries[0].ID)
	if run.State != domain.RunSucceeded || run.MemberID != member.ID || run.AcceptedAt == nil || run.Process.PID <= 1 ||
		run.Receipt == nil || run.Receipt.Provider == nil || run.Receipt.Provider.Selection != selection ||
		run.Receipt.Provider.Trust != domain.OSKernelSandbox || run.Reply == nil || run.Reply.Content != "终端成员已回复" {
		t.Fatalf("PTY chat run did not settle with its bound receipt: %+v", run)
	}
	instance.stop(t, false)
}
