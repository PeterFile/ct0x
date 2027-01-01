package domain

import "time"

type UsageCostBasis string

const (
	UsageActual       UsageCostBasis = "actual"
	UsageEstimated    UsageCostBasis = "estimated"
	UsageSubscription UsageCostBasis = "subscription"
	UsageUnknown      UsageCostBasis = "unknown"
)

type UsageTokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

type UsageCall struct {
	Time  time.Time `json:"time"`
	Model string    `json:"model"`
	UsageTokens
	CacheWriteUnknown bool           `json:"cache_write_unknown,omitempty"`
	CostBasis         UsageCostBasis `json:"cost_basis"`
	CostUSD           *float64       `json:"cost_usd,omitempty"`
}

type UsageDimension string

const (
	UsageByModel UsageDimension = "model"
	UsageByAgent UsageDimension = "agent"
)

type UsageQuery struct {
	PageQuery
	Scope
	TaskID, MemberID, SessionID, RunID, AccountID ID
	Model, ProviderID                             string
	MissingModel                                  bool
	From, To                                      time.Time
	Summary                                       UsageDimension
	AgentID                                       string
	Location                                      *time.Location
}

type UsageAgent struct {
	BotID ID
	Name  string
}

type UsageCompletion struct {
	MemberID ID
	TurnID   ID
}

type UsageSummarySources struct {
	Agents      map[ID]UsageAgent
	Completions []UsageCompletion
}

type UsageSource struct {
	DirectChatID ID `json:"direct_chat_id,omitempty"`
	BotID        ID `json:"bot_id,omitempty"`
	Scope
	ProjectName    string `json:"project_name"`
	ChannelName    string `json:"channel_name"`
	TaskID         ID     `json:"task_id,omitempty"`
	TaskTitle      string `json:"task_title,omitempty"`
	MemberID       ID     `json:"member_id"`
	MemberName     string `json:"member_name"`
	SessionID      ID     `json:"session_id"`
	RunID          ID     `json:"run_id,omitempty"`
	MessageID      ID     `json:"message_id,omitempty"`
	ReplyMessageID ID     `json:"reply_message_id,omitempty"`
	ProviderID     string `json:"provider_id"`
	AccountID      ID     `json:"account_id"`
	AccountName    string `json:"account_name"`
}

type UsageReceipt struct {
	UsageSource
	ID         ID
	Time       time.Time
	Model      string
	Calls      []UsageCall
	Usage      *Usage
	Accounting *InferenceAccounting
}

type UsageRow struct {
	UsageSource
	UsageCall
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

type UsageTurnCosts struct {
	Applied         int     `json:"applied"`
	CoveredCalls    int     `json:"covered_calls,omitempty"`
	Partial         int     `json:"partial"`
	Conflicts       int     `json:"conflicts"`
	ActualUSD       float64 `json:"actual_usd"`
	EstimatedUSD    float64 `json:"estimated_usd"`
	SubscriptionUSD float64 `json:"subscription_usd"`
}

type UsageTotals struct {
	UsageTokens
	Incomplete         bool    `json:"incomplete,omitempty"`
	CompletedTasks     *int    `json:"completed_tasks,omitempty"`
	Calls              int     `json:"calls"`
	Aggregates         int     `json:"aggregates"`
	UnknownCosts       int     `json:"unknown_costs"`
	UnknownCacheWrites int     `json:"unknown_cache_writes"`
	ActualCosts        int     `json:"actual_costs"`
	EstimatedCosts     int     `json:"estimated_costs"`
	SubscriptionCosts  int     `json:"subscription_costs"`
	ActualUSD          float64 `json:"actual_usd"`
	EstimatedUSD       float64 `json:"estimated_usd"`
	SubscriptionUSD    float64 `json:"subscription_usd"`

	TurnCosts UsageTurnCosts `json:"turn_costs,omitzero"`
}

type UsageDay struct {
	Date string `json:"date"`
	UsageTotals
}

type UsageShare struct {
	ProviderID   string `json:"provider_id,omitempty"`
	ProviderName string `json:"provider_name,omitempty"`
	Model        string `json:"model,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	ProjectID    ID     `json:"project_id,omitempty"`
	ProjectName  string `json:"project_name,omitempty"`
	ChannelName  string `json:"channel_name,omitempty"`
	MemberName   string `json:"member_name,omitempty"`
	UsageTotals
}

type UsageReport struct {
	Page[UsageRow]
	UsageSummaryReport
}

type UsageSummaryReport struct {
	Totals   UsageTotals             `json:"totals"`
	Days     []UsageDay              `json:"days"`
	Rankings map[string][]UsageShare `json:"rankings"`
}
