package domain

type MemoryPromotionDraft struct {
	Scope
	BaseRevision      string `json:"base_revision"`
	ID                ID     `json:"id"`
	Component         string `json:"component"`
	ApplicableVersion string `json:"applicable_version"`
	Problem           string `json:"problem"`
	Decision          string `json:"decision"`
	Conditions        string `json:"conditions,omitempty"`
}

type MemoryPromotionPreview struct {
	MemoryPromotionDraft
	BotID             ID     `json:"bot_id"`
	ProjectName       string `json:"project_name"`
	ChannelName       string `json:"channel_name"`
	SourceRevision    string `json:"source_revision"`
	OriginalMessageID ID     `json:"original_message_id,omitempty"`
	Notice            string `json:"notice,omitempty"`
	PreviewID         string `json:"preview_id"`
}

type MemoryPromotionConfirmation struct {
	MemoryPromotionPreview
	Confirm bool `json:"confirm"`
}

type ExperienceMemorySource struct {
	BotID          ID     `json:"bot_id"`
	SourceMemoryID ID     `json:"source_memory_id"`
	SourceRevision string `json:"source_revision"`
	SystemReceipt  bool   `json:"system_receipt"`
}
