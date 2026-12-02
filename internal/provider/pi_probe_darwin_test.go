package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiProbeKeepsAuthLockInScratch(t *testing.T) {
	host, scratch, runtime := t.TempDir(), t.TempDir(), t.TempDir()
	auth := filepath.Join(host, "auth.json")
	const fixtureAuth = "synthetic auth fixture"
	if err := os.WriteFile(auth, []byte(fixtureAuth), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", host)
	t.Setenv("TMPDIR", scratch)
	t.Setenv("AW_PI_PROBE_PROVIDER", "anthropic")
	t.Setenv("AW_PI_PROBE_MODEL", "claude-sonnet-4-6")
	t.Setenv("AW_PI_PROBE_RESPONSE", `{"provider":"anthropic","status":"ready","authType":"api_key"}`)
	t.Setenv("AW_PI_PROBE_EXIT", "0")

	script := fmt.Sprintf(`#!/bin/sh
auth="$PI_CODING_AGENT_DIR/auth.json"
case "$1" in
  --mode)
    if [ -L "$auth" ]; then
      auth=$(/usr/bin/readlink "$auth") || exit 11
    fi
    if /bin/mkdir "$auth.lock" 2>/dev/null; then
      /bin/rmdir "$auth.lock" || exit 12
    else
      export AW_PI_PROBE_PROVIDER=unknown AW_PI_PROBE_MODEL=unknown
    fi
    ;;
  auth)
    [ -f "$auth" ] || exit 13
    if ( : >> "$auth" ) 2>/dev/null; then exit 14; fi
    ;;
esac
exec %q -test.run '^TestPiAccountProbeFixture$' -- "$@"
`, os.Args[0])
	p := New(packageFixture(t, "pi", script), "", runtime)
	status, err := p.ProbeProvider(context.Background(), "pi")
	if err != nil {
		t.Fatal(err)
	}
	if status.Install != domain.InstallPresent || status.Account != domain.AccountLoggedIn ||
		status.Connectivity != domain.ConnectivityUnchecked || !status.Capabilities.Resume || status.Capabilities.AppendInput {
		t.Fatalf("unexpected Pi readiness: %+v", status)
	}
	data, err := os.ReadFile(auth)
	if err != nil || string(data) != fixtureAuth {
		t.Fatalf("host auth changed: %v", err)
	}
	entries, err := os.ReadDir(scratch)
	if err != nil || len(entries) != 0 {
		t.Fatalf("probe scratch not cleaned up: %v, %v", entries, err)
	}
}
