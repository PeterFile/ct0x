package domain

import (
	"context"
	"time"
)

var RelayDecisionConflict = Problem{Code: Conflict, Message: "接力状态已变化，本次操作未执行"}

type RelayTask struct {
	RecipientID   ID     `json:"recipient_id"`
	RecipientName string `json:"recipient_name"`
	PublicRole    string `json:"public_role"`
	Content       string `json:"content"`
	Input         string `json:"input,omitempty"`
	Output        string `json:"output,omitempty"`
}

type RelayStep struct {
	RelayTask
	State string `json:"state"`
}

type RelayPreview struct {
	ID             ID          `json:"id"`
	ChatID         ID          `json:"chat_id"`
	State          string      `json:"state"`
	Steps          []RelayStep `json:"steps,omitempty"`
	Blocked        bool        `json:"blocked,omitempty"`
	Reason         string      `json:"reason,omitempty"`
	DeliveryChatID ID          `json:"delivery_chat_id,omitempty"`
}

type RelayReceipt struct {
	ID    ID     `json:"id"`
	State string `json:"state"`
}

type RelayFile struct {
	Name string
	Data []byte
}

type BotRelay struct {
	ID         ID
	ChatID     ID
	SenderID   ID
	ProposalID ID
	Intent     string
	Work       string
	Grant      string
	Tasks      []RelayTask
	State      string
	CreatedAt  time.Time
	Dispatches []RelayDispatch
}

type RelayDispatch struct {
	ProgressID  ID
	RecipientID ID
	State       string
	Digest      string
	Size        int64
}

type BotRelayService interface {
	BotRelay(context.Context, ID, ID) (RelayPreview, error)
	BotRelayReceipt(context.Context, ID, ID, HandoffDecision, Mutation) (RelayReceipt, error)
	DecideBotRelay(context.Context, ID, ID, HandoffDecision, Mutation) (RelayReceipt, error)
	BotRelayFile(context.Context, ID, ID, int) (RelayFile, error)
}

type BotRelayReader interface {
	OpenHandoff(ID, ID, string) (bool, error)
	RelayRoster(ID) ([]BotRosterEntry, error)
	RelayVersions(ID, string) (int64, int64, error)
	BotRelay(ID, ID) (BotRelay, error)
	RelayForHandoff(ID, ID) (BotRelay, error)
}

type BotRelayTransaction interface {
	InsertBotRelay(BotRelay) error
	AdvanceBotRelay(ID, string, string) error
	BeginRelayDispatch(ID, int, RelayDispatch) error
	FinishRelayDispatch(RelayDispatch, string) error
}
