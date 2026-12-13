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
		return r.UsageReceipts(query, ledger.Record)
	}); err != nil {
		return domain.UsageReport{}, err
	}
	return ledger.Report(), nil
}
