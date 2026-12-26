package domain

import "time"

type BotAvatar struct {
	Shape string `json:"shape"`
	Tint  string `json:"tint"`
}

type BotModel struct {
	ProviderID    string `json:"provider_id"`
	Model         string `json:"model,omitempty"`
	ThinkingLevel string `json:"thinking_level,omitempty"`
}

type BotOverrides struct {
	Role  string    `json:"role,omitempty"`
	Model *BotModel `json:"model,omitempty"`
}

type BotInput struct {
	TemplateProfileID ID         `json:"template_profile_id,omitempty"`
	Name              string     `json:"name"`
	Avatar            BotAvatar  `json:"avatar"`
	Role              string     `json:"role"`
	ProviderID        string     `json:"provider_id"`
	Model             *string    `json:"model,omitempty"`
	ThinkingLevel     *string    `json:"thinking_level,omitempty"`
	Skills            []string   `json:"skills"`
	Tools             []ToolName `json:"tools"`
}

type BotDefaults struct {
	BotModel
	Avatar BotAvatar  `json:"avatar"`
	Role   string     `json:"role"`
	Skills []string   `json:"skills,omitempty"`
	Tools  []ToolName `json:"tools,omitempty"`
}

type Bot struct {
	ID                ID     `json:"id"`
	WorkspaceID       ID     `json:"workspace_id"`
	TemplateProfileID ID     `json:"template_profile_id,omitempty"`
	Name              string `json:"name"`
	BotDefaults
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
