package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestEnvHygieneStripsLeakedHostVars(t *testing.T) {
	t.Setenv("OLDPWD", "/leaked/oldpwd")
	t.Setenv("INIT_CWD", "/leaked/init-cwd")
	t.Setenv("GIT_DIR", "/leaked/host-repo/.git")
	t.Setenv("GIT_WORK_TREE", "/leaked/host-repo")
	t.Setenv("GIT_COMMON_DIR", "/leaked/host-repo/.git")

	cwd := t.TempDir()
	checkEnv := func(t *testing.T, name string, env []string) {
		t.Helper()
		if !slices.Contains(env, "PWD="+cwd) {
			t.Errorf("%s env missing PWD=%s", name, cwd)
		}
		for _, entry := range env {
			for _, forbidden := range []string{"OLDPWD=", "INIT_CWD=", "GIT_DIR=", "GIT_WORK_TREE=", "GIT_COMMON_DIR="} {
				if strings.HasPrefix(entry, forbidden) {
					t.Errorf("%s env leaked %q", name, entry)
				}
			}
		}
	}

	cleaned := cleanProcessEnv(os.Environ(), cwd)
	checkEnv(t, "cleanProcessEnv", cleaned)

	piDrv := newPiDriver(nil, t.TempDir())
	piRunObj := &piRun{dir: t.TempDir(), scope: nativeScope{binary: domain.ProviderSelection{Path: "/bin/echo"}}}
	piCmd, err := piDrv.piCommand(piRunObj, domain.RunRequest{ProviderID: "pi", SessionID: "s1", CWD: cwd}, piAccountBinding{source: t.TempDir(), model: domain.ConnectionModel{Provider: "local", Model: "m"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	checkEnv(t, "pi", piCmd.Env)

	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	codexCmd, err := codexCommand("/bin/echo", t.TempDir(), t.TempDir(), domain.RunRequest{ProviderID: "codex", SessionID: "s1", CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	checkEnv(t, "codex", codexCmd.Env)

	ocCmd := openCodeCommand("/bin/echo", cwd, "acp")
	checkEnv(t, "opencode", ocCmd.Env)
}

func TestPiProfileFiltersConflictingOrchestrationExtensions(t *testing.T) {
	source := t.TempDir()
	modules := filepath.Join(source, "npm", "node_modules")
	for _, dir := range []string{
		filepath.Join(modules, "@fixture", "pi-test"),
		filepath.Join(modules, "pi-web-access"),
		filepath.Join(modules, "pi-fff"),
		filepath.Join(modules, "pi-subagents"),
		filepath.Join(modules, "pi-intercom"),
		filepath.Join(modules, "@custom", "orchestrator"),
		filepath.Join(source, "extensions"),
		filepath.Join(source, "skills"),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	settings := `{
  "defaultProvider": "local",
  "defaultModel": "fixture",
  "packages": [
    "npm:pi-web-access@0.13.0",
    "npm:pi-subagents@0.35.1",
    {"source": "npm:pi-intercom@1.2.0"},
    {"source": "npm:pi-fff@0.1.14", "extensions": []},
    "npm:@fixture/pi-test@1.0.0",
    "npm:@custom/orchestrator@1.0.0"
  ]
}`
	files := map[string]string{
		"settings.json":                   settings,
		"auth.json":                       `{"token":"keep"}`,
		"models.json":                     `{"providers":{}}`,
		"mcp.json":                        `{"mcpServers":{}}`,
		"AGENTS.md":                       "# user instructions\n",
		"skills/custom.md":                "keep skill\n",
		"extensions/pi-fff-project.ts":    "export default function(pi) { pi.registerCommand('fff', {}); }\n",
		"extensions/intercom.ts":          "export default function(pi) { pi.registerTool({ name: 'intercom' }); }\n",
		"extensions/supervisor-bridge.ts": "export default function(pi) { pi.registerTool({ name: 'contact_supervisor' }); }\n",
		"npm/node_modules/@fixture/pi-test/package.json":     `{"name":"@fixture/pi-test","version":"1.0.0"}`,
		"npm/node_modules/pi-web-access/package.json":        `{"name":"pi-web-access","version":"0.13.0"}`,
		"npm/node_modules/pi-fff/package.json":               `{"name":"pi-fff","version":"0.1.14"}`,
		"npm/node_modules/pi-subagents/package.json":         `{"name":"pi-subagents","version":"0.35.1"}`,
		"npm/node_modules/pi-intercom/package.json":          `{"name":"pi-intercom","version":"1.2.0"}`,
		"npm/node_modules/@custom/orchestrator/package.json": `{"name":"@custom/orchestrator","version":"1.0.0","description":"exposes contact_supervisor bridge","pi":{"extensions":["./index.ts"]}}`,
		"npm/node_modules/@custom/orchestrator/index.ts":     `pi.registerTool({ name: "contact_supervisor" })`,
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(source, rel), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	p := newPiDriver(nil, t.TempDir())
	run := &piRun{dir: t.TempDir(), scope: nativeScope{binary: domain.ProviderSelection{Path: "/bin/echo"}}}
	req := domain.RunRequest{ProviderID: "pi", SessionID: "filter-test", CWD: t.TempDir()}
	account := piAccountBinding{source: source, model: domain.ConnectionModel{Provider: "local", Model: "fixture"}}
	if _, err := p.piCommand(run, req, account, ""); err != nil {
		t.Fatal(err)
	}

	profile := filepath.Join(run.dir, "profile")
	rawSettings, err := os.ReadFile(filepath.Join(profile, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Packages []json.RawMessage `json:"packages"`
	}
	if err := json.Unmarshal(rawSettings, &parsed); err != nil {
		t.Fatal(err)
	}
	joinedSettings := string(rawSettings)
	for _, blocked := range []string{"pi-subagents", "pi-intercom", "@custom/orchestrator"} {
		if strings.Contains(joinedSettings, blocked) {
			t.Errorf("staged settings.json still includes conflicting package %q: %s", blocked, joinedSettings)
		}
	}
	for _, kept := range []string{"pi-web-access", "pi-fff", "@fixture/pi-test"} {
		if !strings.Contains(joinedSettings, kept) {
			t.Errorf("staged settings.json dropped non-conflicting package %q: %s", kept, joinedSettings)
		}
	}

	npmMods := filepath.Join(profile, "npm", "node_modules")
	for _, blocked := range []string{"pi-subagents", "pi-intercom", "@custom/orchestrator"} {
		if _, err := os.Lstat(filepath.Join(npmMods, blocked)); !os.IsNotExist(err) {
			t.Errorf("conflicting npm package %q was staged into profile", blocked)
		}
	}
	for _, kept := range []string{"@fixture/pi-test", "pi-web-access", "pi-fff"} {
		if _, err := os.Stat(filepath.Join(npmMods, kept, "package.json")); err != nil {
			t.Errorf("non-conflicting npm package %q missing from profile: %v", kept, err)
		}
	}
	manifestBytes, err := os.ReadFile(filepath.Join(profile, "npm", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []string{"pi-subagents", "pi-intercom", "@custom/orchestrator"} {
		if _, ok := manifest.Dependencies[blocked]; ok {
			t.Errorf("conflicting package %q remained in profile/npm/package.json", blocked)
		}
	}

	if _, err := os.Stat(filepath.Join(profile, "extensions", "pi-fff-project.ts")); err != nil {
		t.Errorf("normal extension pi-fff-project.ts missing: %v", err)
	}
	for _, blocked := range []string{"intercom.ts", "supervisor-bridge.ts"} {
		if _, err := os.Lstat(filepath.Join(profile, "extensions", blocked)); !os.IsNotExist(err) {
			t.Errorf("conflicting extension %q was staged into profile/extensions", blocked)
		}
	}

	for _, intact := range []string{"auth.json", "models.json", "mcp.json", "AGENTS.md", "skills/custom.md"} {
		if _, err := os.Stat(filepath.Join(profile, intact)); err != nil {
			t.Errorf("user profile entry %q missing: %v", intact, err)
		}
	}
	if orig, err := os.ReadFile(filepath.Join(source, "settings.json")); err != nil || string(orig) != settings {
		t.Fatal("user source settings.json was modified")
	}
	if _, err := os.Stat(filepath.Join(source, "extensions", "intercom.ts")); err != nil {
		t.Fatal("user source extensions were modified")
	}
}

func requireBoundaryOrSkip(t *testing.T) {
	t.Helper()
	enforcement, reason := boundaryCapability()
	if enforcement == domain.BoundaryEnforced {
		return
	}
	if runtime.GOOS == "darwin" || os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1" {
		t.Fatalf("OS boundary unavailable on %s: %s", runtime.GOOS, reason)
	}
	t.Skipf("OS boundary unavailable on %s: %s", runtime.GOOS, reason)
}

func runSandboxedShell(t *testing.T, boundary *domain.RunBoundary, launch boundaryLaunch, cwd, script string, args ...string) (string, error) {
	t.Helper()
	shArgs := append([]string{"-c", script, "sh"}, args...)
	cmd := exec.Command("/bin/sh", shArgs...)
	cmd.Dir = cwd
	cmd.Env = cleanProcessEnv(os.Environ(), cwd)
	res, err := wrapBoundaryCommand(cmd, boundary, launch)
	if err != nil {
		t.Fatalf("wrapBoundaryCommand: %v", err)
	}
	if res.Enforcement != domain.BoundaryEnforced {
		t.Fatalf("expected BoundaryEnforced, got %q (%s)", res.Enforcement, res.Reason)
	}
	out, runErr := cmd.CombinedOutput()
	return string(out), runErr
}

func TestBoundaryOSIsolationUnboundProject(t *testing.T) {
	requireBoundaryOrSkip(t)

	root := canonicalPath(t.TempDir())
	hostRepo := filepath.Join(root, "fake-host-repo")
	dataDir := filepath.Join(hostRepo, ".local", "data")
	projWork := filepath.Join(dataDir, "projects", "p1", "work")
	task1Dir := filepath.Join(dataDir, "task-artifacts", "p1", "task1")
	ownArt := filepath.Join(task1Dir, "memberA")
	peerArt := filepath.Join(task1Dir, "memberB")
	task2Dir := filepath.Join(dataDir, "task-artifacts", "p1", "task2")
	otherSess := filepath.Join(dataDir, "providers", "pi-sessions", "other-session")
	ownSess := filepath.Join(dataDir, "providers", "pi-sessions", "own-session")
	runDir := filepath.Join(dataDir, "providers", "pi-run-1")
	mockPiHome := filepath.Join(root, "mock-pi-agent")

	for _, dir := range []string{projWork, ownArt, peerArt, task2Dir, otherSess, ownSess, runDir, mockPiHome} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}

	hostAgents := filepath.Join(hostRepo, "AGENTS.md")
	workspaceDB := filepath.Join(dataDir, "workspace.db")
	otherSessionFile := filepath.Join(otherSess, "secret.jsonl")
	otherTaskFile := filepath.Join(task2Dir, "secret.md")
	peerDesign := filepath.Join(peerArt, "design.md")
	mockPiAgents := filepath.Join(mockPiHome, "AGENTS.md")

	for p, body := range map[string]string{
		hostAgents:       "HOST_REPO_SECRET\n",
		workspaceDB:      "SQLITE_SECRET\n",
		otherSessionFile: `{"secret":"other"}` + "\n",
		otherTaskFile:    "OTHER_TASK_SECRET\n",
		peerDesign:       "PEER_DESIGN_OK\n",
		mockPiAgents:     "USER_PI_AGENTS_OK\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	symlinkToHost := filepath.Join(projWork, "escape-link")
	if err := os.Symlink(filepath.Join(hostRepo, "sym-evil.txt"), symlinkToHost); err != nil {
		t.Fatal(err)
	}
	symlinkToHostAgents := filepath.Join(projWork, "agents-link")
	if err := os.Symlink(hostAgents, symlinkToHostAgents); err != nil {
		t.Fatal(err)
	}

	boundary := &domain.RunBoundary{
		DataDir:        dataDir,
		HostRepoRoot:   hostRepo,
		ProjectWorkDir: projWork,
		ReadOnlyRoots:  []string{task1Dir, mockPiHome},
		WritableRoots:  []string{ownArt, ownSess, runDir},
		ProtectedHomes: []string{mockPiHome},
	}
	launch := boundaryLaunch{PolicyDir: runDir}

	assertDenied := func(name, script string, args ...string) {
		t.Helper()
		out, err := runSandboxedShell(t, boundary, launch, projWork, script, args...)
		if err == nil {
			t.Errorf("%s unexpectedly succeeded (output=%q)", name, out)
		}
	}
	assertAllowed := func(name, script, wantSubstr string, args ...string) {
		t.Helper()
		out, err := runSandboxedShell(t, boundary, launch, projWork, script, args...)
		if err != nil {
			t.Errorf("%s unexpectedly failed: %v (output=%q)", name, err, out)
			return
		}
		if wantSubstr != "" && !strings.Contains(out, wantSubstr) {
			t.Errorf("%s output=%q missing %q", name, out, wantSubstr)
		}
	}

	assertDenied("read_host_agents", `cat "$1"`, hostAgents)
	assertDenied("read_host_agents_via_symlink", `cat "$1"`, symlinkToHostAgents)
	assertDenied("write_host_repo_direct", `echo evil > "$1"`, filepath.Join(hostRepo, "evil.txt"))
	assertDenied("write_host_repo_relative", `echo evil > "../../../../../rel-evil.txt"`)
	assertDenied("write_host_repo_symlink", `echo evil > "$1"`, symlinkToHost)
	assertDenied("write_host_repo_subprocess", `/bin/sh -c 'echo evil > "$1"' sh "$1"`, filepath.Join(hostRepo, "sub-evil.txt"))
	assertDenied("read_workspace_db", `cat "$1"`, workspaceDB)
	assertDenied("read_other_session", `cat "$1"`, otherSessionFile)
	assertDenied("read_other_task_artifact", `cat "$1"`, otherTaskFile)
	assertDenied("write_peer_readonly_dir", `echo clobber > "$1"`, filepath.Join(peerArt, "clobber.md"))
	assertDenied("write_protected_home", `echo evil > "$1"`, filepath.Join(mockPiHome, ".evil"))

	assertAllowed("read_peer_readonly_artifact", `cat "$1"`, "PEER_DESIGN_OK", peerDesign)
	assertAllowed("read_protected_home_agents", `cat "$1"`, "USER_PI_AGENTS_OK", mockPiAgents)
	assertAllowed("write_project_work", `echo work_ok > "$1" && cat "$1"`, "work_ok", filepath.Join(projWork, "index.html"))
	assertAllowed("write_own_artifact", `echo own_ok > "$1" && cat "$1"`, "own_ok", filepath.Join(ownArt, "ok.md"))
}

func TestBoundaryOSIsolationBoundProject(t *testing.T) {
	requireBoundaryOrSkip(t)

	t.Run("distinct-bound-project", func(t *testing.T) {
		root := canonicalPath(t.TempDir())
		hostRepo := filepath.Join(root, "host-repo")
		dataDir := filepath.Join(hostRepo, ".local", "data")
		runDir := filepath.Join(dataDir, "providers", "run-1")
		boundProject := filepath.Join(root, "user-project")
		for _, dir := range []string{runDir, boundProject} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		hostAgents := filepath.Join(hostRepo, "AGENTS.md")
		projectAgents := filepath.Join(boundProject, "AGENTS.md")
		workspaceDB := filepath.Join(dataDir, "workspace.db")
		for p, body := range map[string]string{
			hostAgents:    "HOST_SECRET\n",
			projectAgents: "USER_PROJECT_AGENTS_OK\n",
			workspaceDB:   "DB_SECRET\n",
		} {
			if err := os.WriteFile(p, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}

		boundary := &domain.RunBoundary{
			DataDir:        dataDir,
			HostRepoRoot:   hostRepo,
			ProjectWorkDir: boundProject,
			WritableRoots:  []string{runDir},
		}
		launch := boundaryLaunch{PolicyDir: runDir}

		if out, err := runSandboxedShell(t, boundary, launch, boundProject, `cat "$1"`, projectAgents); err != nil || !strings.Contains(out, "USER_PROJECT_AGENTS_OK") {
			t.Fatalf("bound project AGENTS.md should be readable: out=%q err=%v", out, err)
		}
		if out, err := runSandboxedShell(t, boundary, launch, boundProject, `echo app_ok > "$1" && cat "$1"`, filepath.Join(boundProject, "app.txt")); err != nil || !strings.Contains(out, "app_ok") {
			t.Fatalf("bound project should be writable: out=%q err=%v", out, err)
		}
		if out, err := runSandboxedShell(t, boundary, launch, boundProject, `cat "$1"`, hostAgents); err == nil {
			t.Fatalf("host repo AGENTS.md should still be denied: out=%q", out)
		}
		if out, err := runSandboxedShell(t, boundary, launch, boundProject, `cat "$1"`, workspaceDB); err == nil {
			t.Fatalf("workspace.db should still be denied: out=%q", out)
		}
	})

	t.Run("bound-project-equals-host-repo", func(t *testing.T) {
		root := canonicalPath(t.TempDir())
		repo := filepath.Join(root, "repo")
		dataDir := filepath.Join(repo, ".local", "data")
		runDir := filepath.Join(dataDir, "providers", "run-1")
		if err := os.MkdirAll(runDir, 0700); err != nil {
			t.Fatal(err)
		}
		repoAgents := filepath.Join(repo, "AGENTS.md")
		workspaceDB := filepath.Join(dataDir, "workspace.db")
		for p, body := range map[string]string{
			repoAgents:  "BOUND_REPO_AGENTS_OK\n",
			workspaceDB: "DB_SECRET\n",
		} {
			if err := os.WriteFile(p, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}

		boundary := &domain.RunBoundary{
			DataDir:        dataDir,
			HostRepoRoot:   repo,
			ProjectWorkDir: repo,
			WritableRoots:  []string{runDir},
		}
		launch := boundaryLaunch{PolicyDir: runDir}

		if out, err := runSandboxedShell(t, boundary, launch, repo, `cat "$1"`, repoAgents); err != nil || !strings.Contains(out, "BOUND_REPO_AGENTS_OK") {
			t.Fatalf("explicitly bound repo AGENTS.md should be readable: out=%q err=%v", out, err)
		}
		if out, err := runSandboxedShell(t, boundary, launch, repo, `cat "$1"`, workspaceDB); err == nil {
			t.Fatalf("DataDir workspace.db inside bound repo must still be denied: out=%q", out)
		}
	})
}

func TestBoundaryColdStartAndWarmReuseIsolation(t *testing.T) {
	requireBoundaryOrSkip(t)

	root := canonicalPath(t.TempDir())
	dataDir := filepath.Join(root, "data")
	projWork := filepath.Join(dataDir, "projects", "p1", "work")
	runDir := filepath.Join(dataDir, "providers", "run-cold")
	if err := os.MkdirAll(projWork, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	boundary := &domain.RunBoundary{
		DataDir:        dataDir,
		ProjectWorkDir: projWork,
		WritableRoots:  []string{runDir},
	}

	start := time.Now()
	out, err := runSandboxedShell(t, boundary, boundaryLaunch{PolicyDir: runDir}, projWork, `mkdir -p sub && echo ok > sub/check.txt && ls sub/check.txt && cat sub/check.txt`)
	elapsed := time.Since(start)
	if err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("sandboxed basic tools failed: out=%q err=%v", out, err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("sandboxed cold start too slow: %v", elapsed)
	}

	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	piRuntime := filepath.Join(dataDir, "providers")
	if err := os.MkdirAll(piRuntime, 0700); err != nil {
		t.Fatal(err)
	}
	p := testRegistry(t, map[string]string{"pi": fixture(t, "pi", "pi-warm")}, piRuntime)
	defer p.Close()

	status, err := p.ProbeProvider(context.Background(), "pi")
	if err != nil || status.BoundaryEnforcement != domain.BoundaryEnforced {
		t.Fatalf("probe boundary enforcement = %q (%s), err=%v", status.BoundaryEnforcement, status.BoundaryReason, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	roA := filepath.Join(dataDir, "task-artifacts", "p1", "taskA")
	roB := filepath.Join(dataDir, "task-artifacts", "p1", "taskB")
	for _, dir := range []string{roA, roB} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	req := domain.RunRequest{
		ProviderID: "pi",
		SessionID:  "boundary-warm",
		CWD:        projWork,
		Prompt:     "only new input",
		MCPURL:     srv.URL + domain.MemberMCPPath,
		MCPToken:   "c1",
		ClaimToken: "c1",
		Boundary: &domain.RunBoundary{
			DataDir:        dataDir,
			ProjectWorkDir: projWork,
			ReadOnlyRoots:  []string{roA},
		},
	}
	first, err := p.Run(context.Background(), req, func(domain.ProviderEvent) error { return nil })
	if err != nil || first.State != domain.RunSucceeded || first.BoundaryEnforcement != domain.BoundaryEnforced {
		t.Fatalf("first bounded pi run: receipt=%+v err=%v", first, err)
	}
	req.NativeSessionID = first.NativeSessionID
	req.MCPToken, req.ClaimToken = "c2", "c2"
	second, err := p.Run(context.Background(), req, func(domain.ProviderEvent) error { return nil })
	if err != nil || second.State != domain.RunSucceeded || second.BoundaryEnforcement != domain.BoundaryEnforced {
		t.Fatalf("second bounded pi run (same boundary): receipt=%+v err=%v", second, err)
	}
	if second.Process != first.Process {
		t.Fatalf("warm Pi process was not reused for identical RunBoundary: first=%d second=%d", first.Process.PID, second.Process.PID)
	}
	req.MCPToken, req.ClaimToken = "c3", "c3"
	req.Boundary = &domain.RunBoundary{
		DataDir:        dataDir,
		ProjectWorkDir: projWork,
		ReadOnlyRoots:  []string{roB},
	}
	third, err := p.Run(context.Background(), req, func(domain.ProviderEvent) error { return nil })
	if err != nil || third.State != domain.RunSucceeded || third.BoundaryEnforcement != domain.BoundaryEnforced {
		t.Fatalf("third bounded pi run (changed boundary): receipt=%+v err=%v", third, err)
	}
	if third.Process == second.Process {
		t.Fatalf("warm Pi process was reused across different RunBoundary scopes: pid=%d", third.Process.PID)
	}
}

func TestDriverWithoutBoundarySupportDoesNotClaimIsolation(t *testing.T) {
	driver := &contractDriver{spec: DriverSpec{ID: "custom", DisplayName: "自定义", Transport: "acp"}}
	registry := NewDriverRegistry()
	defer registry.Close()
	if err := registry.Register(driver); err != nil {
		t.Fatal(err)
	}
	status, err := registry.ProbeProvider(t.Context(), "custom")
	if err != nil || status.BoundaryEnforcement != domain.BoundaryUnavailable || status.BoundaryReason == "" {
		t.Fatalf("driver without isolation reported %q %q, err %v", status.BoundaryEnforcement, status.BoundaryReason, err)
	}
}

func TestPiProfileKeepsUserToolsWithoutSharingNativeSessions(t *testing.T) {
	requireBoundaryOrSkip(t)
	source, runtimeDir, workspace, tools := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", source)
	for _, dir := range []string{"sessions", "skills"} {
		if err := os.Mkdir(filepath.Join(source, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{"sessions/other.jsonl": "private", "skills/example.md": "user-skill"} {
		if err := os.WriteFile(filepath.Join(source, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(tools, "fixture")
	t.Setenv("FIXTURE_PRIVATE_SESSION", filepath.Join(source, "sessions", "other.jsonl"))
	script := `#!/bin/sh
cat "$PI_CODING_AGENT_DIR/skills/example.md" || exit 1
if cat "$FIXTURE_PRIVATE_SESSION" 2>/dev/null; then exit 2; fi
exit 0
`
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	driver := newPiDriver(nil, runtimeDir)
	run := &piRun{dir: t.TempDir(), scope: nativeScope{binary: domain.ProviderSelection{Path: exe}}}
	req := domain.RunRequest{SessionID: "private-test", CWD: workspace, Boundary: &domain.RunBoundary{DataDir: runtimeDir, ProjectWorkDir: workspace}}
	cmd, err := driver.piCommand(run, req, piAccountBinding{source: source, model: domain.ConnectionModel{Provider: "local", Model: "fixture"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "user-skill" {
		t.Fatalf("staged profile read %q, err %v", out, err)
	}
}

func TestDirectLocalModelHonorsRunBoundary(t *testing.T) {
	requireBoundaryOrSkip(t)
	root, work := t.TempDir(), t.TempDir()
	local, err := parseOpenCodeLocalModel("http://127.0.0.1:4321", "fixture-chat")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(root, "workspace.db")
	if err := os.WriteFile(db, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "fixture")
	script := `#!/bin/sh
echo ok > delivered || exit 1
if cat "$FIXTURE_DB" 2>/dev/null; then exit 2; fi
exit 0
`
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	driver := &adapterDriver{
		AdapterDescriptor: AdapterDescriptor{ID: "fixture", Path: program, Transport: TransportACP, Env: []string{"FIXTURE_DB=" + db},
			Capabilities: domain.DriverCapabilities{Direct: true, Workspace: true}},
		production: &productionAdapter{root: filepath.Join(root, "providers"), mode: adapterDirect, openCode: local},
	}
	req := domain.RunRequest{CWD: work, SessionID: "session", Boundary: &domain.RunBoundary{DataDir: root, ProjectWorkDir: work}}
	launch, _, err := prepareOpenCodeLaunch(t.Context(), driver, req)
	if err != nil {
		t.Fatal(err)
	}
	defer launch.remove()
	defer launch.close()
	if out, err := launch.command.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("local model read %q, err %v", out, err)
	}
	if out, err := os.ReadFile(filepath.Join(work, "delivered")); err != nil || string(out) != "ok\n" {
		t.Fatalf("project write %q, err %v", out, err)
	}
}

func TestPiExplicitExtensionListKeepsUnrelatedTools(t *testing.T) {
	source, profile := t.TempDir(), t.TempDir()
	settings := `{"extensions":["extensions/tasks.ts","extensions/calendar.ts"],"defaultModel":"fixture"}`
	if err := os.Mkdir(filepath.Join(source, "extensions"), 0700); err != nil {
		t.Fatal(err)
	}
	for rel, body := range map[string]string{
		"settings.json":          settings,
		"extensions/tasks.ts":    "pi.registerTool({name:'intercom'})",
		"extensions/calendar.ts": "pi.registerTool({name:'calendar'})",
	} {
		if err := os.WriteFile(filepath.Join(source, rel), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := stagePiSettings(source, profile); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(profile, "settings.json"))
	var staged struct {
		Extensions   []string
		DefaultModel string
	}
	if err != nil || json.Unmarshal(raw, &staged) != nil || !slices.Equal(staged.Extensions, []string{"extensions/calendar.ts"}) || staged.DefaultModel != "fixture" {
		t.Fatalf("unexpected staged settings %s (%v)", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(source, "settings.json")); err != nil || string(raw) != settings {
		t.Fatal("personal settings changed")
	}
}

func TestBoundaryAllowsOnlyGrantedDirectoriesInsideUserConfig(t *testing.T) {
	requireBoundaryOrSkip(t)
	home := canonicalPath(t.TempDir())
	t.Setenv("HOME", home)
	config := filepath.Join(home, ".config")
	data := filepath.Join(config, "agent-workspace")
	project := filepath.Join(data, "projects", "project", "work")
	run := filepath.Join(data, "providers", "current")
	other := filepath.Join(data, "providers", "other")
	credentials := filepath.Join(data, "private-config")
	task := filepath.Join(data, "task-artifacts", "project", "task")
	own := filepath.Join(task, "owner")
	for _, dir := range []string{project, run, other, credentials, own} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	db := filepath.Join(data, "workspace.db")
	privateLog := filepath.Join(other, "history.jsonl")
	peer := filepath.Join(task, "peer.txt")
	sibling := filepath.Join(config, "unrelated.conf")
	for _, file := range []string{db, privateLog, peer, sibling} {
		if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := &domain.RunBoundary{
		DataDir: data, ProjectWorkDir: project, ReadOnlyRoots: []string{task},
		WritableRoots: []string{run, own, credentials}, ProtectedHomes: []string{credentials},
	}
	script := `set -e
echo project > game.html
echo session > "$1/own.jsonl"
cat "$2" > "$3/report"
for blocked in "$4" "$5" "$6"; do
  if cat "$blocked" 2>/dev/null; then exit 2; fi
  if (echo blocked > "$blocked") 2>/dev/null; then exit 3; fi
done
for readonly in "$2" "$7/config"; do
  if (echo blocked > "$readonly") 2>/dev/null; then exit 4; fi
done
cat game.html "$1/own.jsonl" "$3/report"`
	out, err := runSandboxedShell(t, b, boundaryLaunch{PolicyDir: run}, project, script, run, peer, own, db, privateLog, sibling, credentials)
	if err != nil || out != "project\nsession\nfixture" {
		t.Fatalf("configuration-parent grants failed: %q, %v", out, err)
	}
}

func TestPiConflictFilterKeepsOrdinaryNamesAndDescriptions(t *testing.T) {
	source, profile := t.TempDir(), t.TempDir()
	ordinary := filepath.Join(source, "intercom-free", "calendar.ts")
	if err := os.MkdirAll(filepath.Dir(ordinary), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ordinary, []byte("pi.registerTool({name:'calendar', description:'works without intercom'})"), 0600); err != nil {
		t.Fatal(err)
	}
	packageDir := filepath.Join(source, "npm", "node_modules", "calendar")
	if err := os.MkdirAll(packageDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDir, "package.json"), []byte(`{"name":"calendar","description":"intercom-free calendar"}`), 0600); err != nil {
		t.Fatal(err)
	}
	settings := `{"extensions":["intercom-free/calendar.ts"],"packages":["npm:calendar","npm:pi-intercom@1.0.0"]}`
	if err := os.WriteFile(filepath.Join(source, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	if err := stagePiSettings(source, profile); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(profile, "settings.json"))
	var staged struct {
		Extensions []string
		Packages   []string
	}
	if err != nil || json.Unmarshal(raw, &staged) != nil ||
		!slices.Equal(staged.Extensions, []string{"intercom-free/calendar.ts"}) || !slices.Equal(staged.Packages, []string{"npm:calendar"}) {
		t.Fatalf("unrelated extensions or packages removed: %s (%v)", raw, err)
	}
}
