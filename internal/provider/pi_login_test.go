package provider

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiLoginLockDoesNotGrantConfigurationWrites(t *testing.T) {
	requireBoundaryOrSkip(t)
	source, runtimeDir, work, bin := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	for _, name := range []string{"auth.json", "settings.json"} {
		if err := os.WriteFile(filepath.Join(source, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.Stat(filepath.Join(source, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bin, "fixture")
	t.Setenv("LOGIN_ROOT", source)
	script := `#!/bin/sh
set -eu
test "$TMPDIR" = "$(dirname "$PI_CODING_AGENT_DIR")/tmp"
mkdir "$TMPDIR/jiti"
echo compiled > "$TMPDIR/jiti/extension.mjs"
test "$(cat "$TMPDIR/jiti/extension.mjs")" = compiled
auth=$(readlink "$PI_CODING_AGENT_DIR/auth.json")
test "$(cat "$auth")" = '{}'
mkdir "$auth.lock"
if touch "$auth.lock/file" 2>/dev/null; then exit 11; fi
rmdir "$auth.lock"
if touch "$auth.lock" 2>/dev/null; then exit 12; fi
if mkdir "$LOGIN_ROOT/settings.json.lock" 2>/dev/null; then exit 13; fi
if mkdir "$LOGIN_ROOT/unrelated" 2>/dev/null; then exit 14; fi
if (echo replace > "$auth") 2>/dev/null; then exit 15; fi
if (echo replace > "$LOGIN_ROOT/auth.json") 2>/dev/null; then exit 16; fi
if rm "$auth" 2>/dev/null; then exit 17; fi
if mv "$auth" "$auth.other" 2>/dev/null; then exit 18; fi
if (echo replace > "$LOGIN_ROOT/settings.json") 2>/dev/null; then exit 19; fi
`
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(runtimeDir, "pi-")
	if err != nil {
		t.Fatal(err)
	}
	driver := newPiDriver(nil, runtimeDir)
	run := &piRun{dir: dir, scope: nativeScope{binary: domain.ProviderSelection{Path: exe}}}
	boundary := &domain.RunBoundary{DataDir: runtimeDir, ProjectWorkDir: work, ProtectedHomes: []string{source}}
	req := domain.RunRequest{SessionID: "login-lock", CWD: work, Boundary: boundary}
	cmd, err := driver.piCommand(run, req, piAccountBinding{source: source, model: domain.ConnectionModel{Provider: "local", Model: "fixture"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		info, err := os.Lstat(filepath.Join(run.bindingDir, "auth.json"))
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 || os.SameFile(before, info) {
			t.Fatal("运行目录持有登录文件副本或持久链接")
		}
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("登录锁或只读保护失效 %v %s", err, output)
	}
	bindingDir := run.bindingDir
	(*sessionWorker[struct{}])(run).dispose()
	after, err := os.Stat(filepath.Join(source, "auth.json"))
	if err != nil || !os.SameFile(before, after) || before.ModTime() != after.ModTime() {
		t.Fatal("登录文件被更改")
	}
	if _, err := os.Lstat(filepath.Join(source, "auth.json.lock")); !os.IsNotExist(err) {
		t.Fatal("登录锁仍在")
	}
	if bindingDir != "" {
		if _, err := os.Lstat(bindingDir); !os.IsNotExist(err) {
			t.Fatal("运行结束后仍保留绑定目录")
		}
	}
}

func TestPiPromptRejectionKeepsWriteUncertainty(t *testing.T) {
	for _, tc := range []struct{ detail, reason string }{
		{"Credential store read failed for private: EPERM: mkdir '/private/auth.json.lock'", "登录凭据"},
		{"private-request-body", "拒绝"},
	} {
		w, state, _ := questionWire(t)
		response, _ := json.Marshal(map[string]any{"type": "response", "command": "prompt", "id": "prompt", "success": false, "error": tc.detail})
		w.incoming = make(chan json.RawMessage, 1)
		w.incoming <- response
		var r domain.ExecutionReceipt
		err := runPi(w, domain.RunRequest{Prompt: "输入"}, state, &r, nil, false, nil)
		if !errors.Is(err, piRejected) || !strings.Contains(r.Reason, tc.reason) || strings.Contains(r.Reason, "private") ||
			r.State != domain.RunUnknown || r.WriteEvidence != "" || r.AcceptedAt != nil {
			t.Fatalf("拒绝回执不符 %q %s %v", r.Reason, r.State, err)
		}
	}
}
