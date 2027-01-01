package domain

import (
	"encoding/json"
	"time"
)

type SkillSource string

const (
	BuiltinSkill      SkillSource = "builtin"
	UserSkill         SkillSource = "user"
	NativeSkill       SkillSource = "native"
	ProjectDraftSkill SkillSource = "project_draft"
)

type SkillDraftRequest struct {
	BotID       ID        `json:"bot_id"`
	BotVersion  time.Time `json:"bot_version"`
	Description string    `json:"description"`
	Title       string    `json:"title"`
}

type SkillDraftJob struct {
	ChatID ID `json:"chat_id"`
	TurnID ID `json:"turn_id"`
	BotID  ID `json:"bot_id"`
}

type SkillAccess struct {
	Version  int64 `json:"version"`
	Disabled bool  `json:"disabled,omitempty"`
	Removed  bool  `json:"removed,omitempty"`
	BotIDs   []ID  `json:"bot_ids,omitempty"`
}

type SkillAccessInput struct {
	Version *int64 `json:"version"`
	Action  string `json:"action"`
	BotIDs  []ID   `json:"bot_ids,omitempty"`
}

type SkillInput struct {
	CurrentID   *ID    `json:"current_id,omitempty"`
	Name        string `json:"name"`
	Content     string `json:"content"`
	ProjectID   ID     `json:"project_id,omitempty"`
	ChannelID   ID     `json:"channel_id,omitempty"`
	PromoteFrom ID     `json:"promote_from,omitempty"`
}

type SkillSnapshot struct {
	Access        *SkillAccess    `json:"access,omitempty"`
	ID            ID              `json:"id"`
	ProjectID     ID              `json:"project_id,omitempty"`
	ChannelID     ID              `json:"channel_id,omitempty"`
	Name          string          `json:"name"`
	Description   string          `json:"description"`
	Source        SkillSource     `json:"source"`
	SourceURI     string          `json:"source_uri"`
	Commit        string          `json:"commit,omitempty"`
	ContentSHA256 string          `json:"content_sha256"`
	Compatibility string          `json:"compatibility,omitempty"`
	Tools         []string        `json:"tools,omitempty"`
	Resources     []string        `json:"resources,omitempty"`
	Content       string          `json:"content,omitempty"`
	Conflict      bool            `json:"conflict,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	ObservedAt    time.Time       `json:"-"`
	SourceMissing bool            `json:"source_missing,omitempty"`
	LocalWatch    SkillWatchState `json:"local_watch,omitempty"`
}

type SkillSourceChange struct {
	ID        ID
	ProjectID ID
}

type ExperienceInput struct {
	ChannelID ID `json:"channel_id"`

	Problem               string `json:"problem"`
	Decision              string `json:"decision"`
	Component             string `json:"component"`
	ApplicableVersion     string `json:"applicable_version"`
	Conditions            string `json:"conditions,omitempty"`
	OriginalMessageID     ID     `json:"original_message_id"`
	ConfirmationMessageID ID     `json:"confirmation_message_id,omitempty"`
	TaskID                ID     `json:"task_id,omitempty"`
	ReportID              ID     `json:"report_id,omitempty"`
}

type RetireExperienceInput struct {
	RetirementMessageID ID     `json:"retirement_message_id"`
	ReplacementVersion  string `json:"replacement_version,omitempty"`
	TaskID              ID     `json:"task_id,omitempty"`
	ReportID            ID     `json:"report_id,omitempty"`
}

type ShareExperienceInput struct {
	ChannelID ID `json:"channel_id,omitempty"`

	RecipientMemberID ID `json:"recipient_member_id"`
}

type ProjectExperience struct {
	ID        ID `json:"id"`
	ProjectID ID `json:"project_id"`
	ExperienceInput
	MemorySource *ExperienceMemorySource `json:"memory_source,omitempty"`
	ConfirmedAt  time.Time               `json:"confirmed_at"`
	SelectedAt   time.Time               `json:"selected_at"`
	RetiredAt    *time.Time              `json:"retired_at,omitempty"`
	Retirement   *RetireExperienceInput  `json:"retirement,omitempty"`
}

const MemberMCPName = "aw_member"
const MemberMCPPath = "/api/v1/member-tools/mcp"
const MemberMCPVersion = "2025-06-18"
const MemberMCPReadToolGuide = "read_tool_guide"

type ToolName string

const (
	ToolChannelTodos          ToolName = "channel_todos"
	ToolListMembers           ToolName = "list_members"
	ToolCreateMember          ToolName = "create_member"
	ToolSendMessage           ToolName = "send_message"
	ToolReadAttachment        ToolName = "read_attachment"
	ToolReadHistory           ToolName = "read_history"
	ToolPublishRunExplanation ToolName = "publish_run_explanation"
	ToolCreateTask            ToolName = "create_task"
	ToolCoordinateTask        ToolName = "coordinate_task"
	ToolConfirmWorkInput      ToolName = "confirm_work_input"
	ToolReadTaskProgress      ToolName = "read_task_progress"
	ToolProposeTaskDecision   ToolName = "propose_task_decision"
	ToolProposeMemory         ToolName = "propose_memory"
	ToolDelegateWork          ToolName = "delegate_work"
	ToolHandbackWork          ToolName = "handback_work"

	ToolSearchSkills     ToolName = "search_skills"
	ToolLoadSkill        ToolName = "load_skill"
	ToolCreateSkillDraft ToolName = "create_skill_draft"
)

func (t ToolName) Valid() bool {
	switch t {
	case ToolChannelTodos, ToolCoordinateTask, ToolListMembers, ToolCreateMember, ToolSendMessage,
		ToolReadAttachment, ToolReadHistory, ToolPublishRunExplanation,
		ToolCreateTask, ToolConfirmWorkInput, ToolReadTaskProgress, ToolProposeTaskDecision, ToolProposeMemory,
		ToolDelegateWork, ToolHandbackWork, ToolSearchSkills, ToolLoadSkill,
		ToolCreateSkillDraft:
		return true
	}
	return false
}

type ToolPage struct {
	Limit  int    `json:"limit,omitempty"`
	Before string `json:"before,omitempty"`
}

type ToolWrite struct {
	IdempotencyKey string `json:"idempotency_key"`
}

type ToolCreateMemberInput struct {
	ToolWrite
	InviteMemberID  ID     `json:"invite_member_id,omitempty"`
	SourceMessageID ID     `json:"source_message_id,omitempty"`
	Name            string `json:"name,omitempty"`
	Role            string `json:"role,omitempty"`
	ProfileID       ID     `json:"profile_id,omitempty"`
	TaskID          ID     `json:"task_id,omitempty"`
}

type ToolSendMessageInput struct {
	ToolWrite
	AsReply            bool   `json:"as_reply,omitempty"`
	ForwardQuestion    bool   `json:"forward_question,omitempty"`
	Content            string `json:"content"`
	ReplyToMessageID   ID     `json:"reply_to_message_id,omitempty"`
	RecipientMemberIDs []ID   `json:"recipient_member_ids,omitempty"`
}

type HistoryRecord struct {
	ExperienceSources
	NextOffset        int       `json:"next_offset,omitempty"`
	ID                ID        `json:"id"`
	Kind              string    `json:"kind"`
	SourceID          string    `json:"source_id"`
	Content           string    `json:"content"`
	CreatedAt         time.Time `json:"created_at"`
	SenderID          ID        `json:"sender_id,omitempty"`
	TaskID            ID        `json:"task_id,omitempty"`
	SubareaID         ID        `json:"subarea_id,omitempty"`
	TurnID            ID        `json:"turn_id,omitempty"`
	OriginalMessageID ID        `json:"original_message_id,omitempty"`
	ReportID          ID        `json:"report_id,omitempty"`
	Redacted          bool      `json:"redacted,omitempty"`
	Incomplete        bool      `json:"incomplete,omitempty"`
	Truncated         bool      `json:"truncated,omitempty"`
}

type ExperienceSources struct {
	ConfirmationMessageID ID         `json:"confirmation_message_id,omitempty"`
	RetiredAt             *time.Time `json:"retired_at,omitempty"`
	RetirementMessageID   ID         `json:"retirement_message_id,omitempty"`
	RetirementTaskID      ID         `json:"retirement_task_id,omitempty"`
	RetirementReportID    ID         `json:"retirement_report_id,omitempty"`
}

type ToolReadHistoryInput struct {
	ToolPage
	AfterSequence int64  `json:"after_sequence,omitempty"`
	Offset        int    `json:"offset,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Query         string `json:"query,omitempty"`
	SourceID      string `json:"source_id,omitempty"`
	Around        int    `json:"around,omitempty"`
	MessageID     ID     `json:"message_id,omitempty"`
}

type ToolExplanationInput struct {
	ToolWrite
	Text string `json:"text"`
}

type RunExplanation struct {
	TurnID    ID        `json:"turn_id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

type ToolCreateTaskInput struct {
	ToolWrite
	DependsOn            []ID     `json:"depends_on,omitempty"`
	Handoff              string   `json:"handoff,omitempty"`
	HandoffFiles         []string `json:"handoff_files,omitempty"`
	SourceMessageID      ID       `json:"source_message_id,omitempty"`
	ObjectiveMessageID   ID       `json:"objective_message_id,omitempty"`
	RequirementMessageID ID       `json:"requirement_message_id,omitempty"`
	RequirementQuote     string   `json:"requirement_quote,omitempty"`
	AssigneeMemberID     ID       `json:"assignee_member_id,omitempty"`
	Title                string   `json:"title"`
}

type ToolProposeMemoryInput struct {
	ToolWrite
	Content string `json:"content"`
	Source  string `json:"source"`
}

type ToolProposeMemoryResult struct {
	CandidateID ID     `json:"candidate_id"`
	Status      string `json:"status"`
}

type ToolProposeDecisionInput struct {
	ToolWrite
	Items       []QuestionItem   `json:"items,omitempty"`
	TaskID      ID               `json:"task_id,omitempty"`
	Question    string           `json:"question"`
	Facts       string           `json:"facts,omitempty"`
	Options     []DecisionOption `json:"options,omitempty"`
	Recommended *int             `json:"recommended,omitempty"`
}

type ToolDelegateInput struct {
	ToolWrite
	TaskID ID `json:"task_id"`
	DelegationInput
}

type DelegationInput struct {
	DependsOn        []ID   `json:"depends_on,omitempty"`
	DelegateMemberID ID     `json:"delegate_member_id"`
	Question         string `json:"question"`
}

const (
	OwnerPrerequisite ID = "owner"
	DelegationWaiting    = "waiting_dependencies"
)

type DelegationPrerequisites struct {
	DependsOn             []ID   `json:"depends_on,omitempty"`
	PrerequisiteReportIDs []ID   `json:"prerequisite_report_ids,omitempty"`
	DependencyFailure     string `json:"dependency_failure,omitempty"`
}

type WorkDelegation struct {
	DelegationPrerequisites
	ExecutionState RunState `json:"execution_state,omitempty"`
	State          string   `json:"state,omitempty"`
	ID             ID       `json:"id"`
	Scope
	TaskID              ID                 `json:"task_id"`
	TaskRevision        int64              `json:"task_revision"`
	AssignmentID        ID                 `json:"assignment_id"`
	MandateID           ID                 `json:"mandate_id"`
	AuthorityGeneration int64              `json:"authority_generation"`
	OwnerMemberID       ID                 `json:"owner_member_id"`
	ParentDelegationID  ID                 `json:"parent_delegation_id,omitempty"`
	DelegatorMemberID   ID                 `json:"delegator_member_id,omitempty"`
	Depth               int                `json:"depth,omitempty"`
	AuthorID            ID                 `json:"author_id"`
	AuthorTurnID        ID                 `json:"author_turn_id"`
	AuthorAttemptID     ID                 `json:"author_attempt_id,omitempty"`
	DelegateMemberID    ID                 `json:"delegate_member_id"`
	Question            string             `json:"question"`
	NoticeMessageID     ID                 `json:"notice_message_id,omitempty"`
	Status              string             `json:"status"`
	TurnID              ID                 `json:"turn_id,omitempty"`
	ExecutionReason     string             `json:"execution_reason,omitempty"`
	WakeupState         WakeupState        `json:"wakeup_state,omitempty"`
	ReportID            ID                 `json:"report_id,omitempty"`
	StartedAt           *time.Time         `json:"started_at,omitempty"`
	FinishedAt          *time.Time         `json:"finished_at,omitempty"`
	Artifacts           []TaskArtifactFile `json:"artifacts,omitempty"`
	NeedsAttention      bool               `json:"needs_attention,omitempty"`
	AttentionReason     string             `json:"attention_reason,omitempty"`
	CreatedAt           time.Time          `json:"created_at"`
	DeliveryID          ID                 `json:"delivery_id,omitempty"`
	MaxDelegations      int                `json:"-"`
	Notice              string             `json:"notice,omitempty"`
}

func (d WorkDelegation) RetryPending() bool {
	return d.ExecutionState == RunNotStarted && d.WakeupState == WakeupPending
}

func (d WorkDelegation) DirectDelegator() ID {
	if d.DelegatorMemberID != "" {
		return d.DelegatorMemberID
	}
	return d.OwnerMemberID
}

type ToolHandbackInput struct {
	ToolWrite
	TaskID       ID `json:"task_id"`
	DelegationID ID `json:"delegation_id,omitempty"`
	HandbackInput
}

type HandbackInput struct {
	ReadyForDependents bool       `json:"ready_for_dependents,omitempty"`
	Outcome            TaskStatus `json:"outcome,omitempty"`
	Report             string     `json:"report"`
}

type WorkOutput struct {
	ReadyForDependents bool               `json:"ready_for_dependents,omitempty"`
	Artifacts          []TaskArtifactFile `json:"artifacts,omitempty"`
}

type WorkReport struct {
	WorkOutput
	Outcome TaskStatus `json:"outcome,omitempty"`
	ID      ID         `json:"id"`
	Scope
	TaskID              ID        `json:"task_id"`
	TaskRevision        int64     `json:"task_revision"`
	DelegationID        ID        `json:"delegation_id,omitempty"`
	AssignmentID        ID        `json:"assignment_id"`
	MandateID           ID        `json:"mandate_id"`
	MemberID            ID        `json:"member_id"`
	AuthorID            ID        `json:"author_id"`
	AuthorTurnID        ID        `json:"author_turn_id"`
	AuthorAttemptID     ID        `json:"author_attempt_id,omitempty"`
	Kind                string    `json:"kind"`
	Report              string    `json:"report"`
	NoticeMessageID     ID        `json:"notice_message_id,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
	DeliveryID          ID        `json:"delivery_id,omitempty"`
	CoordinatorMemberID ID        `json:"coordinator_member_id,omitempty"`
	AuthorityGeneration int64     `json:"authority_generation"`
}

const MaxWorkspaceReadChunkBytes = 1 << 17

const MaxMCPToolPayloadBytes = 1 << 20

func MarshalMCPToolPayload(value any) ([]byte, error) {
	body, err := json.Marshal(value)
	if len(body) > MaxMCPToolPayloadBytes {
		return nil, PreconditionFailed
	}
	return body, err
}

type ToolSearchSkillsInput struct {
	ToolPage
	Query string `json:"query,omitempty"`
}

type ToolLoadSkillInput struct {
	SnapshotID ID     `json:"snapshot_id"`
	Resource   string `json:"resource,omitempty"`
}

type ToolLoadSkillResult struct {
	Skill      SkillSnapshot `json:"skill"`
	Resource   string        `json:"resource,omitempty"`
	Content    string        `json:"content"`
	Encoding   string        `json:"encoding,omitempty"`
	NextOffset int           `json:"next_offset,omitempty"`
}

type ToolCreateSkillDraftInput struct {
	ToolWrite
	Name    string `json:"name"`
	Content string `json:"content"`
}

type MemberCall struct {
	Name          ToolName
	Input         any
	PayloadSHA256 string
}

type ExecutionIdentity struct {
	Scope
	MemberID     ID
	SessionID    ID
	TurnID       ID
	TaskID       ID
	AttemptID    ID
	AssignmentID ID
	Generation   int64
	ClaimToken   string
	Process      ProcessIdentity
}
