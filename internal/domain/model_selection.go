package domain

type ModelStrategy string

const (
	QualityFirst ModelStrategy = "quality"
	CostFirst    ModelStrategy = "cost"
)

type ModelOption struct {
	Model        string `json:"model"`
	Subscription bool   `json:"subscription,omitempty"`
}

type ModelSelection struct {
	MemberID   ID            `json:"member_id"`
	ProviderID string        `json:"provider_id"`
	Strategy   ModelStrategy `json:"strategy"`
	Options    []ModelOption `json:"options"`
}
