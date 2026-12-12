package routeproposal

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"agentworkspace/internal/domain"
)

const (
	MaxProposalBytes = 16 * 1024
	ModelTimeout     = 18 * time.Second
)

var (
	ErrUnsupported     = errors.New("所选模型不支持本次结构化选人，仍可由默认或指定成员接话")
	ErrInvalidInput    = errors.New("模型路由输入无效")
	ErrInvalidProposal = errors.New("模型路由返回无效的结构化提案")
	ErrInputTooLarge   = errors.New("消息或候选超出模型路由输入上限")
)

//go:embed schema.json
var responseSchema []byte

func (r Request) Schema() []byte {
	objectives := []any{nil}
	criteria := []string{currentMessageRef}
	for i := 1; i < len(r.sources); i++ {
		ref := historyReference(i)
		objectives = append(objectives, ref)
		criteria = append(criteria, ref)
	}
	objectiveJSON, _ := json.Marshal(objectives)
	criterionJSON, _ := json.Marshal(criteria)
	schema := bytes.ReplaceAll(responseSchema, []byte(`["$objectives"]`), objectiveJSON)
	schema = bytes.ReplaceAll(schema, []byte(`["$criteria"]`), criterionJSON)
	schema = bytes.ReplaceAll(schema, []byte(`["$tasks"]`), referenceEnum(r.tasks))
	return bytes.ReplaceAll(schema, []byte(`["$speakers"]`), referenceEnum(r.speakers))
}

func referenceEnum[V any](candidates map[string]V) []byte {
	keys := make([]string, 0, len(candidates))
	for ref := range candidates {
		keys = append(keys, ref)
	}
	sort.Strings(keys)
	values := []any{nil}
	for _, ref := range keys {
		values = append(values, ref)
	}
	data, _ := json.Marshal(values)
	return data
}

type Intent string

const (
	Discuss       Intent = "discuss"
	NewWork       Intent = "new_work"
	ContinueTask  Intent = "continue_task"
	Clarify       Intent = "clarify"
	DiscussOnly   Intent = "discuss_only"
	HoldWork      Intent = "hold_work"
	AddConstraint Intent = "add_constraint"
	RequestWork          = NewWork
	BeginWork            = ContinueTask
)

type SpeakerKind string

const (
	MemberSpeaker  SpeakerKind = "member"
	ProfileSpeaker SpeakerKind = "profile"
)

type Speaker struct {
	Kind SpeakerKind
	ID   domain.ID
}

type WorkspaceNeed string

const (
	NoWorkspaceNeed WorkspaceNeed = "none"
	WorkspaceRead   WorkspaceNeed = "read"
	WorkspaceWrite  WorkspaceNeed = "write"
	UnclearNeed     WorkspaceNeed = "unclear"
)

type TargetKind string

const (
	NoTarget           TargetKind = "none"
	CurrentProjectRoot TargetKind = "current_project"
	CandidateRoot      TargetKind = "candidate_root"
	OutsideRoot        TargetKind = "outside"
	UnclearRoot        TargetKind = "unclear"
)

type DirectoryLimit string

const (
	Unchanged DirectoryLimit = "unchanged"
	ReadOnly  DirectoryLimit = "read_only"
	NoAccess  DirectoryLimit = "no_access"
)

type Workspace struct {
	Need   WorkspaceNeed
	Target TargetKind
	RootID domain.ID
	Limit  DirectoryLimit
}

type Proposal struct {
	Intent             Intent
	TaskID             domain.ID
	Reason             string
	GoalSummary        string
	ObjectiveMessageID domain.ID
	Acceptance         *AcceptanceCriterion
	Speakers           []Speaker
	Workspace          Workspace
	Clarification      string
}
