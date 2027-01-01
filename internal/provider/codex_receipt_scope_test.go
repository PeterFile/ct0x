package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestCodexAppServerUsesItsOwnOriginator(t *testing.T) {
	const key = "CODEX_INTERNAL_ORIGINATOR_OVERRIDE"
	t.Setenv(key, "launcher")
	t.Setenv("CODEX_HOME", t.TempDir())
	root := t.TempDir()
	cmd, err := codexCommand("/bin/echo", t.TempDir(), root, domain.RunRequest{SessionID: "origin", CWD: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range cmd.Env {
		if strings.HasPrefix(entry, key+"=") {
			t.Fatal("app-server inherited the launcher's originator")
		}
	}
	if os.Getenv(key) != "launcher" {
		t.Fatal("launch changed the parent environment")
	}
}

func TestCodexColdSteerRequiresMatchingNativeIdentity(t *testing.T) {
	path := canonicalPath(fixture(t, "codex", "probe-steer"))
	dir := canonicalPath(t.TempDir())
	p := newCodexDriver(map[string]string{"codex": path}, dir)
	defer p.Close()
	binding := inspectExecutable("codex", path)
	if binding == nil || binding.version == "" {
		t.Fatal("unbound fixture")
	}
	binding.selection.Transport = "app-server"
	binding.selection.Version = p.versionPrefix + binding.version
	binding.selection.ExecutableIdentity = binding.identity("")
	binding.capabilities.AppendInput = true
	p.rememberExecutable(binding)
	req := domain.SteerRequest{
		SessionID: "workspace-session", ClaimToken: "test-claim", MessageID: "supplement",
		Target: domain.SteerTarget{NativeSessionID: "thread", NativeTurnID: "turn", Selection: binding.selection},
	}
	history := filepath.Join(codexHistory(dir, req.SessionID), "2026", "02", "17")
	if err := os.MkdirAll(history, 0700); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(history, "rollout-local-thread.jsonl")
	for _, tc := range []struct {
		name, origin, version, turn string
		count                       int
		want                        domain.SteerOutcome
	}{
		{"native version", "agent_workspace", binding.version, "turn", 1, domain.SteerAccepted},
		{"display version", "agent_workspace", binding.selection.Version, "turn", 1, domain.SteerUnknown},
		{"wrong version", "agent_workspace", "0.0.1", "turn", 1, domain.SteerUnknown},
		{"other source", "launcher", binding.version, "turn", 1, domain.SteerUnknown},
		{"other turn", "agent_workspace", binding.version, "unrelated", 1, domain.SteerUnknown},
		{"duplicate", "agent_workspace", binding.version, "turn", 2, domain.SteerUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]string{
				"id": "thread", "originator": tc.origin, "cli_version": tc.version,
			}})
			if err != nil {
				t.Fatal(err)
			}
			event, err := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{
				"type": "item_completed", "thread_id": "thread", "turn_id": tc.turn,
				"item": map[string]string{"type": "UserMessage", "client_id": "supplement"},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(string(header)+"\n"+strings.Repeat(string(event)+"\n", tc.count)), 0600); err != nil {
				t.Fatal(err)
			}
			if got := p.ReconcileSteer(t.Context(), req); got.Outcome != tc.want || tc.want == domain.SteerAccepted && got.NativeTurnID != "turn" {
				t.Fatalf("reconciliation = %+v, want %s", got, tc.want)
			}
		})
	}
}

func TestCodexColdProfile(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	driver := newCodexDriver(nil, root)
	defer driver.Close()
	launch := func(id domain.ID) string {
		t.Helper()
		worker := &sessionWorker[codexProtocol]{}
		worker.scope.binary.Path = "/bin/echo"
		turn := &sessionTurn[codexProtocol]{sessionWorker: worker}
		cmd, err := driver.prepareCodex(turn, domain.RunRequest{SessionID: id, CWD: root})
		if err != nil {
			t.Fatal(err)
		}
		defer worker.dispose()
		dir := worker.dir
		if !slices.Contains(cmd.Environ(), "CODEX_HOME="+dir) {
			t.Fatal("wrong CODEX_HOME")
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || filepath.Dir(dir) != root {
			t.Fatalf("unexpected profile %q: %v", dir, err)
		}
		if history, err := os.Readlink(filepath.Join(dir, "sessions")); err != nil || history != codexHistory(root, id) {
			t.Fatalf("unexpected history for %q: %s, %v", id, history, err)
		}
		return dir
	}
	const session = "private/../chat"
	first := launch(session)
	if _, err := os.Lstat(first); !os.IsNotExist(err) {
		t.Fatalf("profile survived shutdown: %v", err)
	}
	if launch(session) != first || launch("chat") == first || launch("") == launch("") {
		t.Fatal("cold launches must keep the same profile path only within a non-empty session")
	}
	if err := os.Mkdir(first, 0700); err != nil {
		t.Fatal(err)
	}
	if launch(session) == first {
		t.Fatal("used an occupied profile")
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, first); err != nil {
		t.Fatal(err)
	}
	if launch(session) == first {
		t.Fatal("used a symlink as a profile")
	}
	if target, err := os.Readlink(first); err != nil || target != home {
		t.Fatalf("replaced another profile: %v", err)
	}
}
