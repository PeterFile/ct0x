package platform

import (
	"context"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func (s *Service) Usage(ctx context.Context, query domain.UsageQuery) (domain.UsageReport, error) {
	ledger, err := usage.NewLedger(query)
	if err != nil {
		return domain.UsageReport{}, err
	}
	if err := s.read(ctx, func(r domain.Reader) error {
		if query.Summary != "" {
			sources, err := r.UsageSummarySources(query)
			if err != nil {
				return err
			}
			ledger.SetSummarySources(sources)
		}
		return r.UsageReceipts(query, ledger.Record)
	}); err != nil {
		return domain.UsageReport{}, err
	}
	report := ledger.Report()
	if query.Summary == domain.UsageByModel {
		models := report.Rankings["model"]
		for i := range models {
			models[i].ProviderName = s.registeredSpec(models[i].ProviderID).DisplayName
		}
	}
	return report, nil
}
