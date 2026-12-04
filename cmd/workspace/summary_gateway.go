package main

import (
	"context"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
)

type summaryGateway struct {
	model *provider.SummaryModelClient
}

func (g summaryGateway) Summarize(ctx context.Context, request platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
	receipt := platform.SummaryModelReceipt{RequestID: request.ID}
	if request.ID == "" {
		receipt.State = domain.CompactionFailed
		return receipt, domain.Invalid
	}
	result, err := g.model.Summarize(ctx, request.Prompt)
	receipt.ProviderID, receipt.Model = result.ProviderID, result.Model
	receipt.State, receipt.Proposal, receipt.Accounting = result.State, result.Proposal, result.Accounting
	return receipt, err
}
