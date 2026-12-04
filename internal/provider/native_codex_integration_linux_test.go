package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestNativeCodexInstalledControllerAndWorker(t *testing.T) {
	executable := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to an installed Codex 0.172.0 binary")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	stage, err := os.MkdirTemp("/tmp", "aw-codex-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stage) })
	home := filepath.Join(stage, "host")
	dir := filepath.Join(stage, "run")
	project := filepath.Join(stage, "project")
	for _, path := range []string{home, dir, project} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(project)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	scope := &domain.NativeExecutionScope{NodeID: "local", WorkingDir: project, Roots: []domain.NativeExecutionRoot{
		{GrantID: "fixture", ResourceKey: fmt.Sprintf("workspace:%d:%d", st.Dev, st.Ino), Path: project, Writable: true},
	}}
	request := domain.RunRequest{ProviderID: "codex", CWD: project, SessionID: "fixture", NativeScope: scope}
	selection := domain.ProviderSelection{ID: "codex", Version: nativeCodexVersion, Path: executable,
		Transport: "app-server", ExecutableIdentity: "installed-test"}
	run, err := prepareNativeCodex(ctx, selection, dir, request)
	if err != nil {
		t.Fatal(err)
	}
	defer run.close()
	command := run.command()
	command.Stderr = os.Stderr
	w, err := startWire(ctx, command, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	var lease domain.NativeWorkerLease
	if err := run.start(ctx, func(e domain.ProviderEvent) error {
		if e.NativeWorker == nil || e.NativeWorker.ScopeHash != scope.Fingerprint() {
			return domain.PreconditionFailed
		}
		lease = *e.NativeWorker
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	protocol := codexProtocol{w: w, requireWorker: run.requireWorker}
	if err := protocol.initialize(); err != nil {
		t.Fatal(err)
	}
	data, err := protocol.call("environment/info", map[string]string{"environmentId": codexWorkerEnvironment}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var environment struct{ CWD string }
	if err := json.Unmarshal(data, &environment); err != nil || environment.CWD != "file://"+project {
		t.Fatalf("exec-server did not resolve the authorized project: %s; error %v", data, err)
	}
	worker := run.(*codexKernelRun).worker
	if err := worker.attestation.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := worker.attestation.Drained(ctx); err != nil {
		t.Fatal(err)
	}
	id := protocol.id
	if _, err := protocol.call("turn/start", nil, nil); !errors.Is(err, domain.Unavailable) || protocol.id != id {
		t.Fatalf("a request crossed the closed worker gate; error %v", err)
	}
	observation, err := (&Provider{}).InspectNativeWorker(ctx, lease.Worker)
	if err != nil || observation != domain.ProcessAbsent {
		t.Fatalf("stopped namespace state %q: %v", observation, err)
	}
	t.Logf("separate native controller and worker passed; Landlock ABI %d", lease.Worker.LandlockABI)
}
