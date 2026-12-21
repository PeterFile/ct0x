package platform

import (
	"context"
	"errors"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) RefreshQuota(ctx context.Context, target domain.QuotaTarget) (domain.QuotaReport, error) {
	if err := s.refreshQuota(ctx, target, false); err != nil {
		return domain.QuotaReport{}, err
	}
	return s.Quotas(ctx)
}

func (s *Service) monitorQuotas(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		report, err := s.Quotas(ctx)
		if err == nil && report.Monitoring {
			for _, item := range report.Items {
				if ctx.Err() != nil {
					return
				}
				if !item.Paused && item.ProviderID != "pi" && time.Since(item.CheckedAt) >= 5*time.Minute {
					_ = s.refreshQuota(ctx, item.QuotaTarget, true)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type quotaCheck struct {
	done chan struct{}
	err  error
}

func (s *Service) refreshQuota(ctx context.Context, target domain.QuotaTarget, background bool) (err error) {
	switch target.ProviderID {
	case "codex", "claude", "pi":
	default:
		return domain.Invalid
	}
	if len(target.AccountID) > 32 {
		return domain.Invalid
	}
	if background {
		status := s.providerStatus(target.ProviderID)
		if status.Install != domain.InstallPresent || target.AccountID == "" && status.Account != domain.AccountLoggedIn {
			return nil
		}
	}
	check := &quotaCheck{done: make(chan struct{})}
	if pending, loaded := s.quotaChecks.LoadOrStore(target, check); loaded {
		inFlight := pending.(*quotaCheck)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-inFlight.done:
			return inFlight.err
		}
	}
	defer s.quotaChecks.Delete(target)
	defer func() {
		check.err = err
		close(check.done)
	}()
	var account domain.ProviderAccount
	if err := s.read(ctx, func(r domain.Reader) error {
		if target.AccountID != "" {
			a, err := r.ProviderAccount(target.AccountID)
			if err != nil {
				return err
			}
			if a.ProviderID != target.ProviderID {
				return domain.Invalid
			}
			account = a
		}
		if background {
			v, err := r.QuotaSettings()
			if err != nil {
				return err
			}
			if !v.Monitoring || account.Paused {
				return domain.Conflict
			}
		}
		return nil
	}); err != nil {
		return err
	}
	q := s.queryQuota(ctx, target.ProviderID, account)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if target.AccountID != "" {
			a, err := tx.ProviderAccount(target.AccountID)
			if err != nil {
				return err
			}
			if a.AuthRevision != account.AuthRevision || background && a.Paused {
				return domain.PreconditionFailed
			}
		}
		v, err := tx.QuotaSettings()
		if err != nil {
			return err
		}
		if background && !v.Monitoring {
			return nil
		}
		old, err := tx.AccountQuota(target.ProviderID, target.AccountID, account.AuthRevision)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		at := now()
		q.QuotaTarget, q.AuthRevision = target, account.AuthRevision
		if q.Status == "ok" {
			q.UpdatedAt = at
			q.Alerts = quotaAlerts(q, old.Alerts, v.Threshold)
		} else {
			old.Status = q.Status
			old.QuotaTarget, old.AuthRevision = target, account.AuthRevision
			q = old
		}
		q.CheckedAt = at
		emit(events, domain.EventProvider, domain.Scope{}, domain.ID(target.ProviderID))
		return tx.SaveAccountQuota(q)
	})
}

func (s *Service) queryQuota(ctx context.Context, id string, a domain.ProviderAccount) domain.AccountQuota {
	var probe func(context.Context, string) (domain.AccountQuota, error)
	switch id {
	case "codex":
		if p, ok := s.provider.(interface {
			CodexQuota(context.Context, string) (domain.AccountQuota, error)
		}); ok {
			probe = p.CodexQuota
		}
	case "claude":
		if p, ok := s.provider.(interface {
			ClaudeQuota(context.Context, string) (domain.AccountQuota, error)
		}); ok {
			probe = p.ClaudeQuota
		}
	}
	if probe == nil {
		return domain.AccountQuota{Status: "unsupported"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	home := ""
	if a.ID != "" {
		home = domain.AccountHome(s.cfg.DataDir, a.ID)
		if home == "" || !s.accountStatus(ctx, a).AuthPresent {
			return domain.AccountQuota{Status: "login"}
		}
	}
	q, err := probe(ctx, home)
	if err != nil || ctx.Err() != nil {
		return domain.AccountQuota{Status: "unknown"}
	}
	switch q.Status {
	case "ok", "unsupported", "login":
		return q
	default:
		return domain.AccountQuota{Status: "unknown"}
	}
}
