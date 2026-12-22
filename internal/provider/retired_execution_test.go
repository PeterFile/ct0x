package provider

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func assertRetiredLaunchRejected(t *testing.T, transport domain.Provider, req domain.RunRequest) {
	t.Helper()
	receipt, err := transport.Run(t.Context(), req, func(domain.ProviderEvent) error {
		t.Fatalf("%s started a retired request", req.ProviderID)
		return nil
	})
	if !errors.Is(err, domain.Invalid) || receipt.State != domain.RunNotStarted || receipt.Process.PID != 0 {
		t.Fatalf("%s accepted a retired request under network policy %q: %+v %v", req.ProviderID, req.NetworkMode, receipt, err)
	}
}

func TestRetiredNativeExecutionRejectsVerifierAddress(t *testing.T) {
	dir := t.TempDir()
	p := testRegistry(t, map[string]string{"pi": "/missing/pi", "codex": "/missing/codex"}, dir)
	for _, id := range []string{"codex", "pi"} {
		for _, mode := range []domain.NetworkMode{"", domain.NetworkPublicEgress} {
			req := domain.RunRequest{ProviderID: id, CWD: dir, SessionID: "fixture", ClaimToken: "fixture", Prompt: "test",
				MCPToken: "fixture", NetworkMode: mode, MCPURL: "http://127.0.0.1:7310" + retiredMCPPath}
			assertRetiredLaunchRejected(t, p, req)
			req.MCPURL = "http://127.0.0.1:7310" + domain.MemberMCPPath
			if _, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil }); !errors.Is(err, domain.Unavailable) {
				t.Fatalf("%s did not reach missing executable with valid endpoint: %v", id, err)
			}
		}
	}
}
