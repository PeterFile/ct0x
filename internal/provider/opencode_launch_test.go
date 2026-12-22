package provider

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func postOpenCodeFixture(t *testing.T, client *http.Client, url, auth string) int {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(`{"model":"fixture-chat","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+auth)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode
}

func TestOpenCodeDirectLaunch(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" || r.URL.RequestURI() != openCodeModelRoute {
			t.Error("模型收到了未授权的凭据或路径")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\r\n\r\n")
	}))
	defer model.Close()
	target, err := parseOpenCodeLocalModel(model.URL, "fixture-chat")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	account := t.TempDir()
	runtime := t.TempDir()
	program := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n[ \"$#\" = 2 ] && [ \"$1\" = acp ] && [ \"$2\" = --fixture ] || exit 1\npwd -P\nexec /usr/bin/env\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_OPENCODE_PARENT_ONLY", "synthetic-host-credential")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "synthetic-host-config")
	d := &adapterDriver{
		AdapterDescriptor: AdapterDescriptor{ID: "fixture", Path: program, Version: "2.5.1", Transport: TransportACP,
			Args:         []string{"--fixture"},
			Env:          []string{"FIXTURE_FLAG=selected", "OPENCODE_CONFIG_CONTENT=untrusted", "AW_OPENCODE_RUN_CAPABILITY=untrusted", "OPENCODE_CONFIG=/untrusted"},
			AccountSpec:  &domain.AccountSpec{HomeEnvVar: "FIXTURE_ACCOUNT"},
			Capabilities: domain.DriverCapabilities{Direct: true, Workspace: true, Network: true, MCPToolRoute: true, Accounts: true, Resume: true}},
		production: &productionAdapter{root: runtime, openCode: target},
	}
	req := domain.RunRequest{CWD: work, AccountID: "acc", AccountRevision: 1, AccountHome: account, SessionID: "session", ClaimToken: fixtureClaim, MCPURL: fixtureMCPURL, MCPToken: fixtureClaim, NetworkMode: domain.NetworkPublicEgress}
	client := &http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	run := func() (string, string) {
		t.Helper()
		launch, final, err := prepareOpenCodeLaunch(t.Context(), d, req)
		if err != nil {
			t.Fatal(err)
		}
		defer launch.remove()
		defer launch.close()
		if launch.fence != nil || !launch.configuredMCP || final.MCPURL != req.MCPURL || final.MCPToken != req.MCPToken {
			t.Fatal("直跑配置与登记的成员通道不符")
		}
		output, err := launch.command.Output()
		if err != nil {
			t.Fatal(err)
		}
		cwd, rest, _ := strings.Cut(string(output), "\n")
		env := map[string]string{}
		for line := range strings.SplitSeq(rest, "\n") {
			if key, value, ok := strings.Cut(line, "="); ok {
				env[key] = value
			}
		}
		expected, err := filepath.EvalSymlinks(work)
		if err != nil || cwd != expected || final.CWD != expected || env[d.AccountSpec.HomeEnvVar] != account || env["FIXTURE_FLAG"] != "selected" ||
			env["OPENCODE_CONFIG_CONTENT"] != "" || env["AW_OPENCODE_PARENT_ONLY"] != "" || env["OPENCODE_DISABLE_PROJECT_CONFIG"] != "1" {
			t.Fatal("直跑程序未命中指定目录和账号，或继承了宿主配置")
		}
		config := env["OPENCODE_CONFIG"]
		info, err := os.Stat(config)
		if err != nil || info.Mode().Perm() != 0400 || filepath.Dir(config) != env["HOME"] || env["HOME"] == env["XDG_DATA_HOME"] {
			t.Fatal("本轮配置未与会话数据隔离")
		}
		raw, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Permission map[string]string
			Providers  map[string]struct{ Settings struct{ BaseURL string } }
			MCP        struct {
				Servers map[string]struct {
					URL      string
					Headers  map[string]string
					CodeMode *bool
				}
			}
		}
		if json.Unmarshal(raw, &cfg) != nil {
			t.Fatal("私有配置无效")
		}
		member := cfg.MCP.Servers[domain.MemberMCPName]
		if member.URL != fixtureMCPURL || member.Headers["Authorization"] != "Bearer "+fixtureClaim || member.CodeMode == nil || *member.CodeMode ||
			cfg.Permission["*"] != "deny" || cfg.Permission["edit"] != "allow" || cfg.Permission["webfetch"] != "allow" || cfg.Permission["aw_member_*"] != "allow" {
			t.Fatal("私有配置未启用声明的工作区、网络和成员工具")
		}
		token := env["AW_OPENCODE_RUN_CAPABILITY"]
		base := cfg.Providers["local"].Settings.BaseURL
		if len(token) != 64 || strings.Contains(string(raw), token) || !strings.HasPrefix(base, "http://127.0.0.1:") {
			t.Fatal("本轮模型通道或凭据无效")
		}
		for _, test := range []struct {
			auth string
			want int
		}{{fixtureClaim, http.StatusForbidden}, {token, http.StatusOK}} {
			if postOpenCodeFixture(t, client, base+"/chat/completions", test.auth) != test.want || launch.delivered.Load() != (test.want == http.StatusOK) {
				t.Fatal("未按本轮模型凭据核验流式响应")
			}
		}
		if d.AccountSpec.HomeEnvVar == "XDG_DATA_HOME" {
			db := env["OPENCODE_DB"]
			if !filepath.IsAbs(db) || filepath.Dir(db) != env["AW_SESSION_DIR"] || filepath.Dir(db) == account {
				t.Fatal("私有模型的登录目录覆盖了会话数据库")
			}
			return filepath.Dir(db), token
		}
		return env["XDG_DATA_HOME"], token
	}
	first, token := run()
	req.NativeSessionID = "native-1"
	resumed, next := run()
	req.AccountRevision++
	revised, _ := run()
	if first != resumed || first == revised || token == next || calls.Load() != 3 {
		t.Fatal("会话数据、账号修订或本轮凭据未按声明隔离")
	}
	d.AccountSpec.HomeEnvVar = "XDG_DATA_HOME"
	shared, _ := run()
	req.SessionID = "another"
	isolated, _ := run()
	if shared != revised || shared == isolated {
		t.Fatal("登录目录与会话数据未能独立选择")
	}
	if entries, err := os.ReadDir(runtime); err != nil || len(entries) != 1 || entries[0].Name() != "sessions" {
		t.Fatal("本轮临时配置未清理")
	}
	if info, err := os.Stat(first); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("续接会话目录未保留或权限不正确")
	}
}

func TestOpenCodeLaunchRequiresExplicitDirectMode(t *testing.T) {
	target, err := parseOpenCodeLocalModel("http://127.0.0.1:8888", "fixture-chat")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	d := &adapterDriver{
		AdapterDescriptor: AdapterDescriptor{Path: filepath.Join(root, "missing"), Transport: TransportACP},
		production:        &productionAdapter{root: root, openCode: target},
	}
	req := domain.RunRequest{CWD: t.TempDir(), SessionID: "session"}
	if launch, _, err := prepareOpenCodeLaunch(t.Context(), d, req); err == nil || launch != nil {
		t.Fatal("沙箱程序准备失败后仍生成了启动命令")
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
		t.Fatal("沙箱启动失败后遗留了本轮配置")
	}
	d.Capabilities.Direct = true
	launch, final, err := prepareOpenCodeLaunch(t.Context(), d, req)
	if err != nil {
		t.Fatal(err)
	}
	defer launch.remove()
	defer launch.close()
	if final.CWD == req.CWD || final.CWD != launch.command.Dir || filepath.Dir(final.CWD) != launch.dir {
		t.Fatal("未授权工作区的直跑使用了外部目录")
	}
}

func TestOpenCodePrivateSessionDirectoryRejectsLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "sessions")); err != nil {
		t.Fatal(err)
	}
	if _, err := adapterSessionDirectory(dir, "fixture", domain.RunRequest{SessionID: "../../outside"}); !errors.Is(err, domain.Unavailable) {
		t.Fatal("会话目录接受了符号链接")
	}
	if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
		t.Fatal("在未授权的会话目录写入了数据")
	}
}

func TestOpenCodePrivateProxySeparatesModelFromMember(t *testing.T) {
	var modelCalls, memberCalls atomic.Int32
	const token = "local-model-synthetic-credential"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.RequestURI {
		case openCodeModelRoute:
			modelCalls.Add(1)
			if r.Header.Get("Authorization") != "" {
				t.Error("模型服务收到本轮凭据")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		case domain.MemberMCPPath:
			memberCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+fixtureClaim {
				t.Error("成员工具收到错误凭据")
			}
		default:
			t.Error("未登记的请求路径")
		}
	}))
	defer upstream.Close()
	model, err := parseOpenCodeLocalModel(upstream.URL, "fixture-chat")
	if err != nil {
		t.Fatal(err)
	}
	var delivered atomic.Bool
	broker, transport := model.broker(token, &delivered, fixtureClaim)
	defer transport.CloseIdleConnections()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := newAdapterProxyOnListener(t.Context(), listener, adapterProxyConfig{mcpURL: upstream.URL + domain.MemberMCPPath, mcpToken: fixtureClaim, modelHandler: broker.Handler})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		path, auth string
		want       int
	}{
		{domain.MemberMCPPath, token, http.StatusUnauthorized},
		{openCodeModelRoute, fixtureClaim, http.StatusForbidden},
		{openCodeModelRoute + "?scope=test", token, http.StatusForbidden},
		{openCodeModelRoute, token, http.StatusOK},
		{domain.MemberMCPPath, fixtureClaim, http.StatusOK},
	} {
		if got := postOpenCodeFixture(t, client, "http://"+listener.Addr().String()+tc.path, tc.auth); got != tc.want {
			t.Fatalf("请求 %s 返回 %d，期望 %d", tc.path, got, tc.want)
		}
	}
	if modelCalls.Load() != 1 || memberCalls.Load() != 1 || !delivered.Load() {
		t.Fatal("模型和成员权限未分离")
	}
}
