package provider

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"agentworkspace/internal/domain"
)

func TestManagedClaimRotation(t *testing.T) {
	p := newManagedProcesses()
	id := domain.ProcessIdentity{PID: 42, PGID: 42, BootID: "fixture", StartedAt: "start"}
	bind := func(run *processClaim) error {
		return p.bindProcess(id, run, domain.ProviderSelection{}, nil, &domain.ExecutionReceipt{})
	}
	unclaimed := newProcessClaim("")
	if err := bind(unclaimed); err != nil {
		t.Fatal(err)
	}
	if err := p.Cancel(t.Context(), id, ""); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("empty token cancelled an unclaimed process: %v", err)
	}
	p.forget(id, unclaimed)
	first, next := newProcessClaim("first"), newProcessClaim("next")
	if err := bind(first); err != nil {
		t.Fatal(err)
	}
	if err := bind(next); !errors.Is(err, domain.Conflict) {
		t.Fatalf("active process was reassigned: %v", err)
	}
	p.forget(id, first)
	interrupted := false
	next.interrupt = func(context.Context) error {
		interrupted = true
		return domain.Unavailable
	}
	if err := bind(next); err != nil {
		t.Fatal(err)
	}
	p.forget(id, first)
	if err := p.Cancel(t.Context(), id, "first"); !errors.Is(err, domain.PreconditionFailed) || interrupted {
		t.Fatalf("stale token reached the next turn: %v", err)
	}
	if err := p.Cancel(t.Context(), id, "next"); !errors.Is(err, domain.Unavailable) || !interrupted {
		t.Fatalf("current token did not reach its interrupt handler: %v", err)
	}
	p.forget(id, next)
	if err := bind(first); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := p.Close(); err != nil || !cancelRequested(first.cancel) {
			t.Fatalf("shutdown did not cancel the active turn: %v", err)
		}
	}
	if err := bind(next); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("bound a process after shutdown: %v", err)
	}
}

func TestAdapterCancellationAfterRestartChecksSandbox(t *testing.T) {
	dir := t.TempDir()
	driver := &adapterDriver{managedProcesses: newManagedProcesses(), production: &productionAdapter{root: dir}}
	w, err := startWire(t.Context(), exec.Command("/bin/sh", "-c", "read -r line || exit 0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !w.close() {
		t.Fatal("test process did not exit")
	}
	if err := driver.Cancel(t.Context(), w.identity, "claim"); err != nil {
		t.Fatalf("confirmed exit was not idempotent: %v", err)
	}
	record := sandboxProcessRecord{Process: w.identity, Worker: &domain.NativeWorkerIdentity{}}
	if err := writeSandboxProcessMarker(dir, "pty", record); err != nil {
		t.Fatal(err)
	}
	if err := driver.Cancel(t.Context(), w.identity, "claim"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("cancel accepted an unverified sandbox exit: %v", err)
	}
}
