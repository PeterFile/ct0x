package store

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBudgetReceiptSettlement(t *testing.T) {
	now := time.Now()
	rate := domain.BudgetRate{InputUSDPerMillion: 2.5, OutputUSDPerMillion: 5}
	accounting := func(basis domain.MonetaryCostBasis, complete bool) *domain.InferenceAccounting {
		return &domain.InferenceAccounting{Complete: complete, Cost: &domain.MonetaryCost{Basis: basis, Currency: "USD", Amount: "0.03"}}
	}
	for _, tt := range []struct {
		name              string
		state             domain.RunState
		receipt           *domain.ExecutionReceipt
		actual, estimated int64
		pending           bool
	}{
		{"not_started", domain.RunNotStarted, nil, 0, 0, false},
		{"crash", domain.RunFailedReconciled, nil, 0, 0, true},
		{"partial", domain.RunFailed, &domain.ExecutionReceipt{Accounting: accounting(domain.CostProviderReported, false)}, 0, 0, true},
		{"billed", domain.RunFailed, &domain.ExecutionReceipt{Accounting: accounting(domain.CostProviderReported, true)}, 30000, 0, false},
		{"CLI", domain.RunSucceeded, &domain.ExecutionReceipt{Accounting: accounting(domain.CostCLIEstimate, true)}, 0, 30000, false},
		{"subscription", domain.RunSucceeded, &domain.ExecutionReceipt{Accounting: accounting(domain.CostSubscriptionEquivalent, true)}, 0, 0, false},
		{"tokens", domain.RunSucceeded, &domain.ExecutionReceipt{State: domain.RunSucceeded, Usage: &domain.Usage{InputTokens: 2000, CacheReadTokens: 100, OutputTokens: 600}}, 0, 8000, false},
		{"unknown", domain.RunSucceeded, &domain.ExecutionReceipt{State: domain.RunSucceeded}, 0, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			charge, settled := budgetCharge(domain.Turn{State: tt.state, CreatedAt: now, Receipt: tt.receipt}, rate)
			if settled == tt.pending || charge.ActualMicros != tt.actual || charge.EstimatedMicros != tt.estimated {
				t.Fatalf("settled=%v charge=%+v", settled, charge)
			}
		})
	}
}
