package domain

import "time"

func PublicBotText(text string) string {
	return RedactInlineSecrets(RedactHistorySecrets(text))
}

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
	GreetingLocale    string     `json:"greeting_locale,omitempty"`
	TemplateProfileID ID         `json:"template_profile_id,omitempty"`
	Name              string     `json:"name"`
	Avatar            BotAvatar  `json:"avatar"`
	Role              string     `json:"role"`
	PublicRole        *string    `json:"public_role,omitempty"`
	ProviderID        string     `json:"provider_id"`
	Model             *string    `json:"model,omitempty"`
	ThinkingLevel     *string    `json:"thinking_level,omitempty"`
	Skills            []string   `json:"skills"`
	Tools             []ToolName `json:"tools"`
}

type BotDefaults struct {
	BotModel
	Avatar     BotAvatar  `json:"avatar"`
	Role       string     `json:"role"`
	PublicRole string     `json:"public_role,omitempty"`
	Skills     []string   `json:"skills,omitempty"`
	Tools      []ToolName `json:"tools,omitempty"`
}

type ChannelBotPeer struct {
	MemberID ID     `json:"member_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Role     string `json:"role,omitempty"`
	Former   bool   `json:"former,omitempty"`
}

type BotRosterEntry struct {
	ID      ID     `json:"id"`
	Name    string `json:"name"`
	Role    string `json:"role,omitempty"`
	Primary bool   `json:"primary"`
	Self    bool   `json:"self,omitempty"`
}

type Bot struct {
	PrimaryChatID     ID     `json:"primary_chat_id,omitempty"`
	Primary           bool   `json:"primary"`
	ID                ID     `json:"id"`
	WorkspaceID       ID     `json:"workspace_id"`
	TemplateProfileID ID     `json:"template_profile_id,omitempty"`
	Name              string `json:"name"`
	BotDefaults
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
