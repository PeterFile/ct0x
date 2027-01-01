package domain

import (
	"encoding/json"
	"time"
)

type TaskStatus string

const (
	TaskOpen            TaskStatus = "open"
	TaskHandoverPending TaskStatus = "handover_pending"
	TaskCompleted       TaskStatus = "completed"
	TaskCancelled       TaskStatus = "cancelled"
)

const (
	TaskQueued        TaskStatus = "queued"
	TaskRunning       TaskStatus = "running"
	TaskWaitingAnswer TaskStatus = "waiting_answer"
	TaskPartial       TaskStatus = "partial"
	TaskReview        TaskStatus = "awaiting_review"
	TaskBlocked       TaskStatus = "blocked"
	TaskStopped       TaskStatus = "stopped"
	TaskFailed        TaskStatus = "failed"

	TaskWaitingDependencies TaskStatus = "waiting_dependencies"
	TaskDependencyFailed    TaskStatus = "dependency_failed"
)

type TaskKind string

const (
	GeneralTask TaskKind = "general"
	CodingTask  TaskKind = "coding"
)

type RepositorySelection []ID

func (ids *RepositorySelection) UnmarshalJSON(data []byte) error {
	var selected []ID
	if err := json.Unmarshal(data, &selected); err != nil {
		return err
	}
	if len(selected) == 0 {
		return Invalid
	}
	*ids = selected
	return nil
}

type TaskInput struct {
	RepositoryIDs RepositorySelection `json:"repository_ids,omitempty"`
	DependsOn     []ID                `json:"depends_on,omitempty"`
	Title         string              `json:"title"`
	Description   string              `json:"description,omitempty"`
	Requirement   string              `json:"requirement,omitempty"`

	AssigneeMemberID ID       `json:"assignee_member_id,omitempty"`
	Kind             TaskKind `json:"kind,omitempty"`
}

type SubareaInput struct {
	TaskInput
	InitialBudgetUSD *float64           `json:"initial_budget_usd,omitempty"`
	References       []MessageReference `json:"references,omitempty"`
}

type SyncMessageInput struct {
	TaskID ID `json:"task_id"`
}

type TaskPauseState string

const (
	TaskPauseRequested TaskPauseState = "requested"
	TaskPaused         TaskPauseState = "paused"
)

type SubareaPreview struct {
	SenderID      ID        `json:"sender_id"`
	Excerpt       string    `json:"excerpt"`
	CreatedAt     time.Time `json:"created_at"`
	RecentSenders []ID      `json:"recent_senders"`
}

type Task struct {
	InitialBudgetUSD *float64        `json:"initial_budget_usd,omitempty"`
	Preview          *SubareaPreview `json:"preview,omitempty"`
	PauseState       TaskPauseState  `json:"pause_state,omitempty"`
	ID               ID              `json:"id"`
	ProjectID        ID              `json:"project_id"`
	ChannelID        ID              `json:"channel_id"`
	TaskInput
	Status             TaskStatus `json:"status"`
	Revision           int64      `json:"revision"`
	OriginMessageID    ID         `json:"origin_message_id,omitempty"`
	ActiveAttemptID    ID         `json:"active_attempt_id,omitempty"`
	CompletedAttemptID ID         `json:"completed_attempt_id,omitempty"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	CancelledAt        *time.Time `json:"cancelled_at,omitempty"`
	CancelReason       string     `json:"cancel_reason,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
}

type MandateStatus string

const (
	MandateActive     MandateStatus = "active"
	MandateRevoked    MandateStatus = "revoked"
	MandateSuperseded MandateStatus = "superseded"
)

type AuthorityKind string

const (
	ExplicitAuthority AuthorityKind = "local_user_explicit"
)

type Mandate struct {
	ID ID `json:"id"`
	Scope
	TaskID              ID            `json:"task_id"`
	TaskRevision        int64         `json:"task_revision"`
	AuthorityGeneration int64         `json:"authority_generation"`
	AuthorityKind       AuthorityKind `json:"authority_kind"`
	PolicyRevision      int64         `json:"policy_revision"`
	OriginMessageID     ID            `json:"origin_message_id,omitempty"`
	Objective           string        `json:"objective"`
	Description         string        `json:"description,omitempty"`
	Requirement         string        `json:"requirement,omitempty"`
	AssigneeMemberID    ID            `json:"assignee_member_id,omitempty"`
	Status              MandateStatus `json:"status"`
	RevokedAt           *time.Time    `json:"revoked_at,omitempty"`
	RevokeReason        string        `json:"revoke_reason,omitempty"`
	CreatedAt           time.Time     `json:"created_at"`
}

type AssignmentStatus string

const (
	AssignmentActive    AssignmentStatus = "active"
	AssignmentCompleted AssignmentStatus = "completed"
	AssignmentCancelled AssignmentStatus = "cancelled"
)

type Assignment struct {
	ID        ID               `json:"id"`
	ProjectID ID               `json:"project_id"`
	ChannelID ID               `json:"channel_id"`
	TaskID    ID               `json:"task_id"`
	MandateID ID               `json:"mandate_id"`
	MemberID  ID               `json:"member_id"`
	Status    AssignmentStatus `json:"status"`
	CreatedAt time.Time        `json:"created_at"`
	EndedAt   *time.Time       `json:"ended_at,omitempty"`
}

type WorkConstraintMode string

const (
	AppendWorkConstraint  WorkConstraintMode = "append"
	ReplaceWorkConstraint WorkConstraintMode = "replace"
)

type WorkInput struct {
	Content        string             `json:"content"`
	Constraint     string             `json:"constraint,omitempty"`
	ConstraintMode WorkConstraintMode `json:"constraint_mode,omitempty"`
}

type TaskWorkInput struct {
	ID ID `json:"id"`
	Scope
	Content          string    `json:"content"`
	Constraint       string    `json:"constraint,omitempty"`
	TaskID           ID        `json:"task_id"`
	TaskRevision     int64     `json:"task_revision"`
	AssignmentID     ID        `json:"assignment_id"`
	MandateID        ID        `json:"mandate_id"`
	WorkerMemberID   ID        `json:"worker_member_id"`
	SourceMessageID  ID        `json:"source_message_id,omitempty"`
	BeforeRevision   int64     `json:"before_revision,omitempty"`
	BeforeConstraint string    `json:"before_constraint,omitempty"`
	AfterRevision    int64     `json:"after_revision,omitempty"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
}

type ConstraintImpact struct {
	ID              ID        `json:"id"`
	InputID         ID        `json:"input_id"`
	TaskID          ID        `json:"task_id"`
	TaskRevision    int64     `json:"task_revision"`
	Kind            string    `json:"kind"`
	RefID           ID        `json:"ref_id"`
	NoticeMessageID ID        `json:"notice_message_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type TaskEvent struct {
	Kind    string    `json:"kind"`
	Actor   ID        `json:"actor,omitempty"`
	Target  ID        `json:"target,omitempty"`
	Body    string    `json:"body,omitempty"`
	Message ID        `json:"message,omitempty"`
	Run     ID        `json:"run,omitempty"`
	At      time.Time `json:"at"`
}

type TaskDetails struct {
	RetryExecutorSwitch *ExecutorSwitch         `json:"retry_executor_switch,omitempty"`
	Warnings            []TaskDependencyWarning `json:"warnings,omitempty"`
	Activity            []TaskEvent             `json:"activity,omitempty"`
	Task
	HandoverPending bool               `json:"handover_pending,omitempty"`
	Startable       bool               `json:"startable"`
	Mandate         *Mandate           `json:"mandate,omitempty"`
	Assignment      *Assignment        `json:"assignment,omitempty"`
	Impacts         []ConstraintImpact `json:"impacts"`
}

const TaskTextSourcesEvent = "task_text_sources"

type TaskTextSources struct {
	PriorRequestID       ID     `json:"prior_request_id,omitempty"`
	ObjectiveMessageID   ID     `json:"objective_message_id,omitempty"`
	ObjectiveRevision    int64  `json:"objective_revision,omitempty"`
	GoalSummary          string `json:"goal_summary,omitempty"`
	RequirementMessageID ID     `json:"requirement_message_id,omitempty"`
	RequirementRevision  int64  `json:"requirement_revision,omitempty"`
	RequirementQuote     string `json:"requirement_quote,omitempty"`
}

type TaskTextOrigin struct {
	AuthorityKind AuthorityKind
	MessageID     ID
	ApprovedDraft bool
	TaskTextSources
}

type DecisionKind string

const (
	GeneralDecision       DecisionKind = "decision"
	UnblockDecision       DecisionKind = "unblock"
	ClarificationDecision DecisionKind = "clarification"
	HandoverDecision      DecisionKind = "handover"
)

type DecisionStatus string

const (
	DecisionOpen      DecisionStatus = "open"
	DecisionAnswered  DecisionStatus = "answered"
	DecisionWithdrawn DecisionStatus = "withdrawn"
)

type DecisionAction string

const (
	ContinueWork DecisionAction = "continue_work"
	ChooseOwner  DecisionAction = "choose_owner"
	HandoverTask DecisionAction = "handover_task"
)

type DecisionOption struct {
	Label    string `json:"label"`
	Effect   string `json:"effect,omitempty"`
	MemberID ID     `json:"member_id,omitempty"`
}

type DecisionQuestion struct {
	Permission     bool             `json:"permission,omitempty"`
	Items          []QuestionItem   `json:"items,omitempty"`
	Text           string           `json:"text"`
	Facts          string           `json:"facts,omitempty"`
	Options        []DecisionOption `json:"options,omitempty"`
	Recommended    *int             `json:"recommended,omitempty"`
	Action         DecisionAction   `json:"action,omitempty"`
	PolicyRevision int64            `json:"policy_revision,omitempty"`
	RequestedTask  *TaskInput       `json:"requested_task,omitempty"`
}

type AnswerProgress string

const (
	AnswerSaved    AnswerProgress = "saved"
	AnswerReceived AnswerProgress = "received"
	AnswerResumed  AnswerProgress = "resumed"
)

type Decision struct {
	DirectChatID    ID     `json:"direct_chat_id,omitempty"`
	DirectChatTitle string `json:"direct_chat_title,omitempty"`
	BotID           ID     `json:"bot_id,omitempty"`
	SubareaID       ID     `json:"subarea_id,omitempty"`
	AuthorName      string `json:"author_name,omitempty"`
	ID              ID     `json:"id"`
	Scope
	ProjectName         string           `json:"project_name,omitempty"`
	ChannelName         string           `json:"channel_name,omitempty"`
	TaskID              ID               `json:"task_id,omitempty"`
	TaskRevision        int64            `json:"task_revision,omitempty"`
	AssignmentID        ID               `json:"assignment_id,omitempty"`
	MandateID           ID               `json:"mandate_id,omitempty"`
	AuthorityGeneration int64            `json:"authority_generation,omitempty"`
	OwnerMemberID       ID               `json:"owner_member_id,omitempty"`
	Kind                DecisionKind     `json:"kind"`
	Relay               string           `json:"relay"`
	Status              DecisionStatus   `json:"status"`
	SourceMessageID     ID               `json:"source_message_id"`
	AuthorMemberID      ID               `json:"author_member_id"`
	AuthorTurnID        ID               `json:"author_turn_id,omitempty"`
	Version             int64            `json:"version"`
	Question            DecisionQuestion `json:"question"`
	AnswerID            ID               `json:"answer_id,omitempty"`
	AnswerProgress      AnswerProgress   `json:"answer_progress,omitempty"`
	AnswerText          string           `json:"answer_text,omitempty"`
	AnswerOptionIndex   *int             `json:"answer_option_index,omitempty"`
	Answers             []QuestionAnswer `json:"answers,omitempty"`
	AnswerMessageID     ID               `json:"answer_message_id,omitempty"`
	CreatedAt           time.Time        `json:"created_at"`
	ExpiresAt           *time.Time       `json:"expires_at,omitempty"`
	AnsweredAt          *time.Time       `json:"answered_at,omitempty"`
	WithdrawnAt         *time.Time       `json:"withdrawn_at,omitempty"`

	UnavailableOptionIndices []int            `json:"unavailable_option_indices,omitempty"`
	NativeReplyState         NativeReplyState `json:"native_reply_state,omitempty"`
}

type DecisionRef struct {
	ID ID
	Scope
}

type DecisionReport struct {
	DecisionID      ID
	DecisionVersion int64
	MemberID        ID
	TurnID          ID
	SourceMessageID ID
}

type AnswerInput struct {
	DirectSource *DirectAnswerSource `json:"direct_source,omitempty"`
	Permission   NativePermission    `json:"permission,omitempty"`
	ChatSource   *ChatAnswerSource   `json:"chat_source,omitempty"`
	Answers      []QuestionAnswer    `json:"answers,omitempty"`
	Version      int64               `json:"version"`
	Text         string              `json:"text,omitempty"`
	OptionIndex  *int                `json:"option_index,omitempty"`
	MemberID     ID                  `json:"member_id,omitempty"`
	Permanent    bool                `json:"permanent,omitempty"`
}
