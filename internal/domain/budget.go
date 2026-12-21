package domain

import (
	"math"
	"time"
)

type BudgetScope string

const (
	WorkspaceBudget BudgetScope = "workspace"
	ProjectBudget   BudgetScope = "project"
	MemberBudget    BudgetScope = "member"
	TaskBudget      BudgetScope = "task"
)

type BudgetLimit struct {
	Scope    BudgetScope `json:"scope"`
	TargetID ID          `json:"target_id"`
	LimitUSD float64     `json:"limit_usd"`
}

type BudgetRate struct {
	Subscription        bool    `json:"subscription,omitempty"`
	ProviderID          string  `json:"provider_id"`
	Model               string  `json:"model"`
	InputUSDPerMillion  float64 `json:"input_usd_per_million"`
	OutputUSDPerMillion float64 `json:"output_usd_per_million"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
}

type BudgetConfig struct {
	Selections []ModelSelection `json:"selections,omitempty"`
	Revision   int64            `json:"revision"`
	Limits     []BudgetLimit    `json:"limits"`
	Rates      []BudgetRate     `json:"rates"`
}

type BudgetBalance struct {
	BudgetLimit
	TargetName   string  `json:"target_name"`
	ActualUSD    float64 `json:"actual_usd"`
	EstimatedUSD float64 `json:"estimated_usd"`
	ReservedUSD  float64 `json:"reserved_usd"`
	RemainingUSD float64 `json:"remaining_usd"`
}

type BudgetTarget struct {
	ID          ID     `json:"id"`
	Name        string `json:"name"`
	ProjectName string `json:"project_name,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
}

type PendingCharge struct {
	TurnID      ID        `json:"turn_id"`
	ProviderID  string    `json:"provider_id"`
	Model       string    `json:"model"`
	ReservedUSD float64   `json:"reserved_usd"`
	CreatedAt   time.Time `json:"created_at"`
}

type BudgetReport struct {
	Selections []ModelSelection `json:"selections,omitempty"`
	Revision   int64            `json:"revision"`
	Limits     []BudgetBalance  `json:"limits"`
	Rates      []BudgetRate     `json:"rates"`
	Pending    []PendingCharge  `json:"pending"`
}

type BudgetSpending struct {
	ActualMicros    int64
	EstimatedMicros int64
	ReservedMicros  int64
}

type BudgetReader interface {
	BudgetConfig() (BudgetConfig, error)
	BudgetSpending(BudgetLimit, time.Time) (BudgetSpending, error)
	BudgetTargets(BudgetScope, string) ([]BudgetTarget, error)
	BudgetTargetName(BudgetScope, ID) (string, error)
	PendingCharges() ([]PendingCharge, error)
}

type BudgetTransaction interface {
	SaveBudgetConfig(BudgetConfig) error
	ReserveBudget(Turn, BudgetRate, int64) error
	SettleBudget(ID, int64) error
}

func (rate BudgetRate) EstimateMicros(input, output int64) int64 {
	value := math.Ceil(rate.InputUSDPerMillion*float64(input) + rate.OutputUSDPerMillion*float64(output))
	if !(value > 0 && value <= 1e15) {
		return 0
	}
	return int64(value)
}
