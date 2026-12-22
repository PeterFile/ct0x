package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

func TestQuotaAlertsResetIndependently(t *testing.T) {
	at := now()
	short, week := at.Add(time.Hour), at.Add(24*time.Hour)
	q := domain.AccountQuota{UpdatedAt: at, Status: "ok", Windows: []domain.QuotaWindow{
		{Key: "five_hour", Minutes: 300, ResetsAt: &short, UsedPercent: 83},
		{Key: "seven_day", Minutes: 10080, ResetsAt: &week, UsedPercent: 96},
	}}
	initial := quotaAlerts(q, nil, 80)
	if len(initial) != 2 || initial[0].Threshold != 80 || initial[1].Threshold != 95 {
		t.Fatalf("initial alerts: %+v", initial)
	}
	initial[0].Dismissed = true
	initial[1].Dismissed = true
	q.UpdatedAt = short.Add(time.Minute)
	next := short.Add(5 * time.Hour)
	q.Windows[0].ResetsAt = &next
	updated := quotaAlerts(q, initial, 80)
	if len(updated) != 2 || updated[0].Dismissed || updated[0].ID == initial[0].ID || !updated[1].Dismissed || updated[1].ID != initial[1].ID {
		t.Fatalf("reset: %+v", updated)
	}
	if q.Fresh(q.UpdatedAt.Add(11*time.Minute)) || !q.Fresh(q.UpdatedAt.Add(time.Minute)) {
		t.Fatal("snapshot expiration")
	}
}

type controlledQuota struct {
	*provider.DriverRegistry
	probe func(context.Context, string) (domain.AccountQuota, error)
}

func (c controlledQuota) ReadQuota(ctx context.Context, _ string, home string) (domain.AccountQuota, error) {
	return c.probe(ctx, home)
}

func TestQuotaDiscardLateRefresh(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entered := make(chan struct{})
	release := make(chan struct{})
	registry, err := provider.NewProductionRegistry(nil, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	probe := controlledQuota{DriverRegistry: registry, probe: func(ctx context.Context, home string) (domain.AccountQuota, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return domain.AccountQuota{}, ctx.Err()
		case <-release:
			return domain.AccountQuota{Status: "ok", Plan: "former"}, nil
		}
	}}
	s, err := New(Config{DataDir: dir}, db, probe)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, err := s.CreateProviderAccount(t.Context(), domain.ProviderAccountInput{ProviderID: "claude", Label: "账号"}, domain.Mutation{Key: "add", PayloadSHA256: hash("add")})
	if err != nil {
		t.Fatal(err)
	}
	home := domain.AccountHome(s.cfg.DataDir, a.ID)
	if err := os.WriteFile(filepath.Join(home, ".credentials.json"), []byte(`{"fixture":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.RefreshQuota(ctx, domain.QuotaTarget{ProviderID: a.ProviderID, AccountID: a.ID})
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("refresh ended early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err = s.UpdateProviderAccount(ctx, a.ID, domain.ProviderAccountUpdate{Revision: a.Revision, Reauth: true}, domain.Mutation{Key: "reauth", PayloadSHA256: hash("reauth")})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("late credential update accepted: %v", err)
	}
	report, err := s.Quotas(ctx)
	if err != nil || report.Items[0].Plan != "" || report.Items[0].AuthRevision != 2 {
		t.Fatalf("stale plan: %+v %v", report, err)
	}
}
