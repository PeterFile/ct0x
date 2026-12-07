package platform_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type nativeCapabilityCall struct {
	selection domain.ProviderSelection
	finish    chan domain.NativeExecutionReadiness
}

type nativeCapabilityTestProvider struct {
	*selectionTestProvider
	started chan nativeCapabilityCall
	stop    chan struct{}
}

func (p *nativeCapabilityTestProvider) PrepareNativeCapability(ctx context.Context, selection domain.ProviderSelection) (*domain.NativeExecutionReadiness, error) {
	call := nativeCapabilityCall{selection: selection, finish: make(chan domain.NativeExecutionReadiness, 1)}
	select {
	case p.started <- call:
	case <-p.stop:
		return nil, ctx.Err()
	}
	select {
	case result := <-call.finish:
		return &result, nil
	case <-p.stop:
		return nil, ctx.Err()
	}
}

func TestNativeCapabilityPreparationKeepsNewSelection(t *testing.T) {
	initial := installedProvider
	initial.NativeExecution = &domain.NativeExecutionReadiness{Pending: true}
	base := &statusTestProvider{testProvider: &testProvider{}}
	base.selected.Store(initial)
	p := &nativeCapabilityTestProvider{
		selectionTestProvider: &selectionTestProvider{statusTestProvider: base},
		started:               make(chan nativeCapabilityCall, 2),
		stop:                  make(chan struct{}),
	}
	defer close(p.stop)
	p.probe = func(binary domain.ProviderBinary) (domain.ProviderStatus, error) {
		next := initial
		next.Path, next.Version = binary.Path, binary.Version
		next.ExecutableIdentity = "fixture-b"
		next.CheckedAt = initial.CheckedAt.Add(time.Second)
		return next, nil
	}
	s, _ := openProviderStatusService(t, t.TempDir(), p)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	nextCall := func() nativeCapabilityCall {
		t.Helper()
		select {
		case call := <-p.started:
			return call
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nativeCapabilityCall{}
		}
	}
	old := nextCall()
	if old.selection != initial.Selection() {
		t.Fatalf("startup prepared %v", old.selection)
	}
	choice := domain.ProviderBinary{Path: initial.Path, Version: initial.Version}
	selection, err := s.SelectProviderBinary(ctx, initial.ID, choice,
		domain.Mutation{Key: "prepare-native", PayloadSHA256: strings.Repeat("a", 64)})
	if err != nil || selection != choice {
		t.Fatalf("saved selection while cold work was blocked: %+v, %v", selection, err)
	}
	next := nextCall()
	if next.selection.Path != choice.Path || next.selection.ExecutableIdentity != "fixture-b" {
		t.Fatalf("prepared stale selected installation: %v", next.selection)
	}
	old.finish <- domain.NativeExecutionReadiness{Reason: "旧安装不兼容"}
	next.finish <- domain.NativeExecutionReadiness{Ready: true}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		statuses, err := s.Providers(ctx)
		if err != nil || len(statuses) != 1 {
			t.Fatalf("readiness observation: %+v, %v", statuses, err)
		}
		status := statuses[0]
		if status.Selection() != next.selection || status.NativeExecution == nil || status.NativeExecution.Reason == "旧安装不兼容" {
			t.Fatalf("published stale cold result: %+v", status)
		}
		if status.NativeExecution.Ready {
			if status.NativeExecution.Pending || status.Trust.Sandboxed() {
				t.Fatalf("capability readiness changed runtime trust: %+v", status)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("new cold result was not published")
		case <-tick.C:
		}
	}
}
