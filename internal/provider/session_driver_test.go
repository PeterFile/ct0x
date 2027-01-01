package provider

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"agentworkspace/internal/domain"
)

type echoDriver struct {
	sessionPool[struct{}]
	binding *executableBinding
}

func (*echoDriver) Spec() DriverSpec {
	return DriverSpec{ID: "cat", DisplayName: "Echo", Transport: "lines", Capabilities: domain.DriverCapabilities{Resume: true, Direct: true, GatedLaunch: true}}
}

func (d *echoDriver) Probe(context.Context) (domain.ProviderStatus, error) {
	return domain.ProviderStatus{Install: domain.InstallPresent, Account: domain.AccountNotRequired, Path: d.binding.selection.Path, Version: "fixture", ExecutableIdentity: d.binding.selection.ExecutableIdentity}, nil
}

func (d *echoDriver) Run(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	turn, err := d.acquire(ctx, d.binding.selection, d.binding, req, emit, false)
	if err != nil {
		return r, err
	}
	defer func() { turn.finish(&r, &err); finishNativeReceipt(&r) }()
	var cmd *exec.Cmd
	if !turn.warm {
		cmd = exec.Command(d.binding.selection.Path)
		cmd.Dir = req.CWD
		turn.boundary, err = wrapBoundaryCommand(cmd, req.Boundary, boundaryLaunch{PolicyDir: req.Boundary.DataDir, ExecutableFiles: d.binding.files})
		if err != nil {
			return r, err
		}
	}
	if err = turn.open(cmd, scanWireFrames, &r); err != nil {
		return r, err
	}
	r.State, r.NativeSessionID = domain.RunUnknown, string(req.SessionID)
	if err = turn.wire.send(req.Prompt); err != nil {
		return r, err
	}
	if err = turn.wire.read(&r.Text); err != nil {
		return r, err
	}
	if err = acknowledge(&r, emit); err != nil {
		return r, err
	}
	r.State = domain.RunSucceeded
	r.Provider = modelEvidence(domain.ModelResponse)
	r.Provider.Selection = d.binding.selection
	return r, nil
}

func TestNewDriverInheritsSessionLifecycle(t *testing.T) {
	requireBoundaryOrSkip(t)
	binding := inspectExecutable("cat", canonicalPath("/bin/cat"))
	if binding == nil {
		t.Fatal("missing line fixture")
	}
	binding.selection.Transport, binding.selection.Version, binding.selection.ExecutableIdentity = "lines", "fixture", binding.identity("")
	registry := NewDriverRegistry()
	defer registry.Close()
	if err := registry.Register(&echoDriver{sessionPool: newSessionPool[struct{}](), binding: binding}); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	req := domain.RunRequest{ProviderID: "cat", CWD: work, SessionID: "chat", ClaimToken: "first", Prompt: "hello", Trust: domain.TrustedLocal, Boundary: &domain.RunBoundary{DataDir: t.TempDir(), ProjectWorkDir: work}}
	ctx := t.Context()
	emit := func(domain.ProviderEvent) error { return nil }
	first, err := registry.Run(ctx, req, emit)
	if err != nil || first.Text != "hello" || registry.ParkedSession(req, first) == nil {
		t.Fatal(first.State, err)
	}
	req.ClaimToken, req.NativeSessionID, req.Prompt = "next", first.NativeSessionID, "world"
	next, err := registry.Run(ctx, req, func(e domain.ProviderEvent) error {
		if e.Process == nil {
			return nil
		}
		if *e.Process != first.Process || !processParked(*e.Process) {
			t.Fatal("worker resumed before authorization")
		}
		parallel := req
		parallel.ClaimToken = "competing"
		if _, err := registry.Run(ctx, parallel, emit); !errors.Is(err, domain.Conflict) {
			t.Fatal("concurrent access to same session", err)
		}
		parallel.SessionID, parallel.NativeSessionID = "other", ""
		other, err := registry.Run(ctx, parallel, emit)
		if err != nil || other.Text != "world" || other.Process == first.Process {
			t.Fatal("unrelated session blocked or shared the same process", err)
		}
		return nil
	})
	if err != nil || next.Text != "world" || next.Process != first.Process || next.AcceptedAt == nil {
		t.Fatal(next.State, err)
	}
	req.ClaimToken = "refused"
	refused, err := registry.Run(ctx, req, func(domain.ProviderEvent) error { return domain.Forbidden })
	if !errors.Is(err, domain.Forbidden) || refused.AcceptedAt != nil || refused.State != domain.RunNotStarted {
		t.Fatal("rejected continuation ran", refused.State, err)
	}
	if state, err := registry.Inspect(ctx, "cat", first.Process); err != nil || state != domain.ProcessAbsent {
		t.Fatal("rejected process was retained", state, err)
	}
}
