package domain

import (
	"context"
	"io"
	"time"
)

type DirectChatInput struct {
	BotID     ID     `json:"bot_id"`
	Title     string `json:"title"`
	ProjectID ID     `json:"project_id,omitempty"`
}

type DirectChat struct {
	DirectChatInput
	ID                   ID              `json:"id"`
	BotName              string          `json:"bot_name"`
	BotAvatar            BotAvatar       `json:"bot_avatar"`
	ProjectName          string          `json:"project_name,omitempty"`
	Unread               int             `json:"unread"`
	ThroughMessageID     ID              `json:"through_message_id,omitempty"`
	LastMessageID        ID              `json:"last_message_id,omitempty"`
	FirstUnreadMessageID ID              `json:"first_unread_message_id,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
	OwnerID              ID              `json:"-"`
	WorkspaceID          ID              `json:"-"`
	NodeID               ExecutionNodeID `json:"-"`
	Session              DirectSession   `json:"-"`
}

type DirectSession struct {
	ID         ID
	Generation int64
	Revision   string
	NativeID   string
	Delivered  int64
	Sandboxed  bool `json:",omitempty"`
}

type DirectMessageInput struct {
	Content          string `json:"content"`
	ReplyToMessageID ID     `json:"reply_to_message_id,omitempty"`
	AttachmentIDs    []ID   `json:"attachment_ids,omitempty"`
}

type DirectReadInput struct {
	ThroughMessageID ID `json:"through_message_id"`
}

type DirectActivity struct {
	TurnID ID       `json:"turn_id,omitempty"`
	State  RunState `json:"state,omitempty"`
	Text   string   `json:"text,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

const DirectQueued RunState = "queued"

type DirectTurn struct {
	Turn
	ChatID     ID
	MessageID  ID
	Route      ExecutionRoute
	Generation int64
}

type DirectChatService interface {
	DirectChats(context.Context, PageQuery) (Page[DirectChat], error)
	CreateDirectChat(context.Context, DirectChatInput, Mutation) (DirectChat, error)
	DirectHistory(context.Context, ID, HistoryQuery) (Page[Message], error)
	SendDirectMessage(context.Context, ID, DirectMessageInput, Mutation) (MessageResult, error)
	ReadDirectChat(context.Context, ID, DirectReadInput, Mutation) (DirectChat, error)
	UploadDirectAttachment(context.Context, ID, string, io.Reader, string) (Attachment, error)
	DirectAttachmentContent(context.Context, ID, ID) (AttachmentContent, error)
	DirectActivity(context.Context, ID) (DirectActivity, error)
}

type DirectChatReader interface {
	DirectChats(PageQuery) (Page[DirectChat], error)
	DirectChat(ID) (DirectChat, error)
	DirectHistory(ID, HistoryQuery) (Page[Message], error)
	DirectMessage(ID, ID) (Message, error)
	DirectContext(ID, int64, int64) ([]Message, error)
	DirectAttachment(ID, ID) (Attachment, error)
	DirectMessageFiles(ID, ID) ([]Attachment, error)
	DirectQueue() ([]ID, error)
	DirectTurn(ID) (DirectTurn, error)
	DirectActivity(ID) (DirectActivity, error)
	ActiveDirectTurns() ([]DirectTurn, error)
	CountActiveDirectTurns() (int, error)
}

type DirectChatTransaction interface {
	InsertDirectChat(DirectChat) error
	MarkDirectRead(ID, int64) error
	SaveDirectSession(ID, DirectSession, DirectSession) error
	InsertDirectMessage(Message) (Message, error)
	InsertDirectAttachment(Attachment) error
	BindDirectAttachment(ID, ID, ID) error
	EnqueueDirectTurn(ID, Message) error
	UpdateDirectTurn(DirectTurn, string) error
}
