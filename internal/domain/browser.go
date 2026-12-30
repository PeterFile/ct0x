package domain

import (
	"context"
	"time"
)

type BrowserPermit func(func() error) error

type BrowserSend func(string, BrowserPermit) error

type BrowserDispatch func(context.Context, func() bool, BrowserSend) error

type BrowserBinding struct {
	Provider, Key string
}

type BrowserProvider interface {
	BrowserBinding(context.Context, RunRequest) (BrowserBinding, error)
	RunBrowser(context.Context, RunRequest, string, BrowserDispatch, func(ProviderEvent) error) (ExecutionReceipt, error)
}

type BrowserReview struct {
	Bot, Chat, Project, Model, Account, Message string
}

type BrowserApproval struct {
	Document, Digest string
	Dispatch         func(context.Context, BrowserSend) error
	Close            func()
}

type BrowserRead struct {
	TurnID    ID
	Revision  string
	Binding   string
	ExpiresAt time.Time
}

type BrowserGrant struct {
	TurnID           ID
	Document, Digest string
	ExpiresAt        time.Time
}

type BrowserState struct {
	Target  string `json:"target,omitempty"`
	Running bool   `json:"running"`
	Reason  string `json:"reason,omitempty"`
	Model   string `json:"model,omitempty"`
}

type BrowserControl struct {
	Action string `json:"action"`
	ChatID ID     `json:"chat_id,omitempty"`
}

type BrowserMessage struct {
	Target    string `json:"target"`
	Content   string `json:"content"`
	BotID     ID     `json:"bot_id"`
	ProjectID ID     `json:"project_id,omitempty"`
}

var BrowserPlatformUnsupported = Problem{Code: Unavailable, Message: "当前系统尚不能核验单次发送。网页分享目前仅支持 macOS"}
