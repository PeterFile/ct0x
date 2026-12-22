package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const codexQuotaFixture = `#!/bin/sh
set -eu
while IFS= read -r line; do
    case "$line" in
      *'"method":"initialize"'*) echo '{"id":1,"result":{"userAgent":"test"}}';;
      *'"method":"initialized"'*) ;;
      *'"method":"account/read"'*) echo '{"id":2,"result":{"account":{"type":"chatgpt"},"requiresOpenaiAuth":true}}';;
      *'"method":"account/rateLimits/read"'*)
        test -z "${OPENAI_API_KEY:-}${CODEX_API_KEY:-}"
        test "$PWD" != "$CODEX_HOME"
        test ! -e "$CODEX_HOME/AGENTS.md"
        case "$(cat "$CODEX_HOME/auth.json")" in
            alpha) echo '{"id":3,"result":{"ordinaryUsageAllowed":false,"rateLimits":{"primary":{"usedPercent":1,"windowDurationMins":300}},"rateLimitsByLimitId":{"codex":{"planType":"plus","primary":{"usedPercent":50,"windowDurationMins":10080,"resetsAt":1800000100},"secondary":{"usedPercent":83,"windowDurationMins":300},"credits":{"balance":"9.75","hasCredits":true}},"review":{"primary":{"usedPercent":100,"windowDurationMins":300}}}}}';;
            beta) echo '{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":0,"windowDurationMins":300},"credits":{"balance":"0","hasCredits":false}}}}';;
            auxiliary) echo '{"id":3,"result":{"rateLimits":{"limitId":"review","primary":{"usedPercent":100,"windowDurationMins":300}},"rateLimitsByLimitId":{"review":{"primary":{"usedPercent":100,"windowDurationMins":300}}}}}';;
            incomplete) echo '{"id":3,"result":{"rateLimits":{"primary":{"windowDurationMins":300},"credits":{"unlimited":true,"balance":"0"}}}}';;
            unsupported) echo '{"id":3,"error":{"code":-32601,"message":"sensitive"}}';;
            error) echo '{"id":3,"error":{"code":-32000,"message":"sensitive"}}';;
            wait) sleep 20;;
            *) exit 1;;
        esac;;
      *'"method":"thread/list"'*) echo '{"id":3,"result":{"data":[]}}';;
      *) exit 1;;
    esac
done
`

func setupCodexQuota(t *testing.T) (*DriverRegistry, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", quotaFixtureHome(t, "beta"))
	t.Setenv("OPENAI_API_KEY", "host")
	t.Setenv("CODEX_API_KEY", "host")
	path := packageFixture(t, "codex", codexQuotaFixture)
	p := testRegistry(t, map[string]string{"codex": path}, t.TempDir())
	t.Cleanup(func() { _ = p.Close() })
	status, err := p.ProbeProvider(t.Context(), "codex")
	if err != nil || !status.Selection().Bound() {
		t.Fatalf("%+v, %v", status, err)
	}
	return p, path
}

func quotaFixtureHome(t *testing.T, contents string) string {
	t.Helper()
	home := canonicalPath(t.TempDir())
	for _, name := range []string{"AGENTS.md", "auth.json"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestCodexQuotaProfiles(t *testing.T) {
	p, _ := setupCodexQuota(t)
	got, err := p.ReadQuota(t.Context(), "codex", quotaFixtureHome(t, "alpha"))
	if err != nil || got.Status != "ok" || got.Plan != "plus" || got.OrdinaryUsageAllowed == nil || *got.OrdinaryUsageAllowed || got.Balance == nil || got.Balance.Amount != 9.75 || got.Balance.Unit != "credits" || len(got.Windows) != 3 {
		t.Fatalf("named quota: %+v, %v", got, err)
	}
	windows := map[string]domain.QuotaWindow{}
	for _, w := range got.Windows {
		windows[w.Key] = w
	}
	if w := windows["seven_day"]; w.Minutes != 10080 || w.UsedPercent != 50 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1800000100 {
		t.Fatalf("weekly: %+v", w)
	}
	if w := windows["five_hour"]; w.Minutes != 300 || w.UsedPercent != 83 || w.ResetsAt != nil || windows["review/five_hour"].UsedPercent != 100 {
		t.Fatalf("short windows: %+v", windows)
	}
	host, err := p.ReadQuota(t.Context(), "codex", "")
	if err != nil || host.Status != "ok" || host.OrdinaryUsageAllowed != nil || host.Balance == nil || host.Balance.Amount != 0 || len(host.Windows) != 1 || host.Windows[0].UsedPercent != 0 {
		t.Fatalf("host quota: %+v, %v", host, err)
	}
}

func TestCodexQuotaBoundaries(t *testing.T) {
	p, path := setupCodexQuota(t)
	if q, err := p.ReadQuota(t.Context(), "codex", quotaFixtureHome(t, "auxiliary")); err != nil || len(q.Windows) != 1 || q.Windows[0].Key != "review/five_hour" || q.OrdinaryUsageAllowed != nil {
		t.Fatalf("supplementary only: %+v %v", q, err)
	}
	if q, err := p.ReadQuota(t.Context(), "codex", quotaFixtureHome(t, "incomplete")); err == nil || q.Status != "unknown" || q.Balance != nil || len(q.Windows) > 0 {
		t.Fatalf("missing usage: %+v %v", q, err)
	}
	if q, err := p.ReadQuota(t.Context(), "codex", quotaFixtureHome(t, "unsupported")); err != nil || q.Status != "unsupported" {
		t.Fatalf("%+v %v", q, err)
	}
	if q, err := p.ReadQuota(t.Context(), "codex", quotaFixtureHome(t, "error")); err == nil || q.Status != "unknown" || strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("%+v %v", q, err)
	}
	home := t.TempDir()
	if err := os.Symlink(filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"), filepath.Join(home, "auth.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ReadQuota(t.Context(), "codex", home); err == nil {
		t.Fatal("named profile read host credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := p.ReadQuota(ctx, "codex", quotaFixtureHome(t, "wait")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ReadQuota(t.Context(), "codex", ""); !errors.Is(err, executableChanged) {
		t.Fatal("unverified binary accepted")
	}
}

func TestCodexQuotaInstalledLoggedOut(t *testing.T) {
	path := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if path == "" {
		t.Skip("需要已安装的 Codex")
	}
	home := canonicalPath(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CODEX_API_KEY", "")
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(routeControlConfig), 0600); err != nil {
		t.Fatal(err)
	}
	p := testRegistry(t, map[string]string{"codex": path}, t.TempDir())
	defer p.Close()
	if status, err := p.ProbeProvider(t.Context(), "codex"); err != nil || !status.Selection().Bound() {
		t.Fatalf("probe: %+v %v", status, err)
	}
	q, err := p.ReadQuota(t.Context(), "codex", home)
	if err != nil || q.Status != "login" || len(q.Windows) != 0 || q.Balance != nil {
		t.Fatalf("%+v %v", q, err)
	}
}
