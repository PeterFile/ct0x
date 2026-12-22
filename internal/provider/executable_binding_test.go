package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

type versionFixture struct{ cliBinary }

func (p *versionFixture) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	probe := &cliProbe{handshake: func(ctx context.Context, path string, binding *executableBinding, s *domain.ProviderStatus) {
		if s.Version == "" {
			out, err := exec.CommandContext(ctx, path, "--version").Output()
			if err != nil {
				return
			}
			s.Version = string(out)
		}
		s.Install, s.Account = domain.InstallPresent, domain.AccountNotRequired
	}}
	return p.probeOne(ctx, probeTimeout, probe), ctx.Err()
}

func (p *versionFixture) executeCLI(ctx context.Context, selection domain.ProviderSelection, _ *executableBinding, _ domain.RunRequest, _ func(domain.ProviderEvent) error, _ bool) (domain.ExecutionReceipt, error) {
	cmd := exec.CommandContext(ctx, selection.Path)
	if err := cmd.Run(); err != nil {
		return domain.ExecutionReceipt{}, err
	}
	return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: domain.ProcessIdentity{PID: cmd.Process.Pid}}, nil
}

func TestCLIBindingVersionPrefix(t *testing.T) {
	for _, source := range []string{"metadata", "handshake"} {
		t.Run(source, func(t *testing.T) {
			root := discoveryHome(t)
			dir := root
			if source == "metadata" {
				dir = filepath.Join(root, "node_modules", "example")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"example","version":"1.2.3","bin":"example"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(dir, "example")
			if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf 1.2.3\n"), 0700); err != nil {
				t.Fatal(err)
			}
			spec := domain.DriverSpec{ID: "example", Transport: "fixture"}
			p := versionFixture{newCLIBinary(map[string]string{"example": path}, root, spec, [3]int{1, 2, 3})}
			p.versionPrefix = "example tool "
			p.versionFromHandshake = source == "handshake"
			ctx := t.Context()
			status, err := p.Probe(ctx)
			if err != nil || status.Install != domain.InstallPresent || !status.Selection().Bound() || status.Version != "example tool 1.2.3" {
				t.Fatalf("probe = %+v, %v", status, err)
			}
			if _, err := p.BindBinary(ctx, domain.ProviderBinary{Path: path, Version: status.Version}); !errors.Is(err, domain.Conflict) {
				t.Fatalf("display version accepted as binary version: %v", err)
			}
			choice, err := p.BindBinary(ctx, domain.ProviderBinary{Path: path, Version: "1.2.3"})
			if err != nil {
				t.Fatal(err)
			}
			p.UseBinary(choice)
			pinned, err := p.Probe(ctx)
			if err != nil || pinned.Install != domain.InstallPresent || pinned.Version != status.Version || !pinned.Selection().Bound() {
				t.Fatalf("reprobe = %+v, %v", pinned, err)
			}
			req := domain.RunRequest{ProviderID: spec.ID, SessionID: "example", CWD: root, Prompt: "run"}
			r, err := p.run(ctx, req, nil, &p, false)
			if err != nil || r.State != domain.RunSucceeded || r.Provider == nil || r.Provider.Selection != pinned.Selection() {
				t.Fatalf("run = %+v, %v", r, err)
			}
		})
	}
}
