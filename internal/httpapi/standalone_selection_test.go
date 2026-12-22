package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

func TestRESTStandaloneCodexSelectionAcrossRestart(t *testing.T) {
	testRESTCodexSelectionAcrossRestart(t, false)
}

func TestRESTPackagedCodexSelectionAcrossRestart(t *testing.T) {
	testRESTCodexSelectionAcrossRestart(t, true)
}

func testRESTCodexSelectionAcrossRestart(t *testing.T, withMetadata bool) {
	t.Helper()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "empty-codex-home"))
	trace, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { trace.Close() })
	readStarts := func(t *testing.T) []string {
		t.Helper()
		if err := trace.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		var starts []string
		var buf [128]byte
		for {
			n, _, err := trace.ReadFrom(buf[:])
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return starts
			}
			if err != nil {
				t.Fatal(err)
			}
			starts = append(starts, string(buf[:n]))
		}
	}
	assertStarts := func(t *testing.T, want ...string) {
		t.Helper()
		if got := readStarts(t); !slices.Equal(got, want) {
			t.Errorf("native executable starts = %q, want %q", got, want)
		} else {
			t.Logf("native executable starts = %q", got)
		}
	}

	path := filepath.Join(root, "release", "bin", "codex")
	build := func(path, identity string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		flags := "-X main.identity=" + identity + " -X main.traceAddress=" + trace.LocalAddr().String()
		cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-ldflags", flags, "-o", path, "testdata/standalone_codex.go")
		cmd.Env = append(os.Environ(), "GOENV=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build native fixture: %v\n%s", err, out)
		}
	}
	build(path, "original")
	manifest := `{"layoutVersion":1,"version":"0.173.0","variant":"codex","target":"aarch64-apple-darwin","entrypoint":"bin/codex","pathDir":"codex-path","resourcesDir":"codex-resources"}`
	manifestPath := filepath.Join(root, "release", "codex-package.json")
	writeManifest := func() {
		t.Helper()
		if err := os.WriteFile(manifestPath, []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
	}
	wantStarts := []string{"original app-server"}
	if withMetadata {
		writeManifest()
	} else {
		wantStarts = []string{"original --version", "original app-server"}
	}
	original := filepath.Join(root, "original")
	if err := os.Link(path, original); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(root, "replacement")
	build(replacement, "replacement")
	alias := filepath.Join(root, "operator-codex")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}

	open := func(t *testing.T, configured string) (*http.Server, *provider.DriverRegistry, func()) {
		t.Helper()
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		data := filepath.Join(root, "data")
		paths := map[string]string{"pi": filepath.Join(root, "missing-pi")}
		if configured != "" {
			paths["codex"] = configured
		}
		adapter := testBuiltinRegistry(t, paths, filepath.Join(data, "providers"))
		s, err := platform.New(platform.Config{DataDir: data}, db, adapter)
		if err != nil {
			t.Fatal(err)
		}
		closeServer := sync.OnceFunc(func() {
			if err := errors.Join(s.Close(), adapter.Close(), db.Close()); err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(closeServer)
		if err := s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return serverFor(t, s, DefaultAddress), adapter, closeServer
	}
	status := func(t *testing.T, server *http.Server) domain.ProviderStatus {
		t.Helper()
		w := callHTTP(t, server, http.MethodGet, "/api/v1/providers", "", nil)
		var statuses []domain.ProviderStatus
		if err := json.Unmarshal(w.Body.Bytes(), &statuses); w.Code != http.StatusOK || err != nil {
			t.Fatalf("GET providers returned %d: %s", w.Code, w.Body)
		}
		for _, s := range statuses {
			if s.ID == "codex" {
				return s
			}
		}
		t.Fatal("GET providers omitted Codex")
		return domain.ProviderStatus{}
	}
	assertUsable := func(t *testing.T, server *http.Server) {
		t.Helper()
		s := status(t, server)
		if s.Path != path || s.Install != domain.InstallPresent || s.Version != "codex-cli 0.173.0" ||
			s.Transport != "app-server" || s.Account != domain.AccountNotRequired || !s.ObservedCapabilities.Resume {
			t.Errorf("GET providers gave Codex install=%q version=%q account=%q resume=%t evidence=%q, want verified App Server at %s", s.Install, s.Version, s.Account, s.ObservedCapabilities.Resume, s.Evidence, path)
		}
	}
	selectBinary := func(t *testing.T, server *http.Server, body, key string, want int) []byte {
		t.Helper()
		w := callHTTP(t, server, http.MethodPost, "/api/v1/providers/codex/selection", body, http.Header{"Idempotency-Key": {key}})
		if w.Code != want {
			t.Fatalf("POST selection returned %d, want %d: %s", w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	server, _, closeServer := open(t, alias)
	assertUsable(t, server)
	assertStarts(t, wantStarts...)
	selection := fmt.Sprintf(`{"path":%q,"version":"0.173.0"}`, path)
	selectBinary(t, server, fmt.Sprintf(`{"path":%q,"version":"0.173.0"}`, alias), "alias", http.StatusNotFound)
	selectBinary(t, server, fmt.Sprintf(`{"path":%q,"version":"0.173.0","content_sha256":"forged"}`, path), "forged", http.StatusBadRequest)
	receipt := selectBinary(t, server, selection, "save", http.StatusOK)
	var fields map[string]string
	if err := json.Unmarshal(receipt, &fields); err != nil || len(fields) != 2 || fields["path"] != path || fields["version"] != "0.173.0" {
		t.Fatalf("unexpected selection receipt: %s", receipt)
	}
	assertUsable(t, server)
	assertStarts(t, wantStarts...)
	closeServer()

	for _, config := range []struct{ name, flag string }{{"same_flag", alias}, {"without_flag", ""}} {
		t.Run("unchanged_"+config.name, func(t *testing.T) {
			server, _, _ := open(t, config.flag)
			assertUsable(t, server)
			assertStarts(t, wantStarts...)
		})
	}
	assertBlocked := func(t *testing.T, flag string, starts ...string) *http.Server {
		t.Helper()
		server, adapter, _ := open(t, flag)
		if s := status(t, server); s.Path != path || s.Install != domain.InstallIncompatible || s.Account != domain.AccountUnknown || s.ObservedCapabilities.Resume {
			t.Errorf("GET providers after replacement = %+v, want incompatible saved path", s)
		}
		req := domain.RunRequest{ProviderID: "codex", SessionID: "replaced", CWD: root, Prompt: "离线测试"}
		if r, err := adapter.Run(ctx, req, nil); r.State != domain.RunNotStarted || r.Process.PID != 0 || !errors.Is(err, domain.Unavailable) {
			t.Errorf("run after replacement = %+v, %v", r, err)
		}
		assertStarts(t, starts...)
		return server
	}
	if !withMetadata {
		if err := os.Link(replacement, path+".swap"); err != nil {
			t.Fatal(err)
		}
		t.Run("replacement_during_version", func(t *testing.T) {
			assertBlocked(t, alias, "original --version")
		})
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	t.Run("replacement_same_flag", func(t *testing.T) { assertBlocked(t, alias) })
	t.Run("replacement_without_flag", func(t *testing.T) { assertBlocked(t, "") })
	if !withMetadata {
		writeManifest()
	}
	t.Run("replacement_with_matching_metadata", func(t *testing.T) {
		server := assertBlocked(t, alias)
		selectBinary(t, server, selection, "reselect", http.StatusConflict)
		selectBinary(t, server, fmt.Sprintf(`{"path":%q}`, path), "drop-version", http.StatusConflict)
		assertStarts(t)
	})
	if !withMetadata {
		if err := os.Remove(manifestPath); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(original, path); err != nil {
		t.Fatal(err)
	}
	t.Run("restored_original", func(t *testing.T) {
		server, _, _ := open(t, "")
		assertUsable(t, server)
		assertStarts(t, wantStarts...)
	})
}
