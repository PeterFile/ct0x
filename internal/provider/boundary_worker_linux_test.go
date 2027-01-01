package provider

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiWorkerWaitsForItsOwnLaunchPermit(t *testing.T) {
	requireBoundaryOrSkip(t)
	source, work, bin, data := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "auth.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bin, "fixture")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho started > marker\n"), 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(data, "pi-")
	if err != nil {
		t.Fatal(err)
	}
	driver := newPiDriver(nil, data)
	run := &piRun{dir: dir, scope: nativeScope{binary: domain.ProviderSelection{Path: exe}}}
	req := domain.RunRequest{SessionID: "declined", CWD: work, Boundary: &domain.RunBoundary{DataDir: data, ProjectWorkDir: work, ProtectedHomes: []string{source}}}
	defer (*sessionWorker[struct{}])(run).dispose()
	cmd, err := driver.piCommand(run, req, piAccountBinding{source: source, model: domain.ConnectionModel{Provider: "local", Model: "fixture"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	var id domain.ProcessIdentity
	rejected := errors.New("拒绝启动")
	w, err := startWorkerWire(t.Context(), cmd, func(e domain.ProviderEvent) error {
		id = *e.Process
		if id.PID == cmd.Process.Pid || id.PID != id.PGID || id.PID <= 1 {
			t.Error("启动许可未绑定实际的进程组长")
		}
		return rejected
	}, run.boundary.gate, scanPiFrames)
	if w != nil || !errors.Is(err, rejected) || id.PID == 0 {
		t.Fatalf("启动许可失败 %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "marker")); !os.IsNotExist(err) {
		t.Fatal("未通过许可的命令仍然执行")
	}
	if err := syscall.Kill(-id.PGID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("被拒绝的执行进程组没有退出 %v", err)
	}
}
