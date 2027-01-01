package domain

import "context"

type BotContactMode string

const (
	ContactAllow BotContactMode = "allow"
	ContactAsk   BotContactMode = "ask"
	ContactDeny  BotContactMode = "deny"
)

type BotContactRule struct {
	Mode    BotContactMode
	Version int64
}

type BotMessaging struct {
	Enabled bool  `json:"enabled"`
	Version int64 `json:"version"`
}

type BotMessagingInput struct {
	Enabled *bool `json:"enabled"`
	Version int64 `json:"version"`
}

type HandoffPreview struct {
	ID               ID     `json:"id"`
	RecipientID      ID     `json:"recipient_id"`
	RecipientName    string `json:"recipient_name"`
	Content          string `json:"content"`
	Blocked          bool   `json:"blocked,omitempty"`
	RecipientChanged bool   `json:"recipient_changed,omitempty"`
}

type HandoffState string

const (
	HandoffPending   HandoffState = "pending"
	HandoffDismissed HandoffState = "dismissed"
	HandoffSent      HandoffState = "sent"
	HandoffUnknown   HandoffState = "unknown"
	HandoffReported  HandoffState = "reported"
)

type BotHandoff struct {
	HandoffPreview
	State          HandoffState
	SourceChatID   ID
	SenderID       ID
	Grant          string
	DeliveryChatID ID
	TurnID         ID
	ReportID       ID
}

type HandoffDecision struct {
	Action string `json:"action"`
}

type HandoffReceipt struct {
	ID    ID           `json:"id"`
	State HandoffState `json:"state"`
}

type BotHandoffService interface {
	BotMessaging(context.Context) (BotMessaging, error)
	SetBotMessaging(context.Context, BotMessagingInput, Mutation) (BotMessaging, error)
	DecideHandoff(context.Context, ID, ID, HandoffDecision, Mutation) (HandoffReceipt, error)
}

type BotHandoffReader interface {
	BotContactRule(ID) (BotContactRule, error)
	HandoffRecipient(string) (Bot, error)
	HandoffNameExtensions(string) ([]string, error)
	BotHandoff(ID, ID) (BotHandoff, error)
	DeliveryHandoff(ID) (BotHandoff, error)
	PendingHandoffs(ID) ([]HandoffPreview, error)
	HandoffReports(ID, int64, int64) ([]Message, error)
}

type BotHandoffTransaction interface {
	SetBotContactRule(ID, BotContactRule) error
	InsertBotHandoff(BotHandoff) error
	AdvanceBotHandoff(BotHandoff, HandoffState) error
}
