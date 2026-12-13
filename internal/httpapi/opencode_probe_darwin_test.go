package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRESTOpenCodeProbeFailureDoesNotBlockPi(t *testing.T) {
	f := newPiConnectionFixture(t, fmt.Sprintf(`{"defaultProvider":%q,"defaultModel":%q}`, piFixtureVendor, piFixtureModel))
	bin := filepath.Join(f.root, "node_modules", "opencode-ai")
	config := filepath.Join(f.root, "opencode")
	for _, dir := range []string{bin, config} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("XDG_CONFIG_HOME", f.root)
	t.Setenv("XDG_DATA_HOME", f.root)
	if err := os.WriteFile(filepath.Join(config, "opencode.json"), []byte(`{"model":"local/test","providers":{"local":{"settings":{"baseURL":"http://127.0.0.1:1/v1"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "package.json"), []byte(`{"name":"opencode-ai","version":"2.5.1","bin":"opencode"}`), 0600); err != nil {
		t.Fatal(err)
	}
	server, adapter, _ := f.open(t, false)
	for _, tc := range []struct{ name, script, reason string }{
		{"startup_failure", "exit 9", "失败"},
		{"child_outlives_server", "/bin/sleep 2 </dev/null >/dev/null 2>&1 &\nexit 9", "失败"},
		{"unresponsive", "trap '' TERM\nexec /bin/sleep 30", "超时"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			var statuses []domain.ProviderStatus
			piConnectionCall(t, server, http.MethodPost, "/api/v1/providers/reprobe", "", "", http.StatusOK, &statuses)
			for _, status := range statuses {
				if status.ID != "opencode" {
					continue
				}
				if status.Install != domain.InstallPresent || status.Account != domain.AccountUnknown || status.MCPToolRoute ||
					status.Evidence == "" || !strings.Contains(status.Evidence, tc.reason) {
					t.Fatalf("failed OpenCode probe = %+v", status)
				}
				return
			}
			t.Fatal("missing OpenCode status")
		})
	}
	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", piFixtureVendor+"/"+piFixtureModel)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			files, _ := filepath.Glob(filepath.Join(f.tmp, "agent-workspace-probe-*", "run", "fixture-account-check"))
			if len(files) != 0 {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if _, err := adapter.Probe(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel during Pi account check: %v", err)
	}
	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", "")
	piConnectionStatus(t, server, f.executable, domain.AccountLoggedIn)
	var project domain.Project
	piConnectionCall(t, server, http.MethodPost, "/api/v1/projects", `{"name":"离线项目"}`, "project", 201, &project)
	projectURL := "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	piConnectionCall(t, server, http.MethodPost, projectURL+"/channels", `{"name":"离线群"}`, "channel", 201, &channel)
	channelURL := projectURL + "/channels/" + string(channel.ID)
	var member domain.Member
	piConnectionCall(t, server, http.MethodPost, channelURL+"/members", `{"name":"Pi 成员","role":"讨论","provider_id":"pi"}`, "member", 201, &member)
	sent := sendPiConnectionMessage(t, server, channelURL,
		fmt.Sprintf(`{"content":"只讨论离线验证","recipient_member_ids":[%q]}`, member.ID), "message")
	run := waitPiConnectionRun(t, server, sent.ID)
	if run.State != domain.RunSucceeded || run.ReplyMessageID == "" {
		t.Fatalf("Pi did not reply: state=%s reason=%q", run.State, run.Reason)
	}
	var history domain.Page[domain.Message]
	piConnectionCall(t, server, http.MethodGet, channelURL+"/history?message_id="+string(run.ReplyMessageID), "", "", 200, &history)
	if len(history.Items) != 1 || history.Items[0].SenderID != member.ID || history.Items[0].Content != "离线执行完成" {
		t.Fatalf("Pi history = %+v", history.Items)
	}
}
