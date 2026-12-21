package domain

import "time"

type QuotaSettings struct {
	Monitoring bool `json:"monitoring"`
	Threshold  int  `json:"threshold"`
}

type QuotaTarget struct {
	ProviderID string `json:"provider_id"`
	AccountID  ID     `json:"account_id"`
}

type QuotaWindow struct {
	Key         string     `json:"key"`
	Minutes     int        `json:"minutes"`
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
}

type QuotaBalance struct {
	Amount float64 `json:"amount"`
	Unit   string  `json:"unit"`
}

type QuotaExtraUsage struct {
	Limit       *float64 `json:"limit,omitempty"`
	Used        *float64 `json:"used,omitempty"`
	UsedPercent *float64 `json:"used_percent,omitempty"`
	Unit        string   `json:"unit"`
}

type AccountQuota struct {
	QuotaTarget
	AuthRevision         int64            `json:"auth_revision"`
	Windows              []QuotaWindow    `json:"windows"`
	Balance              *QuotaBalance    `json:"balance,omitempty"`
	ExtraUsage           *QuotaExtraUsage `json:"extra_usage,omitempty"`
	OrdinaryUsageAllowed *bool            `json:"ordinary_usage_allowed,omitempty"`
	Plan                 string           `json:"plan,omitempty"`
	Status               string           `json:"status"`
	CheckedAt            time.Time        `json:"checked_at,omitzero"`
	UpdatedAt            time.Time        `json:"updated_at,omitzero"`
	Alerts               []QuotaAlert     `json:"-"`
}

func (q AccountQuota) Fresh(at time.Time) bool {
	return q.Status == "ok" && !at.Before(q.UpdatedAt) && at.Sub(q.UpdatedAt) < 10*time.Minute
}

type QuotaAlert struct {
	QuotaTarget
	ID          ID         `json:"id"`
	Key         string     `json:"key"`
	Threshold   int        `json:"threshold"`
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	Dismissed   bool       `json:"dismissed,omitempty"`
}

type QuotaItem struct {
	AccountQuota
	Default bool   `json:"default"`
	Paused  bool   `json:"paused"`
	Label   string `json:"label,omitempty"`
	Stale   bool   `json:"stale"`
}

type QuotaReport struct {
	QuotaSettings
	Items  []QuotaItem  `json:"items"`
	Alerts []QuotaAlert `json:"alerts"`
}
