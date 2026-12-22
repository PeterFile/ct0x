package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

type testQuotaProvider struct {
	*provider.DriverRegistry
	read func(string) (domain.AccountQuota, error)
}

func (p testQuotaProvider) ReadQuota(_ context.Context, id, home string) (domain.AccountQuota, error) {
	if id != "codex" {
		return p.DriverRegistry.ReadQuota(context.Background(), id, home)
	}
	return p.read(home)
}

func quotaItem(t *testing.T, report domain.QuotaReport, providerID string, accountID domain.ID) domain.QuotaItem {
	t.Helper()
	for _, item := range report.Items {
		if item.ProviderID == providerID && item.AccountID == accountID {
			return item
		}
	}
	t.Fatalf("missing quota for %s / %s", providerID, accountID)
	return domain.QuotaItem{}
}

func TestQuotaReportRefreshAndAlerts(t *testing.T) {
	dir := t.TempDir()
	ad := testQuotaProvider{DriverRegistry: testBuiltinRegistry(t, nil, filepath.Join(dir, "providers"))}
	t.Cleanup(func() { _ = ad.Close() })
	reset := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	var used float64
	var unavailable bool
	var lastHome string
	count := 0
	ad.read = func(home string) (domain.AccountQuota, error) {
		count++
		lastHome = home
		if unavailable {
			return domain.AccountQuota{}, errors.New("private-provider-error")
		}
		return domain.AccountQuota{Status: "ok", Plan: "Plan", Balance: &domain.QuotaBalance{Amount: 0, Unit: "credits"}, Windows: []domain.QuotaWindow{
			{Key: "five_hour", UsedPercent: used, Minutes: 300, ResetsAt: &reset},
			{Key: "seven_day", UsedPercent: 24, Minutes: 10080},
		}}, nil
	}
	var server *http.Server
	open := func() func() {
		db, err := store.Open(filepath.Join(dir, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		s, err := platform.New(platform.Config{DataDir: dir}, db, ad)
		if err != nil {
			t.Fatal(err)
		}
		server = serverFor(t, s, DefaultAddress)
		return func() {
			if err := errors.Join(s.Close(), db.Close()); err != nil {
				t.Fatal(err)
			}
		}
	}
	closeFirst := open()
	api := func(method, path, body, key string, status int) []byte {
		t.Helper()
		h := make(http.Header)
		if key != "" {
			h.Set("Idempotency-Key", key)
		}
		w := callHTTP(t, server, method, "/api/v1/me/"+path, body, h)
		if path == "quotas" && status == http.StatusOK && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("quota response must not be cached by the browser")
		}
		if w.Code != status || strings.Contains(w.Body.String(), "private-provider-error") {
			t.Fatalf("request %s %s returned %d: %s", method, path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	read := func(method, path, body, key string) domain.QuotaReport {
		t.Helper()
		var report domain.QuotaReport
		if err := json.Unmarshal(api(method, path, body, key, 200), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	get := func() domain.QuotaReport { return read("GET", "quotas", "", "") }
	refresh := func(account domain.ID) domain.QuotaReport {
		return read("POST", "quotas/refresh", `{"provider_id":"codex","account_id":"`+string(account)+`"}`, "refresh-"+string(account))
	}
	blocked := make(http.Header)
	blocked.Set("Authorization", "Bearer fixture")
	if w := callHTTP(t, server, "GET", "/api/v1/me/quotas", "", blocked); w.Code != http.StatusForbidden {
		t.Fatal("quota report was not restricted to the local user")
	}
	if r := get(); count != 0 || len(r.Items) != 3 || !r.Monitoring || r.Threshold != 80 || r.Alerts == nil || quotaItem(t, r, "pi", "").Status != "unsupported" {
		t.Fatalf("initial report: %+v", r)
	}
	api("PUT", "quotas", `{"monitoring":true,"threshold":95}`, "invalid", 400)
	api("POST", "quotas/refresh", `{"provider_id":"bad"}`, "bad", 400)
	used = 79.5
	r := refresh("")
	if initial := quotaItem(t, r, "codex", ""); len(r.Alerts) != 0 || len(initial.Windows) != 2 || initial.Balance == nil || initial.Stale || !initial.Default {
		t.Fatalf("initial usage: %+v", r)
	}
	used = 80
	r = refresh("")
	if len(r.Alerts) != 1 || r.Alerts[0].Threshold != 80 || !reset.Equal(*r.Alerts[0].ResetsAt) {
		t.Fatalf("crossing: %+v", r)
	}
	if retry := refresh(""); len(retry.Alerts) != 1 || retry.Alerts[0].ID != r.Alerts[0].ID {
		t.Fatal("duplicate warning")
	}
	dismissed := read("POST", "quotas/dismiss", `{"id":"`+string(r.Alerts[0].ID)+`"}`, "dismiss")
	if len(dismissed.Alerts) != 0 {
		t.Fatal("alert remained visible")
	}
	closeFirst()
	defer open()()
	if r = refresh(""); len(r.Alerts) != 0 {
		t.Fatal("dismissed warning reappeared after restart")
	}
	used = 98
	if r = refresh(""); len(r.Alerts) != 1 || r.Alerts[0].Threshold != 95 {
		t.Fatalf("95%% warning: %+v", r)
	}
	used = 100
	if r = refresh(""); len(r.Alerts) != 1 || r.Alerts[0].Threshold != 100 {
		t.Fatalf("exhaustion: %+v", r)
	}
	unavailable = true
	prior := quotaItem(t, r, "codex", "")
	r = refresh("")
	if stale := quotaItem(t, r, "codex", ""); !stale.Stale || stale.Status != "unknown" || !stale.UpdatedAt.Equal(prior.UpdatedAt) || len(stale.Windows) != 2 || len(r.Alerts) != 0 {
		t.Fatalf("stale report: %+v", r)
	}
	unavailable = false
	if r = read("PUT", "quotas", `{"monitoring":false,"threshold":70}`, "disable"); r.Monitoring || r.Threshold != 70 {
		t.Fatal("settings not persisted")
	}
	var a domain.ProviderAccountStatus
	if err := json.Unmarshal(api("POST", "accounts", `{"provider_id":"codex","label":"独立账号"}`, "add", 201), &a); err != nil {
		t.Fatal(err)
	}
	if named := quotaItem(t, refresh(a.ID), a.ProviderID, a.ID); named.Status != "login" || !named.UpdatedAt.IsZero() {
		t.Fatal("missing named credentials were not isolated")
	}
	home := domain.AccountHome(dir, a.ID)
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"fixture":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	used = 71
	if r = refresh(a.ID); lastHome != physical || len(r.Alerts) != 0 || quotaItem(t, r, a.ProviderID, a.ID).Status != "ok" {
		t.Fatalf("named account: %+v", r)
	}
	api("POST", "quotas/refresh", `{"provider_id":"claude","account_id":"`+string(a.ID)+`"}`, "mismatch", 400)
	api("PATCH", "accounts/"+string(a.ID), `{"revision":1,"reauth":true}`, "reauth", 200)
	if named := quotaItem(t, get(), a.ProviderID, a.ID); named.AuthRevision != 2 || len(named.Windows) != 0 {
		t.Fatal("old credential quota reused")
	}
	read("PUT", "quotas", `{"monitoring":true,"threshold":70}`, "enable")
	if r = refresh(a.ID); len(r.Alerts) != 1 || r.Alerts[0].AccountID != a.ID || r.Alerts[0].Threshold != 70 {
		t.Fatalf("custom threshold: %+v", r)
	}
	api("DELETE", "accounts/"+string(a.ID), `{"revision":2}`, "delete", 200)
	if r = get(); len(r.Items) != 3 || len(r.Alerts) != 0 {
		t.Fatal("deleted account retained")
	}
}
