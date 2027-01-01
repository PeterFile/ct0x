package domain

import "time"

type Conversation struct {
	Channel           *Channel   `json:"channel,omitempty"`
	DirectChatID      ID         `json:"direct_chat_id,omitempty"`
	Pinned            bool       `json:"pinned"`
	LastMessageAt     *time.Time `json:"last_message_at,omitempty"`
	LastUserMessageAt *time.Time `json:"last_user_message_at,omitempty"`
}

type BotConversation struct {
	PublicRole         string    `json:"-"`
	Role               string    `json:"role,omitempty"`
	ProviderID         string    `json:"provider_id,omitempty"`
	Model              string    `json:"model,omitempty"`
	Primary            bool      `json:"primary"`
	ID                 ID        `json:"id"`
	Name               string    `json:"name"`
	Avatar             BotAvatar `json:"avatar"`
	PrimaryChatID      ID        `json:"primary_chat_id,omitempty"`
	PrimaryUnavailable bool      `json:"primary_unavailable,omitempty"`
	LastMessage        string    `json:"last_message,omitempty"`
}

type Conversations struct {
	Items []Conversation    `json:"items"`
	Bots  []BotConversation `json:"bots"`
}

type ConversationPin struct {
	ProjectID    ID    `json:"project_id,omitempty"`
	ChannelID    ID    `json:"channel_id,omitempty"`
	DirectChatID ID    `json:"direct_chat_id,omitempty"`
	Pinned       *bool `json:"pinned"`
}
