package domain

import "time"

type BackupProvider struct {
	ProviderID    string `json:"provider_id"`
	AccountID     ID     `json:"account_id"`
	Model         string `json:"model"`
	ThinkingLevel string `json:"thinking_level"`
}

type RoutingPolicy struct {
	MemberID     ID               `json:"member_id"`
	Revision     int64            `json:"revision"`
	AutoAccount  bool             `json:"auto_account"`
	AutoProvider bool             `json:"auto_provider"`
	Accounts     []ID             `json:"accounts"`
	Providers    []BackupProvider `json:"providers"`
}

type RoutingConfig struct {
	Policy        RoutingPolicy
	Source        string
	AuthRevisions map[ID]int64
}

type RoutingMember struct {
	RoutingPolicy
	Name       string     `json:"name"`
	Channel    string     `json:"channel"`
	Project    string     `json:"project"`
	ProviderID string     `json:"provider_id"`
	Model      string     `json:"model"`
	AccountID  ID         `json:"account_id"`
	LastSwitch string     `json:"last_switch,omitempty"`
	SwitchedAt *time.Time `json:"switched_at,omitempty"`
	Scope      Scope      `json:"-"`
}

type RoutingReport struct {
	Items []RoutingMember `json:"items"`
}

type RouteLimit struct {
	SameWakeup bool
	Outcome    ModelOutcome
	ObservedAt time.Time
	ResetsAt   *time.Time
}

type RoutingReader interface {
	RoutingMembers() ([]RoutingMember, error)
	RoutingConfig(ID) (RoutingConfig, error)
	RouteLimits(ExecutionRoute, ID) ([]RouteLimit, error)
}

type RoutingTransaction interface {
	SaveRouting(RoutingConfig) error
	RecordRouteSwitch(ID, string, time.Time) error
	RecordRouteLimit(ExecutionRoute, ID, RouteLimit) error
}
