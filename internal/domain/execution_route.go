package domain

type ExecutionRoute struct {
	ProviderID      string `json:"provider_id"`
	AccountID       ID     `json:"account_id,omitempty"`
	AccountRevision int64  `json:"account_revision,omitempty"`
	Model           string `json:"model,omitempty"`
	ThinkingLevel   string `json:"thinking_level,omitempty"`
}
