package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPiConnectionRefusalIsRedacted(t *testing.T) {
	const refused = `{"type":"message_end","message":{"role":"assistant","stopReason":"error","provider":"test","model":"m","content":[{"type":"text","text":"private-endpoint"}],"errorMessage":"Connection error.: ECONNREFUSED: private-endpoint"}}`
	const settled = `{"type":"agent_settled","aborted":false}`
	const success = `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","provider":"test","model":"m","content":[{"type":"text","text":"已恢复"}]}}`
	for _, tc := range []struct {
		name    string
		events  []string
		state   domain.RunState
		outcome domain.ModelOutcome
	}{
		{"refused", []string{refused, refused}, domain.RunFailed, domain.ModelNetworkFailure},
		{"recovered", []string{refused, success}, domain.RunSucceeded, domain.ModelResponse},
		{"other", []string{strings.Replace(refused, "Connection error.: ECONNREFUSED:", "unrelated ECONNREFUSED:", 1)}, domain.RunFailed, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, state, _ := questionWire(t, append(tc.events, settled)...)
			var r domain.ExecutionReceipt
			err := runPi(w, domain.RunRequest{Prompt: "测试"}, state, &r, nil, false, nil)
			if err != nil || r.Provider == nil || r.State != tc.state || r.Provider.Outcome != tc.outcome || r.AcceptedAt == nil {
				t.Fatalf("state=%s outcome=%+v err=%v", r.State, r.Provider, err)
			}
			if strings.Contains(r.Reason+r.Text, "private-endpoint") || strings.Contains(r.Reason, "被拒绝") != (tc.outcome == domain.ModelNetworkFailure) {
				t.Fatal("错误信息未脱敏或错误地沿用了上一次失败")
			}
		})
	}
}

func TestPiQualifiedOverrideVerifiedByExecution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	models := `{"providers":{"openai-codex":{"models":[{"id":"group/known"},{"id":"group/denied"},{"id":"group/stale"}]}}}`
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	p := testRegistry(t, map[string]string{"pi": fixture(t, "pi", "pi-override")}, t.TempDir())
	defer p.Close()
	want := domain.ConnectionModel{Provider: "openai-codex", Model: "group/known"}
	p.ConfigureConnection("pi", want)
	if status, err := p.ProbeProvider(t.Context(), "pi"); err != nil || status.Account != domain.AccountUnknown || status.Connection.ResolvedModel.Valid() {
		t.Fatalf("standalone probe of unavailable model: model=%+v account=%s err=%v", status.Connection.ResolvedModel, status.Account, err)
	}
	p.ConfigureConnection("pi", domain.ConnectionModel{})
	status, err := p.ProbeProvider(t.Context(), "pi")
	if err != nil || status.Account != domain.AccountLoggedIn {
		t.Fatalf("probe account=%s: %v", status.Account, err)
	}
	index := slices.IndexFunc(status.Connection.Candidates, func(c domain.ModelCandidate) bool {
		return c.ConnectionModel == want
	})
	if index < 0 {
		t.Fatalf("probe omitted %v", want)
	}
	status.Connection.Candidates[index] = domain.ModelCandidate{}
	req := domain.RunRequest{ProviderID: "pi", SessionID: "override", CWD: t.TempDir(), Prompt: "only new input", Model: "openai-codex/group/known"}
	r, err := p.Run(t.Context(), req, nil)
	if err != nil || r.State != domain.RunSucceeded || r.Provider == nil || r.Provider.Connection.ResolvedModel != want || r.Text != "答复" {
		t.Fatalf("qualified model state=%s provider=%+v: %v", r.State, r.Provider, err)
	}
	t.Run("missing-thinking-level", func(t *testing.T) {
		thinking := req
		thinking.SessionID, thinking.ThinkingLevel = "override-thinking", "high"
		r, err := p.Run(t.Context(), thinking, nil)
		if !errors.Is(err, domain.PreconditionFailed) || r.State != domain.RunNotStarted || r.AcceptedAt != nil {
			t.Fatalf("unconfirmed thinking level: state=%s err=%v", r.State, err)
		}
	})
	for _, model := range []string{"group/known", "openai-codex/group/denied", "openai-codex/group/stale"} {
		req.Model = model
		r, err := p.Run(t.Context(), req, nil)
		if err == nil || r.State != domain.RunNotStarted || r.AcceptedAt != nil || r.Text != "" {
			t.Fatalf("unexpected delivery to %s: state=%s err=%v", model, r.State, err)
		}
		if model == "openai-codex/group/stale" && (!errors.Is(err, domain.PreconditionFailed) || r.Process.PID <= 1) {
			t.Fatalf("expected running model mismatch: pid=%d err=%v", r.Process.PID, err)
		}
		if model == "openai-codex/group/denied" && (!errors.Is(err, domain.PreconditionFailed) || r.Process.PID != 0) {
			t.Fatalf("account not checked before launch: pid=%d err=%v", r.Process.PID, err)
		}
	}
}

func TestPiScopedAccountAndReprobePreserveDefaultRoute(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	p := newPiDriver(map[string]string{"pi": fixture(t, "pi", "ok")}, t.TempDir())
	defer p.Close()
	p.ConfigureConnection(domain.ConnectionModel{Provider: "openai-codex", Model: "fixture"})
	probe := func() domain.ProviderStatus {
		t.Helper()
		s, err := p.Probe(t.Context())
		if err != nil || s.Account != domain.AccountLoggedIn {
			t.Fatalf("Pi probe = %+v, %v", s, err)
		}
		return s
	}
	initial := probe()
	binding, _ := p.observedExecutable()
	p.recordPiRoute(binding, nil)
	route := p.ConnectionObservation(initial)
	if route == nil {
		t.Fatal("missing initial route")
	}
	named := namedRequest(t, "pi", "other")
	if r, err := p.Run(t.Context(), named, nil); err != nil || r.State != domain.RunSucceeded {
		t.Fatalf("named account run = %+v, %v", r, err)
	}
	if err := os.WriteFile(filepath.Join(named.AccountHome, "settings.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	req := domain.RunRequest{ProviderID: "pi", SessionID: "default", CWD: t.TempDir(), Prompt: "only new input"}
	if r, err := p.Run(t.Context(), req, nil); err != nil || r.State != domain.RunSucceeded {
		t.Fatalf("default account lost after named run = %+v, %v", r, err)
	}
	if got := p.ConnectionObservation(probe()); got == nil || *got != *route {
		t.Fatal("equivalent reprobe discarded the route")
	}
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"account":"changed"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := p.Run(t.Context(), req, nil); !errors.Is(err, piConfigChanged) || r.State != domain.RunNotStarted {
		t.Fatalf("changed default credentials allowed a launch = %+v, %v", r, err)
	}
	if got := p.ConnectionObservation(probe()); got != nil {
		t.Fatal("route survived a changed default account")
	}
}

func TestPiWarmClaimRotationAndShutdown(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"pi-warm", "first tools/call,second tools/list,second tools/call,third tools/call,fourth tools/call"},
		{"pi-warm-single-use", "first tools/call,second tools/call"},
		{"pi-warm-no-ready", "first tools/call,second tools/list,second tools/call"},
		{"pi-warm-uncertain", "first tools/call,second tools/list,second tools/call"},
		{"pi-warm-control-started", "first tools/call,second tools/list"},
		{"pi-warm-stats-disconnect", "first tools/call,second tools/call"},
		{"pi-warm-stats-timeout", "first tools/call,second tools/call"},
		{"pi-warm-stats-rejected", "first tools/call,second tools/list,second tools/call"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
			var mu sync.Mutex
			expected := ""
			var received []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if expected == "" || r.Header.Get("Authorization") != "Bearer "+expected {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				body := bufio.NewScanner(r.Body)
				body.Scan()
				received = append(received, expected+" "+body.Text())
			}))
			defer srv.Close()

			root := t.TempDir()
			executable := fixture(t, "pi", tc.mode)
			p := testRegistry(t, map[string]string{"pi": executable}, root)
			run := p.Run
			compact := p.Compact
			t.Cleanup(func() {
				if err := p.Close(); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if tc.mode == "pi-warm" {
				if status, err := p.ProbeProvider(ctx, "pi"); err != nil || status.Account != domain.AccountLoggedIn {
					t.Fatalf("initial probe: %+v, %v", status, err)
				}
			}
			req := domain.RunRequest{ProviderID: "pi", SessionID: "warm-session", CWD: t.TempDir(),
				Prompt: "only new input", MCPURL: srv.URL + "/api/v1/member-tools/mcp",
				ClaimToken: "first", MCPToken: "first"}
			req.SingleUse = tc.mode == "pi-warm-single-use"
			if strings.HasPrefix(tc.mode, "pi-warm-stats-") {
				req.ContextGeneration = "context-generation"
			}
			fenced := func(claim string) {
				mu.Lock()
				expected = claim
				mu.Unlock()
			}
			assertNoBinding := func() {
				for _, pattern := range []string{"pi-binding-*/*", "pi-*/" + piBindingAck} {
					if files, err := filepath.Glob(filepath.Join(root, pattern)); err != nil || len(files) != 0 {
						t.Fatalf("inactive binding data retained: %v %v", files, err)
					}
				}
			}
			first, err := run(ctx, req, func(e domain.ProviderEvent) error {
				if e.Process != nil {
					fenced("first")
				}
				return nil
			})
			if err != nil || first.State != domain.RunSucceeded || first.Process.PID <= 1 || first.NativeSessionID == "" {
				t.Fatalf("first receipt %#v: %v", first, err)
			}
			fenced("")
			wantProcess := domain.ProcessMatching
			if tc.mode == "pi-warm-single-use" || tc.mode == "pi-warm-stats-disconnect" || tc.mode == "pi-warm-stats-timeout" {
				wantProcess = domain.ProcessAbsent
			}
			if state, err := p.Inspect(ctx, "pi", first.Process); err != nil || state != wantProcess {
				t.Fatalf("process state = %s, want %s: %v", state, wantProcess, err)
			}
			if wantProcess == domain.ProcessMatching {
				if err := p.Cancel(ctx, "pi", first.Process, "first"); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("idle claim cancel: %v", err)
				}
			}
			if req.ContextGeneration != "" && (first.ContextWindow != nil || first.AcceptedAt == nil || first.FinishedAt == nil) {
				t.Fatalf("optional stats changed the settled receipt: %#v", first)
			}
			assertNoBinding()
			if tc.mode == "pi-warm" {
				if status, err := p.ProbeProvider(ctx, "pi"); err != nil || status.Account != domain.AccountLoggedIn {
					t.Fatalf("probe before warm continuation: %+v, %v", status, err)
				}
			}

			req.NativeSessionID = first.NativeSessionID
			req.MCPToken, req.ClaimToken = "second", "second"
			var bindings []domain.ProcessIdentity
			second, err := run(ctx, req, func(e domain.ProviderEvent) error {
				if e.Process == nil {
					if e.AcceptedAt != nil && tc.mode == "pi-warm" {
						if err := p.Cancel(ctx, "pi", first.Process, "first"); !errors.Is(err, domain.PreconditionFailed) {
							t.Fatalf("late stale cancel: %v", err)
						}
						if state, err := p.Inspect(ctx, "pi", first.Process); err != nil || state != domain.ProcessMatching {
							t.Fatalf("stale cancel reached the active new claim: %s %v", state, err)
						}
					}
					return nil
				}
				bindings = append(bindings, *e.Process)
				if *e.Process == first.Process {
					if err := p.Cancel(ctx, "pi", first.Process, "first"); !errors.Is(err, domain.PreconditionFailed) {
						t.Fatalf("stale cancel: %v", err)
					}
					if fixtureMCP(req.MCPURL, "Bearer second", "early") {
						t.Fatal("new claim accepted before its fence")
					}
				} else if state, err := p.Inspect(ctx, "pi", first.Process); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("cold fallback overlapped the old process: %s %v", state, err)
				}
				fenced("second")
				return nil
			})
			assertNoBinding()

			switch tc.mode {
			case "pi-warm-single-use":
				if err != nil || second.State != domain.RunSucceeded || second.Process == first.Process ||
					second.NativeSessionID != first.NativeSessionID || len(bindings) != 1 {
					t.Fatalf("single-use continuation: receipt=%+v bindings=%+v err=%v", second, bindings, err)
				}
				if state, err := p.Inspect(ctx, "pi", second.Process); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("single-use continuation process: state=%s err=%v", state, err)
				}
				req.Prompt, req.MCPURL, req.MCPToken, req.ClaimToken = "", "", "", ""
				req.OpenQuestion = func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
					t.Error("压缩会话时不能发起成员提问")
					return domain.NativePrompt{}, domain.Forbidden
				}
				var launch domain.ProcessIdentity
				req.BindCompaction = func(event domain.ProviderEvent) error {
					launch = *event.Process
					state, err := p.Inspect(ctx, "pi", launch)
					if err != nil || state != domain.ProcessMatching || !event.Selection.Bound() {
						t.Fatalf("single-use compaction launch: state=%s selection=%+v err=%v", state, event.Selection, err)
					}
					return nil
				}
				compacted, err := compact(ctx, req)
				if err != nil || compacted.State != domain.CompactionCompleted || compacted.Process != launch ||
					compacted.Provider == nil || compacted.Provider.Selection.ID != "pi" {
					t.Fatalf("single-use native compaction: receipt=%+v err=%v", compacted, err)
				}
				if state, err := p.Inspect(ctx, "pi", launch); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("single-use compaction exit: state=%s err=%v", state, err)
				}
			case "pi-warm-control-started":
				if err == nil || second.State != domain.RunUnknown || second.Process != first.Process || second.AcceptedAt != nil ||
					second.FinishedAt != nil || len(bindings) != 1 {
					t.Fatalf("unexpected control receipt %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm-uncertain":
				if err == nil || second.State != domain.RunUnknown || second.Process != first.Process || second.AcceptedAt == nil ||
					second.FinishedAt != nil || len(bindings) != 1 {
					t.Fatalf("uncertain receipt %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm-no-ready":
				if err != nil || second.State != domain.RunSucceeded || second.Process == first.Process ||
					len(bindings) != 2 || bindings[0] != first.Process || bindings[1] != second.Process {
					t.Fatalf("missing rebind acknowledgement restarted incorrectly: %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm-stats-disconnect", "pi-warm-stats-timeout", "pi-warm-stats-rejected":
				wantWarm := tc.mode == "pi-warm-stats-rejected"
				if err != nil || second.State != domain.RunSucceeded || second.NativeSessionID != first.NativeSessionID ||
					second.FinishedAt == nil || second.ContextWindow != nil || len(bindings) != 1 || bindings[0] != second.Process ||
					(second.Process == first.Process) != wantWarm {
					t.Fatalf("optional stats affected the next turn: %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm":
				if err != nil || second.State != domain.RunSucceeded || second.Process != first.Process ||
					second.NativeSessionID != first.NativeSessionID || second.FinishedAt == nil || len(bindings) != 1 {
					t.Fatalf("warm receipt %#v, bindings %#v: %v", second, bindings, err)
				}
				req.CWD = t.TempDir()
				req.MCPToken, req.ClaimToken = "third", "third"
				third, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						if state, err := p.Inspect(ctx, "pi", second.Process); err != nil || state != domain.ProcessAbsent {
							t.Fatalf("directory change retained the old process: %s %v", state, err)
						}
						fenced("third")
					}
					return nil
				})
				if err != nil || third.State != domain.RunSucceeded || third.Process == second.Process {
					t.Fatalf("changed execution directory reused the process: %#v %v", third, err)
				}
				bindings = append(bindings, third.Process)
				req.ClaimToken, req.MCPToken = "fourth", "fourth"
				req.OpenQuestion = func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
					return domain.NativePrompt{}, domain.Forbidden
				}
				fourth, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						fenced("fourth")
					}
					return nil
				})
				if err != nil || fourth.State != domain.RunSucceeded || fourth.Process == third.Process || fourth.NativeSessionID != third.NativeSessionID {
					t.Fatalf("提问能力改变后应在同一会话启用新进程 %v %v", fourth.State, err)
				}
				bindings = append(bindings, fourth.Process)
			}
			mu.Lock()
			actual := strings.Join(received, ",")
			mu.Unlock()
			if actual != tc.want {
				t.Fatalf("ingress %s, want %s", actual, tc.want)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			assertNoBinding()
			if directories, err := filepath.Glob(filepath.Join(root, "pi-binding-*")); err != nil || len(directories) != 0 {
				t.Fatalf("binding directories retained on close: %v %v", directories, err)
			}
			for _, id := range bindings {
				if state, err := p.Inspect(ctx, "pi", id); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("process leaked after close: %s %v", state, err)
				}
			}
		})
	}
}

func TestPiProjectUsesPrivateSettings(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://localhost:3456")
	t.Setenv("NO_PROXY", "localhost")

	root, source, project := t.TempDir(), t.TempDir(), t.TempDir()
	original := []byte(`{"defaultProvider":"local","defaultModel":"fixture"}`)
	if err := os.WriteFile(filepath.Join(source, "settings.json"), original, 0600); err != nil {
		t.Fatal(err)
	}
	p := newPiDriver(nil, root)
	req := domain.RunRequest{ProviderID: "pi", SessionID: "test", CWD: project}
	account := piAccountBinding{source: source, baseURL: "http://localhost:3425/v1", model: domain.ConnectionModel{Provider: "local", Model: "fixture"}}
	run := &piRun{dir: t.TempDir(), scope: nativeScope{binary: domain.ProviderSelection{Path: "/bin/echo"}}}
	cmd, err := p.piCommand(run, req, account, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range []string{"HTTP_PROXY=", "NO_PROXY="} {
		for _, entry := range cmd.Env {
			if strings.HasPrefix(entry, pair) && entry != pair+os.Getenv(strings.TrimSuffix(pair, "=")) {
				t.Fatal("Pi 覆盖了用户代理配置")
			}
		}
	}
	profile := filepath.Join(run.dir, "profile")
	if cmd.Path != "/bin/echo" || cmd.Dir != project || !slices.Contains(cmd.Env, "PI_CODING_AGENT_DIR="+profile) {
		t.Fatal("Pi 未从项目目录加载本轮配置")
	}
	path := filepath.Join(profile, "settings.json")
	if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
		t.Fatal("没有加载原生设置")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(source, "settings.json")); err != nil || string(got) != string(original) {
		t.Fatal("修改了用户设置")
	}
}

func TestPiQuestionGuideScope(t *testing.T) {
	p := newPiDriver(nil, t.TempDir())
	defer p.Close()
	req := domain.RunRequest{ProviderID: "pi", SessionID: "test", CWD: t.TempDir(), SystemPrompt: "Keep the original instruction."}
	for _, enabled := range []bool{false, true} {
		run := &piRun{dir: t.TempDir(), questions: enabled, scope: nativeScope{binary: domain.ProviderSelection{Path: "/bin/echo"}}}
		cmd, err := p.piCommand(run, req, piAccountBinding{}, "")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(cmd.Args, "--append-system-prompt")
		if i < 0 || i+1 >= len(cmd.Args) {
			t.Fatal("Pi 未加载系统提示")
		}
		system, err := os.ReadFile(cmd.Args[i+1])
		if err != nil || !strings.HasPrefix(string(system), req.SystemPrompt) || strings.Contains(string(system), "aw_ask_user") != enabled {
			t.Fatalf("提问能力与系统提示不符，enabled=%v err=%v", enabled, err)
		}
		file, err := os.Lstat(filepath.Join(run.dir, "aw_ask_user.md"))
		if !enabled && !os.IsNotExist(err) || enabled && (err != nil || !file.Mode().IsRegular() || file.Mode().Perm() != 0400) {
			t.Fatalf("提问文件未按权限隔离，enabled=%v err=%v", enabled, err)
		}
	}
}

func TestPiProjectReusesInstalledPackages(t *testing.T) {
	source := t.TempDir()
	modules := filepath.Join(source, "npm", "node_modules")
	const pkg = "@fixture/pi-test"
	if err := os.MkdirAll(filepath.Join(modules, pkg), 0700); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{
		"settings.json":    `{"packages":["npm:@fixture/pi-test@1.0.0"]}`,
		"npm/package.json": `{"dependencies":{"@fixture/pi-test":"1.0.0"}}`,
		"npm/node_modules/@fixture/pi-test/package.json": `{"name":"@fixture/pi-test","version":"1.0.0"}`,
	} {
		if err := os.WriteFile(filepath.Join(source, path), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := newPiDriver(nil, t.TempDir())
	run := &piRun{dir: t.TempDir(), scope: nativeScope{binary: domain.ProviderSelection{Path: "/bin/echo"}}}
	req := domain.RunRequest{ProviderID: "pi", SessionID: "test", CWD: t.TempDir()}
	account := piAccountBinding{source: source, model: domain.ConnectionModel{Provider: "local", Model: "fixture"}}
	if _, err := p.piCommand(run, req, account, ""); err != nil {
		t.Fatal(err)
	}
	npm := filepath.Join(run.dir, "profile", "npm")
	installed := filepath.Join(npm, "node_modules", pkg, "package.json")
	if got, err := os.ReadFile(installed); err != nil || string(got) != `{"name":"@fixture/pi-test","version":"1.0.0"}` {
		t.Fatalf("Pi 启动时未找到已安装的扩展 %q %v", got, err)
	}
	manifest, err := os.ReadFile(filepath.Join(npm, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var local struct{ Dependencies map[string]string }
	if err := json.Unmarshal(manifest, &local); err != nil || local.Dependencies[pkg] != "file:"+filepath.Join(modules, pkg) {
		t.Fatalf("安装其他扩展时 npm 无法保留本地包 %q %v", manifest, err)
	}
	if err := os.Mkdir(filepath.Join(npm, "node_modules", "@fixture", "another"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(modules, "@fixture", "another")); !os.IsNotExist(err) {
		t.Fatal("新扩展安装到了用户目录")
	}
}

func TestPiCancelledAfterAcceptance(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	p := testRegistry(t, map[string]string{"pi": fixture(t, "pi", "pi-interrupt")}, t.TempDir())
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := domain.RunRequest{ProviderID: "pi", SessionID: "s-1", ClaimToken: "current", Prompt: "only new input", CWD: t.TempDir()}
	var id domain.ProcessIdentity
	receipt, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			id = *e.Process
		}
		if e.AcceptedAt != nil {
			if err := p.Cancel(ctx, "pi", id, "stale"); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("unexpected stale cancellation: %v", err)
			}
			return p.Cancel(ctx, "pi", id, req.ClaimToken)
		}
		return nil
	})
	if err != nil || receipt.State != domain.RunAborted || receipt.Text != "" || receipt.FinishedAt == nil || receipt.AcceptedAt == nil {
		t.Fatalf("unconfirmed cancellation: state=%s reason=%s err=%v", receipt.State, receipt.Reason, err)
	}
	if state, err := p.Inspect(ctx, "pi", id); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("remaining process: %v %v", state, err)
	}
}
