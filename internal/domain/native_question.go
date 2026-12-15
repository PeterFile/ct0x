package domain

import (
	"context"
	"time"
)

const NativeReply DecisionAction = "native_reply"

type NativePermission string

const (
	AllowOnce NativePermission = "allow_once"
	DenyOnce  NativePermission = "deny_once"
)

type NativeQuestion struct {
	Permission      bool
	Key             string
	NativeSessionID string
	Text            string
	Items           []QuestionItem
	ExpiresAt       *time.Time
}

type NativeAnswer struct {
	Permission NativePermission
	Text       string
	Answers    []QuestionAnswer
}

type NativeReplyState string

const (
	NativeSending  NativeReplyState = "sending"
	NativeReceived NativeReplyState = "received"
	NativeResumed  NativeReplyState = "resumed"
)

type NativePrompt struct {
	Ready  <-chan struct{}
	Claim  func(context.Context) (NativeAnswer, error)
	Record func(context.Context, NativeReplyState) error
	Close  func()
}

type OpenQuestion func(context.Context, NativeQuestion) (NativePrompt, error)
