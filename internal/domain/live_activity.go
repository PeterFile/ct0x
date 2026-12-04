package domain

import "context"

type LivePhase string

const (
	LiveThinking   LivePhase = "thinking"
	LiveResponding LivePhase = "responding"
	LiveWorking    LivePhase = "working"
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
	AttemptID   ID
	State       RunState
	Text        string
	ReplaceText bool
	Phase       LivePhase
	Tool        *ProviderToolActivity
}

type ProviderToolActivity struct {
	Key   string
	Kind  LiveToolKind
	State LiveToolState
}

type LiveToolActivity struct {
	Index int           `json:"index"`
	Kind  LiveToolKind  `json:"kind"`
	State LiveToolState `json:"state"`
}

type LiveActivityFrame struct {
	Scope
	State        RunState           `json:"state,omitempty"`
	TurnID       ID                 `json:"turn_id"`
	AttemptID    ID                 `json:"attempt_id,omitempty"`
	MemberID     ID                 `json:"member_id,omitempty"`
	Sequence     uint64             `json:"sequence"`
	BaseSequence uint64             `json:"base_sequence,omitempty"`
	Text         string             `json:"text,omitempty"`
	Replace      bool               `json:"replace,omitempty"`
	Cropped      bool               `json:"cropped,omitempty"`
	Phase        LivePhase          `json:"phase,omitempty"`
	Tools        []LiveToolActivity `json:"tools,omitempty"`
	Closed       bool               `json:"closed,omitempty"`
}

type LiveActivityBus interface {
	SubscribeLiveActivity(context.Context, Scope) (<-chan struct{}, error)
	LiveActivityFrames(Scope, map[ID]uint64) []LiveActivityFrame
}
