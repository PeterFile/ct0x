package provider

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRetiredNativeExecutionRejectsVerifierAddress(t *testing.T) {
	dir := t.TempDir()
	p := New("/missing/pi", "/missing/codex", dir)
	for _, id := range []string{"codex", "pi"} {
		req := domain.RunRequest{ProviderID: id, CWD: dir, SessionID: "fixture", MCPURL: "http://127.0.0.1:7310/api/v1/verifier-tools/mcp",
			MCPToken: "fixture", NativeScope: &domain.NativeExecutionScope{WorkingDir: dir, Roots: []domain.NativeExecutionRoot{{Path: dir}}}}
		r, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error {
			t.Fatalf("%s started with a retired endpoint", id)
			return nil
		})
		if !errors.Is(err, domain.Invalid) || r.State != domain.RunNotStarted {
			t.Fatalf("%s accepted an obsolete native request: %+v %v", id, r, err)
		}
	}
}
