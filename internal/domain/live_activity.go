package domain

import (
	"context"
	"regexp"
)

type LivePhase string

const (
	LiveThinking        LivePhase = "thinking"
	LiveResponding      LivePhase = "responding"
	LiveWorking         LivePhase = "working"
	LiveAwaitingReceipt LivePhase = "awaiting_receipt"
	LiveCheckingReceipt LivePhase = "checking_receipt"
)

type LiveToolKind string

const (
	LiveRead      LiveToolKind = "read"
	LiveWrite     LiveToolKind = "write"
	LiveEdit      LiveToolKind = "edit"
	LiveCommand   LiveToolKind = "command"
	LiveConnector LiveToolKind = "connector"
	LiveTool      LiveToolKind = "tool"
)

type LiveToolState string

const (
	LiveToolPending   LiveToolState = "pending"
	LiveToolRunning   LiveToolState = "running"
	LiveToolSucceeded LiveToolState = "succeeded"
	LiveToolFailed    LiveToolState = "failed"
)

type ProviderActivity struct {
	Delegated    bool
	SubareaID    ID
	AttemptID    ID
	State        RunState
	Text         string
	ReplaceText  bool
	Steerable    bool
	Phase        LivePhase
	PhaseSummary string
	Tool         *ProviderToolActivity
}

type LiveToolDetails struct {
	Name    string `json:"name,omitempty"`
	Summary string `json:"summary,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Error   string `json:"error,omitempty"`
}

type ProviderToolActivity struct {
	Operation ToolName
	Key       string
	Kind      LiveToolKind
	State     LiveToolState
	LiveToolDetails
}

type LiveToolSource string

const (
	LiveNative   LiveToolSource = "native"
	LivePlatform LiveToolSource = "platform"
)

type LiveToolActivity struct {
	Source     LiveToolSource `json:"source,omitempty"`
	Operation  ToolName       `json:"operation,omitempty"`
	PendingAt  string         `json:"pending_at,omitempty"`
	StartedAt  string         `json:"started_at,omitempty"`
	FinishedAt string         `json:"finished_at,omitempty"`
	Sequence   uint64         `json:"sequence,omitempty"`
	Uncertain  bool           `json:"uncertain,omitempty"`
	LiveToolDetails
	Index int           `json:"index"`
	Kind  LiveToolKind  `json:"kind"`
	State LiveToolState `json:"state"`
}

type ObservedPhase struct {
	Phase      LivePhase `json:"phase"`
	Summary    string    `json:"summary,omitempty"`
	Sequence   uint64    `json:"sequence"`
	StartedAt  string    `json:"started_at"`
	FinishedAt string    `json:"finished_at,omitempty"`
}

type LiveActivityFrame struct {
	Delegated bool `json:"delegated,omitempty"`
	SubareaID ID   `json:"subarea_id,omitempty"`
	Scope
	State        RunState           `json:"state,omitempty"`
	Reason       string             `json:"reason,omitempty"`
	TurnID       ID                 `json:"turn_id"`
	AttemptID    ID                 `json:"attempt_id,omitempty"`
	MemberID     ID                 `json:"member_id,omitempty"`
	Sequence     uint64             `json:"sequence"`
	TextSequence uint64             `json:"text_sequence,omitempty"`
	BaseSequence uint64             `json:"base_sequence,omitempty"`
	Text         string             `json:"text,omitempty"`
	Replace      bool               `json:"replace,omitempty"`
	Cropped      bool               `json:"cropped,omitempty"`
	Phase        LivePhase          `json:"phase,omitempty"`
	Tools        []LiveToolActivity `json:"tools,omitempty"`
	Steerable    bool               `json:"steerable,omitempty"`
	Closed       bool               `json:"closed,omitempty"`
}

type LiveActivityBus interface {
	SubscribeLiveActivity(context.Context, Scope) (<-chan struct{}, error)
	LiveActivityFrames(Scope, map[ID]uint64) []LiveActivityFrame
}

var (
	secretBearerPattern   = regexp.MustCompile(`(?i)\bBearer\s+(?:'[^']*'|"[^"]*"|[^\s'",;]+)`)
	secretOpenAIPattern   = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}`)
	secretGitHubPattern   = regexp.MustCompile(`\bgh[pous]_[A-Za-z0-9_]{12,}`)
	secretKeyValuePattern = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|password|authorization)(\s*[:=]\s*)(?:(?i:bearer)\s+)?(?:'[^']*'|"[^"]*"|[^\s'",;]+)`)
)

func RedactInlineSecrets(text string) string {
	if text == "" {
		return text
	}
	text = secretBearerPattern.ReplaceAllString(text, "Bearer [已脱敏]")
	text = secretOpenAIPattern.ReplaceAllString(text, "[已脱敏]")
	text = secretGitHubPattern.ReplaceAllString(text, "[已脱敏]")
	text = secretKeyValuePattern.ReplaceAllString(text, "${1}${2}[已脱敏]")
	return text
}
