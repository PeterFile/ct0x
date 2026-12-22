package platform

import (
	"context"
	"errors"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) Quotas(ctx context.Context) (domain.QuotaReport, error) {
	return view(ctx, s, s.quotaReport)
}

func (s *Service) supportsQuota(target domain.QuotaTarget) bool {
	caps := s.registeredSpec(target.ProviderID).Capabilities
	return caps.Quota && (target.AccountID == "" || caps.Accounts)
}

func (s *Service) quotaSnapshot(r domain.Reader, provider string, account domain.ID, revision int64) (domain.AccountQuota, error) {
	target := domain.QuotaTarget{ProviderID: provider, AccountID: account}
	if !s.supportsQuota(target) {
		return domain.AccountQuota{QuotaTarget: target, AuthRevision: revision, Status: "unsupported"}, nil
	}
	q, err := r.AccountQuota(provider, account, revision)
	if errors.Is(err, domain.NotFound) {
		return domain.AccountQuota{QuotaTarget: target, AuthRevision: revision, Status: "unknown"}, nil
	}
	return q, err
}

func (s *Service) quotaReport(r domain.Reader) (domain.QuotaReport, error) {
	at := now()
	settings, err := r.QuotaSettings()
	out := domain.QuotaReport{QuotaSettings: settings, Items: []domain.QuotaItem{}, Alerts: []domain.QuotaAlert{}}
	if err != nil {
		return out, err
	}
	accounts, err := r.ProviderAccounts()
	if err != nil {
		return out, err
	}
	if catalog, ok := s.provider.(domain.DriverCatalog); ok {
		defaults := map[string]bool{}
		for _, a := range accounts {
			if a.Default {
				defaults[a.ProviderID] = true
			}
		}
		for _, spec := range catalog.Specs() {
			if spec.Capabilities.Accounts || spec.Capabilities.Quota {
				accounts = append(accounts, domain.ProviderAccount{ProviderID: spec.ID, Default: !defaults[spec.ID]})
			}
		}
	}
	for _, a := range accounts {
		q, err := s.quotaSnapshot(r, a.ProviderID, a.ID, a.AuthRevision)
		if err != nil {
			return out, err
		}
		if q.Windows == nil {
			q.Windows = []domain.QuotaWindow{}
		}
		item := domain.QuotaItem{AccountQuota: q, Label: a.Label, Default: a.Default, Paused: a.Paused, Stale: !q.UpdatedAt.IsZero() && !q.Fresh(at)}
		out.Items = append(out.Items, item)
		if settings.Monitoring && !a.Paused && q.Fresh(at) {
			for _, alert := range q.Alerts {
				if !alert.Dismissed && (alert.ResetsAt == nil || at.Before(*alert.ResetsAt)) && (alert.Threshold == settings.Threshold || alert.Threshold >= 95) {
					out.Alerts = append(out.Alerts, alert)
				}
			}
		}
	}
	return out, nil
}

func (s *Service) SetQuotaSettings(ctx context.Context, settings domain.QuotaSettings, m domain.Mutation) (domain.QuotaReport, error) {
	if settings.Threshold < 1 || settings.Threshold > 94 {
		return domain.QuotaReport{}, domain.Problem{Code: domain.Invalid, Message: "提醒阈值必须在 1% 到 94% 之间"}
	}
	_, err := mutate(ctx, s, "quota_settings", domain.LocalUser, domain.LocalUser, m, func(tx domain.Transaction, events *[]domain.Event) (struct{}, error) {
		if err := tx.SaveQuotaSettings(settings); err != nil {
			return struct{}{}, err
		}
		if settings.Monitoring {
			report, err := s.quotaReport(tx)
			if err != nil {
				return struct{}{}, err
			}
			for _, item := range report.Items {
				if item.Paused || !item.Fresh(now()) {
					continue
				}
				item.Alerts = quotaAlerts(item.AccountQuota, item.Alerts, settings.Threshold)
				if err := tx.SaveAccountQuota(item.AccountQuota); err != nil {
					return struct{}{}, err
				}
			}
		}
		emit(events, domain.EventProvider, domain.Scope{}, "")
		return struct{}{}, nil
	})
	if err != nil {
		return domain.QuotaReport{}, err
	}
	return s.Quotas(ctx)
}

func (s *Service) DismissQuotaAlert(ctx context.Context, id domain.ID, m domain.Mutation) (domain.QuotaReport, error) {
	if id == "" {
		return domain.QuotaReport{}, domain.Invalid
	}
	_, err := mutate(ctx, s, "dismiss_quota_alert", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (struct{}, error) {
		report, err := s.quotaReport(tx)
		if err != nil {
			return struct{}{}, err
		}
		for _, item := range report.Items {
			for i, a := range item.Alerts {
				if a.ID == id {
					item.Alerts[i].Dismissed = true
					emit(events, domain.EventProvider, domain.Scope{}, domain.ID(item.ProviderID))
					return struct{}{}, tx.SaveAccountQuota(item.AccountQuota)
				}
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		return domain.QuotaReport{}, err
	}
	return s.Quotas(ctx)
}

func quotaAlerts(q domain.AccountQuota, prior []domain.QuotaAlert, threshold int) []domain.QuotaAlert {
	var alerts []domain.QuotaAlert
	for _, w := range q.Windows {
		if w.ResetsAt != nil && !q.UpdatedAt.Before(*w.ResetsAt) {
			continue
		}
		level := 0
		for _, step := range []int{threshold, 95, 100} {
			if w.UsedPercent >= float64(step) {
				level = step
			}
		}
		var existing domain.QuotaAlert
		for _, a := range prior {
			if a.Key != w.Key || a.Threshold < 95 && a.Threshold != threshold {
				continue
			}
			if a.ResetsAt != nil && !q.UpdatedAt.Before(*a.ResetsAt) {
				continue
			}
			if a.ResetsAt == nil && w.Minutes > 0 && q.UpdatedAt.Sub(a.CreatedAt) >= time.Duration(w.Minutes)*time.Minute {
				continue
			}
			existing = a
			break
		}
		if existing.ID != "" && existing.Threshold >= level {
			existing.UsedPercent = w.UsedPercent
			if existing.Threshold > level {
				existing.Dismissed = true
			}
			if w.ResetsAt != nil {
				existing.ResetsAt = w.ResetsAt
			}
			alerts = append(alerts, existing)
		} else if level > 0 {
			alerts = append(alerts, domain.QuotaAlert{QuotaTarget: q.QuotaTarget, ID: newID(), Key: w.Key, Threshold: level, UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt, CreatedAt: q.UpdatedAt})
		}
	}
	return alerts
}
