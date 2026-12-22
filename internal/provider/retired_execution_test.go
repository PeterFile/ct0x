package provider

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRetiredNativeExecutionRejectsVerifierAddress(t *testing.T) {
	dir := t.TempDir()
	p := New(map[string]string{"pi": "/missing/pi", "codex": "/missing/codex"}, dir)
	for _, id := range []string{"codex", "pi"} {
		req := domain.RunRequest{ProviderID: id, CWD: dir, SessionID: "fixture", MCPURL: "http://127.0.0.1:7310" + retiredMCPPath,
			MCPToken: "fixture", NativeScope: &domain.NativeExecutionScope{WorkingDir: dir, Roots: []domain.NativeExecutionRoot{{Path: dir}}}}
		for _, mode := range []domain.NetworkMode{"", domain.NetworkPublicEgress} {
			req.NetworkMode = mode
			r, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error {
				t.Fatalf("%s started with a retired endpoint", id)
				return nil
			})
			if !errors.Is(err, domain.Invalid) || r.State != domain.RunNotStarted || r.Process.PID != 0 {
				t.Fatalf("%s accepted an obsolete native request under network policy %q: %+v %v", id, mode, r, err)
			}
		}
	}
}
