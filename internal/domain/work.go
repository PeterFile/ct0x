package domain

import "time"

type TaskStatus string

const (
	TaskOpen            TaskStatus = "open"
	TaskHandoverPending TaskStatus = "handover_pending"
	TaskSubmitted       TaskStatus = "submitted"
	TaskAccepted        TaskStatus = "accepted"
	TaskCancelled       TaskStatus = "cancelled"
)

type TaskKind string

const (
	GeneralTask TaskKind = "general"
	CodingTask  TaskKind = "coding"
)

type DependencyCondition string

const (
	DependencySubmitted DependencyCondition = "submitted"
	DependencyVerified  DependencyCondition = "verified"
	DependencyAccepted  DependencyCondition = "accepted"
)

type ArtifactRef struct {
	ArtifactID ID `json:"artifact_id"`
	VersionID  ID `json:"version_id"`
}

type DependencyPin struct {
	ArtifactRef
	SubmissionID ID    `json:"submission_id"`
	TaskRevision int64 `json:"task_revision"`
}

type DependencyInput struct {
	SourceChannel
	DependencyTaskID ID                  `json:"dependency_task_id"`
	ReadyWhen        DependencyCondition `json:"ready_when"`
	Pin              *DependencyPin      `json:"pin,omitempty"`
}

type Dependency struct {
	DependencyInput
	CrossScopeAuthorizedBy ID         `json:"-"`
	TaskID                 ID         `json:"task_id"`
	ReboundFromVersionID   ID         `json:"rebound_from_version_id,omitempty"`
	ReboundAt              *time.Time `json:"rebound_at,omitempty"`
	SourceLossReceipt      ID         `json:"source_loss_receipt,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
}

type TaskInput struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Acceptance  string `json:"acceptance,omitempty"`

	AssigneeMemberID     ID                `json:"assignee_member_id,omitempty"`
	Kind                 TaskKind          `json:"kind,omitempty"`
	VerificationRequired bool              `json:"verification_required,omitempty"`
	WorkspaceWrite       bool              `json:"workspace_write,omitempty"`
	Dependencies         []DependencyInput `json:"dependencies,omitempty"`
}

type Task struct {
	ID        ID `json:"id"`
	ProjectID ID `json:"project_id"`
	ChannelID ID `json:"channel_id"`
	TaskInput
	Status              TaskStatus `json:"status"`
	Revision            int64      `json:"revision"`
	ActiveAttemptID     ID         `json:"active_attempt_id,omitempty"`
	CurrentSubmissionID ID         `json:"current_submission_id,omitempty"`
	CancelledAt         *time.Time `json:"cancelled_at,omitempty"`
	CancelReason        string     `json:"cancel_reason,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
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
	PolicyAuthority   AuthorityKind = "project_policy_preauth"
	RepairAuthority   AuthorityKind = "review_repair"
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
	ParentTaskID        ID            `json:"parent_task_id,omitempty"`
	ParentMandateID     ID            `json:"parent_mandate_id,omitempty"`
	Objective           string        `json:"objective"`
	Description         string        `json:"description,omitempty"`
	Acceptance          string        `json:"acceptance,omitempty"`
	AssigneeMemberID    ID            `json:"assignee_member_id,omitempty"`
	GrantIDs            []ID          `json:"grant_ids,omitempty"`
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

type WorkDirectoryLimit string

const (
	WorkDirectoryUnchanged WorkDirectoryLimit = "unchanged"
	WorkReadOnly           WorkDirectoryLimit = "read_only"
	WorkNoDirectory        WorkDirectoryLimit = "no_access"
)

type WorkInput struct {
	Content        string             `json:"content"`
	Constraint     string             `json:"constraint,omitempty"`
	ConstraintMode WorkConstraintMode `json:"constraint_mode,omitempty"`
	DirectoryLimit WorkDirectoryLimit `json:"directory_limit,omitempty"`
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
	ID                   ID        `json:"id"`
	InputID              ID        `json:"input_id"`
	TaskID               ID        `json:"task_id"`
	TaskRevision         int64     `json:"task_revision"`
	SourceTaskID         ID        `json:"source_task_id"`
	Kind                 string    `json:"kind"`
	RefID                ID        `json:"ref_id"`
	NoticeMessageID      ID        `json:"notice_message_id,omitempty"`
	AffectedSubmissionID ID        `json:"affected_submission_id,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
}

type AffectedTaskPin struct {
	Scope
	TaskID              ID
	TaskRevision        int64
	SourceTaskID        ID
	RefID               ID
	CurrentSubmissionID ID
}

type TaskLineage struct {
	ID ID `json:"id"`
	Scope
	Kind               string        `json:"kind"`
	ChildTaskID        ID            `json:"child_task_id"`
	ParentTaskID       ID            `json:"parent_task_id"`
	ParentTaskRevision int64         `json:"parent_task_revision"`
	ParentSubmissionID ID            `json:"parent_submission_id"`
	ParentReviewID     ID            `json:"parent_review_id"`
	ParentMandateID    ID            `json:"parent_mandate_id"`
	ChildMandateID     ID            `json:"child_mandate_id"`
	PolicyRevision     int64         `json:"policy_revision"`
	ArtifactVersions   []ArtifactRef `json:"artifact_versions"`
	CreatedAt          time.Time     `json:"created_at"`
}

type TaskDetails struct {
	Task
	Mandate    *Mandate           `json:"mandate,omitempty"`
	Assignment *Assignment        `json:"assignment,omitempty"`
	Pins       []Dependency       `json:"pins"`
	Lineage    []TaskLineage      `json:"lineage"`
	Impacts    []ConstraintImpact `json:"impacts"`
}

const TaskTextSourcesEvent = "task_text_sources"

type TaskTextSources struct {
	ObjectiveMessageID     ID     `json:"objective_message_id,omitempty"`
	ObjectiveRevision      int64  `json:"objective_revision,omitempty"`
	GoalSummary            string `json:"goal_summary,omitempty"`
	AcceptanceMessageID    ID     `json:"acceptance_message_id,omitempty"`
	AcceptanceRevision     int64  `json:"acceptance_revision,omitempty"`
	AcceptanceQuote        string `json:"acceptance_quote,omitempty"`
	PreparationDescription string `json:"preparation_description,omitempty"`
}

type TaskTextOrigin struct {
	MandateID     ID
	AuthorityKind AuthorityKind
	MessageID     ID
	ApprovedDraft bool
	Preparation   bool
	ParentTaskID  ID
	TaskTextSources
}

type PreparationNotice struct {
	MessageID ID

	Title       string
	Description string
	Acceptance  string
}

type SubmissionInput struct {
	AttemptID ID            `json:"attempt_id"`
	Summary   string        `json:"summary"`
	Artifacts []ArtifactRef `json:"artifacts,omitempty"`
}

type Submission struct {
	ID      ID   `json:"id"`
	Pending bool `json:"pending,omitempty"`
	SubmissionInput
	TaskID       ID        `json:"task_id"`
	TaskRevision int64     `json:"task_revision"`
	SubmittedBy  ID        `json:"submitted_by"`
	CreatedAt    time.Time `json:"created_at"`
}

type VerificationOutcome string

const (
	VerificationPending      VerificationOutcome = "pending"
	VerificationPassed       VerificationOutcome = "passed"
	VerificationFailed       VerificationOutcome = "failed"
	VerificationInconclusive VerificationOutcome = "inconclusive"
)

type VerificationInput struct {
	SubmissionID ID                  `json:"submission_id"`
	Kind         string              `json:"kind"`
	Outcome      VerificationOutcome `json:"outcome"`
	Evidence     string              `json:"evidence,omitempty"`
}

type VerificationCandidatePage struct {
	Page[Member]
	PendingItems     []Member `json:"pending_items,omitempty"`
	ChecksIncomplete bool     `json:"checks_incomplete,omitempty"`
}

type VerificationRequestInput struct {
	SubmissionID     ID `json:"submission_id"`
	VerifierMemberID ID `json:"verifier_member_id"`
}

type AutomaticVerification struct {
	Scope
	VerificationRequestInput
	NodeID         ExecutionNodeID
	Sequence       int64
	TaskID         ID
	PolicyID       ID
	PolicyRevision int64
}

const VerifierWakeupPrefix = "verification:"

type Verification struct {
	ID ID `json:"id"`
	VerificationInput
	TaskID               ID            `json:"task_id"`
	TaskRevision         int64         `json:"task_revision"`
	VerifierID           ID            `json:"verifier_id"`
	RequestID            ID            `json:"request_id,omitempty"`
	TurnID               ID            `json:"turn_id,omitempty"`
	AttemptID            ID            `json:"attempt_id,omitempty"`
	ExecutionState       RunState      `json:"execution_state,omitempty"`
	VerdictID            ID            `json:"verdict_id,omitempty"`
	Artifacts            []ArtifactRef `json:"artifacts,omitempty"`
	CreatedAt            time.Time     `json:"created_at"`
	PolicyID             ID            `json:"-"`
	DeliveryID           ID            `json:"-"`
	ArtifactReadSequence int64         `json:"-"`
	Automatic            bool          `json:"-"`
}

type ReviewOutcome string

const (
	ReviewAccepted ReviewOutcome = "accepted"
	ReviewRejected ReviewOutcome = "rejected"
)

type ReviewInput struct {
	SubmissionID ID            `json:"submission_id"`
	Outcome      ReviewOutcome `json:"outcome"`
	Reason       string        `json:"reason,omitempty"`
	Repair       bool          `json:"repair,omitempty"`
}

type Review struct {
	ID ID `json:"id"`
	ReviewInput
	TaskID       ID        `json:"task_id"`
	TaskRevision int64     `json:"task_revision"`
	ReviewedBy   ID        `json:"reviewed_by"`
	RepairTaskID ID        `json:"repair_task_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type PublishInput struct {
	ArtifactID        ID      `json:"artifact_id,omitempty"`
	Name              string  `json:"name"`
	Content           *string `json:"content,omitempty"`
	Path              string  `json:"path,omitempty"`
	ExpectedVersionID ID      `json:"expected_version_id,omitempty"`
	SourceTaskID      ID      `json:"task_id,omitempty"`
	WriteGrantID      ID      `json:"write_grant_id,omitempty"`
	WritePath         string  `json:"write_path,omitempty"`
	ExpectedHash      string  `json:"expected_hash,omitempty"`
}

func (in PublishInput) HasSingleSource() bool {
	return (in.Content != nil) != (in.Path != "")
}

type Artifact struct {
	ID               ID                `json:"id"`
	ProjectID        ID                `json:"project_id"`
	ChannelID        ID                `json:"channel_id"`
	Name             string            `json:"name"`
	CurrentVersionID ID                `json:"current_version_id"`
	Versions         []ArtifactVersion `json:"versions,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
}

type ArtifactVersion struct {
	ID                ID        `json:"id"`
	ArtifactID        ID        `json:"artifact_id"`
	SourceTaskID      ID        `json:"task_id,omitempty"`
	SourceOperationID ID        `json:"source_operation_id,omitempty"`
	AuthorID          ID        `json:"author_id"`
	BlobHash          string    `json:"blob_hash"`
	Size              int64     `json:"size"`
	ExpectedVersionID ID        `json:"expected_version_id,omitempty"`
	ObservedVersionID ID        `json:"observed_version_id,omitempty"`
	Applied           bool      `json:"applied"`
	CreatedAt         time.Time `json:"created_at"`
}

type ArtifactContent struct {
	Version  ArtifactVersion `json:"version"`
	Content  string          `json:"content"`
	Encoding string          `json:"encoding"`
}

type ArtifactDiff struct {
	BaseVersionID ID     `json:"base_version_id"`
	VersionID     ID     `json:"version_id"`
	Diff          string `json:"diff"`
}

type DecisionKind string

const (
	GeneralDecision       DecisionKind = "decision"
	AuthorizationDecision DecisionKind = "authorization"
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
	ContinueWork      DecisionAction = "continue_work"
	AuthorizeWork     DecisionAction = "authorize_work"
	RebindDependency  DecisionAction = "rebind_dependency"
	ReviewSubmission  DecisionAction = "review_submission"
	ConfirmExperience DecisionAction = "confirm_experience"
	HandoverTask      DecisionAction = "handover_task"
)

type DecisionOption struct {
	Label              string `json:"label"`
	Effect             string `json:"effect,omitempty"`
	MemberID           ID     `json:"member_id,omitempty"`
	GrantID            ID     `json:"grant_id,omitempty"`
	ProjectFingerprint string `json:"project_fingerprint,omitempty"`
}

type DecisionQuestion struct {
	Items            []QuestionItem          `json:"items,omitempty"`
	Text             string                  `json:"text"`
	Facts            string                  `json:"facts,omitempty"`
	Options          []DecisionOption        `json:"options,omitempty"`
	Recommended      *int                    `json:"recommended,omitempty"`
	Action           DecisionAction          `json:"action,omitempty"`
	PolicyRevision   int64                   `json:"policy_revision,omitempty"`
	PolicyOperation  PolicyOperation         `json:"policy_operation,omitempty"`
	RequestedTask    *TaskInput              `json:"requested_task,omitempty"`
	SubmissionID     ID                      `json:"submission_id,omitempty"`
	DependencyTaskID ID                      `json:"dependency_task_id,omitempty"`
	Pin              *DependencyPin          `json:"pin,omitempty"`
	Experience       *ExperienceConfirmation `json:"experience,omitempty"`
}

type ExperienceConfirmation struct {
	Candidate        ExperienceInput `json:"candidate"`
	SourceCorrection int64           `json:"source_correction"`
	PolicyID         ID              `json:"policy_id,omitempty"`
	TaskRevision     int64           `json:"task_revision,omitempty"`
}

type DecisionReviewReceipt struct {
	Outcome ReviewOutcome `json:"outcome"`
	Reason  string        `json:"reason,omitempty"`
	Repair  bool          `json:"repair,omitempty"`
}

type SubmissionReceipt struct {
	TaskID          ID                     `json:"task_id"`
	TaskRevision    int64                  `json:"task_revision"`
	SubmissionID    ID                     `json:"submission_id"`
	SourceMessageID ID                     `json:"source_message_id"`
	AnswerMessageID ID                     `json:"answer_message_id,omitempty"`
	AnswerReview    *DecisionReviewReceipt `json:"answer_review,omitempty"`
	Pending         bool                   `json:"pending"`
	Verifications   []VerificationOutcome  `json:"verifications"`
}

type DecisionWorktree struct {
	AttemptID ID     `json:"attempt_id"`
	Revision  string `json:"revision"`
}

type Decision struct {
	AuthorName string `json:"author_name,omitempty"`
	ID         ID     `json:"id"`
	Scope
	ProjectName         string            `json:"project_name,omitempty"`
	ChannelName         string            `json:"channel_name,omitempty"`
	TaskID              ID                `json:"task_id,omitempty"`
	TaskRevision        int64             `json:"task_revision,omitempty"`
	Worktree            *DecisionWorktree `json:"worktree,omitempty"`
	AssignmentID        ID                `json:"assignment_id,omitempty"`
	MandateID           ID                `json:"mandate_id,omitempty"`
	AuthorityGeneration int64             `json:"authority_generation,omitempty"`
	OwnerMemberID       ID                `json:"owner_member_id,omitempty"`
	Kind                DecisionKind      `json:"kind"`
	Relay               string            `json:"relay"`
	Status              DecisionStatus    `json:"status"`
	SourceMessageID     ID                `json:"source_message_id"`
	AuthorMemberID      ID                `json:"author_member_id"`
	AuthorTurnID        ID                `json:"author_turn_id,omitempty"`
	Version             int64             `json:"version"`
	Question            DecisionQuestion  `json:"question"`
	AnswerID            ID                `json:"answer_id,omitempty"`
	AnswerText          string            `json:"answer_text,omitempty"`
	AnswerOptionIndex   *int              `json:"answer_option_index,omitempty"`
	Answers             []QuestionAnswer  `json:"answers,omitempty"`
	AnswerMessageID     ID                `json:"answer_message_id,omitempty"`
	CreatedAt           time.Time         `json:"created_at"`
	ExpiresAt           *time.Time        `json:"expires_at,omitempty"`
	AnsweredAt          *time.Time        `json:"answered_at,omitempty"`
	WithdrawnAt         *time.Time        `json:"withdrawn_at,omitempty"`

	UnavailableOptionIndices []int                  `json:"unavailable_option_indices,omitempty"`
	NativeReplyState         NativeReplyState       `json:"native_reply_state,omitempty"`
	AnswerReview             *DecisionReviewReceipt `json:"answer_review,omitempty"`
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
	Answers     []QuestionAnswer `json:"answers,omitempty"`
	Version     int64            `json:"version"`
	Text        string           `json:"text,omitempty"`
	OptionIndex *int             `json:"option_index,omitempty"`
	MemberID    ID               `json:"member_id,omitempty"`
	Permanent   bool             `json:"permanent,omitempty"`
	Review      *ReviewInput     `json:"review,omitempty"`
}
