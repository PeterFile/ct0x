package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func claudeQuotaFixture(t *testing.T) (*DriverRegistry, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "named")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"synthetic"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "claude")
	script := `#!/bin/sh
set -eu
[ "$HOME" = "$CLAUDE_CONFIG_DIR" ]
[ "$HOME" != "$PWD" ]
[ "$ANTHROPIC_BASE_URL" = "https://api.anthropic.com" ]
[ -z "${CLAUDE_CODE_OAUTH_TOKEN-}${ANTHROPIC_AUTH_TOKEN-}${ANTHROPIC_API_KEY-}" ]
IFS= read -r init
case "$init" in *'"subtype":"initialize"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"account":{"tokenSource":"oauth"}}}}'
IFS= read -r usage
case "$usage" in *'"subtype":"get_usage"'*) ;; *) exit 2 ;; esac
case "$usage" in *'"skip_behaviors":true'*) ;; *) exit 3 ;; esac
printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"other","response":{}}}'
cat "$HOME/response"
if IFS= read -r extra; then exit 4; fi
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := executableStat(bin)
	if err != nil {
		t.Fatal(err)
	}
	p := testRegistry(t, nil, dir)
	t.Cleanup(func() { p.Close() })
	entry, _ := p.lookup("claude")
	driver := entry.driver.(*claudeDriver)
	driver.beginExecutableProbe()
	driver.rememberExecutable(&executableBinding{
		selection: domain.ProviderSelection{ID: "claude", Path: bin, Version: "fixture", Transport: "stream-json", ExecutableIdentity: f.fingerprint()},
		files:     []executableFile{f},
	})
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "host-token")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "host-key")
	t.Setenv("ANTHROPIC_API_KEY", "host-api-key")
	t.Setenv("ANTHROPIC_BASE_URL", "https://example.invalid")
	return p, home
}

func writeClaudeQuotaResponse(t *testing.T, home, payload string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": "usage", "response": json.RawMessage(payload),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "response"), append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeQuotaByAccount(t *testing.T) {
	p, home := claudeQuotaFixture(t)
	writeClaudeQuotaResponse(t, home, `{"subscription_type":"pro","rate_limits_available":true,"rate_limits":{
		"five_hour":{"utilization":100,"utilization_precise":99.9,"resets_at":"2035-02-01T00:00:00Z"},
		"seven_day":{"utilization":0,"resets_at":null},
		"extra_usage":{"is_enabled":true,"monthly_limit":10000,"used_credits":1234,"currency":"USD","utilization":12.34}
	}}`)
	q, err := p.ReadQuota(t.Context(), "claude", home)
	if err != nil || q.Status != "ok" || q.Plan != "pro" || len(q.Windows) != 2 || q.Balance != nil {
		t.Fatalf("quota = %+v, %v", q, err)
	}
	short, week := q.Windows[0], q.Windows[1]
	if short.Key != "five_hour" || short.Minutes != 300 || short.UsedPercent != 100 || short.ResetsAt == nil || !short.ResetsAt.Equal(time.Date(2035, 2, 1, 0, 0, 0, 0, time.UTC)) ||
		week.Key != "seven_day" || week.Minutes != 10080 || week.UsedPercent != 0 || week.ResetsAt != nil {
		t.Fatalf("windows = %+v", q.Windows)
	}
	if x := q.ExtraUsage; x == nil || x.Limit == nil || *x.Limit != 100 || x.Used == nil || *x.Used != 12.34 || x.Unit != "USD" || x.UsedPercent == nil || *x.UsedPercent != 12.34 {
		t.Fatalf("extra usage = %+v", x)
	}
	if q, err := p.ReadQuota(t.Context(), "claude", ""); err != nil || q.Status != "unsupported" {
		t.Fatalf("host API credentials must not be used for subscriptions: %+v, %v", q, err)
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_BASE_URL"} {
		t.Setenv(name, "")
	}
	writeClaudeQuotaResponse(t, filepath.Dir(home), `{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":null},"seven_day":{"utilization":31.5}}}`)
	if q, err := p.ReadQuota(t.Context(), "claude", ""); err != nil || q.Status != "ok" || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 31.5 {
		t.Fatalf("host subscription = %+v, %v", q, err)
	}
}

func TestClaudeQuotaUnavailable(t *testing.T) {
	p, home := claudeQuotaFixture(t)
	for _, tc := range []struct {
		payload, status string
	}{
		{`{"rate_limits_available":false,"rate_limits":null}`, "unsupported"},
		{`{"rate_limits_available":true,"rate_limits":null}`, "unknown"},
		{`{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":-1},"seven_day":{"utilization":101}}}`, "unknown"},
		{`{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":null}}}`, "unknown"},
		{`{"rate_limits_available":true,"rate_limits":{"extra_usage":{"is_enabled":true,"monthly_limit":400,"used_credits":200,"utilization":50}}}`, "ok"},
	} {
		writeClaudeQuotaResponse(t, home, tc.payload)
		q, err := p.ReadQuota(t.Context(), "claude", home)
		if q.Status != tc.status || len(q.Windows) != 0 || q.Balance != nil {
			t.Fatalf("%s: quota = %+v, %v", tc.payload, q, err)
		}
		if tc.status == "ok" && (q.ExtraUsage == nil || q.ExtraUsage.Used != nil || q.ExtraUsage.Limit != nil || q.ExtraUsage.UsedPercent == nil || *q.ExtraUsage.UsedPercent != 50) {
			t.Fatalf("unknown currency = %+v", q.ExtraUsage)
		}
	}
	if q, _ := p.ReadQuota(t.Context(), "claude", "relative"); q.Status == "ok" {
		t.Fatal("invalid account must not use the host")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.ReadQuota(ctx, "claude", home); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query returned %v", err)
	}
}
