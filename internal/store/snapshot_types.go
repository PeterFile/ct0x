package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

type TableDigest struct {
	RowCount int    `json:"row_count"`
	SHA256   string `json:"sha256"`
}

type DomainSnapshot struct {
	Workspaces              []WorkspaceRow
	Projects                []ProjectRow
	Channels                []ChannelRow
	ChannelMembers          []ChannelMemberRow
	ChannelPolicies         []ChannelPolicyRow
	WorkspaceGrants         []WorkspaceGrantRow
	ArtifactReadGrants      []ArtifactReadGrantRow
	Threads                 []ThreadRow
	ThreadStateRevisions    []ThreadStateRevisionRow
	ThreadCorrections       []ThreadCorrectionRow
	Messages                []MessageRow
	Deliveries              []DeliveryRow
	Wakeups                 []WakeupRow
	ChannelDispatchIntents  []ChannelDispatchIntentRow
	ChannelDiscussions      []ChannelDiscussionRow
	ChannelDiscussionEvents []ChannelDiscussionEventRow
	Sessions                []SessionRow
	SkillSnapshots          []SkillSnapshotRow
	Turns                   []TurnRow
	TurnSkillBindings       []TurnSkillBindingRow
	RunExplanations         []RunExplanationRow
	Tasks                   []TaskRow
	TaskThreadLinks         []TaskThreadLinkRow
	Mandates                []MandateRow
	TaskDependencies        []TaskDependencyRow
	TaskLineage             []TaskLineageRow
	Assignments             []AssignmentRow
	Attempts                []AttemptRow
	TaskWorkInputs          []TaskWorkInputRow
	TaskWorkDelegations     []TaskWorkDelegationRow
	TaskWorkReports         []TaskWorkReportRow
	TaskWorkHandbacks       []TaskWorkHandbackRow
	TaskConstraintImpacts   []TaskConstraintImpactRow
	Submissions             []SubmissionRow
	Verifications           []VerificationRow
	Reviews                 []ReviewRow
	Artifacts               []ArtifactRow
	ArtifactVersions        []ArtifactVersionRow
	SubmissionArtifacts     []SubmissionArtifactRow
	Decisions               []DecisionRow
	ResourceClaims          []ResourceClaimRow
	WorkspaceOperations     []WorkspaceOpRow
	ProjectExperiences      []ProjectExperienceRow
	IdempotencyKeys         []IdempotencyKeyRow
}

type WorkspaceRow struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault int    `json:"is_default"`
}

type ProjectRow struct {
	ID                string `json:"id"`
	WorkspaceID       string `json:"workspace_id"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	RootPath          string `json:"root_path"`
	NodeID            string `json:"node_id"`
	DefaultPolicyTier string `json:"default_policy_tier"`
	CreatedAt         string `json:"created_at"`
}

type ChannelRow struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
}

type ChannelMemberRow struct {
	ID               string  `json:"id"`
	ProjectID        string  `json:"project_id"`
	ChannelID        string  `json:"channel_id"`
	Name             string  `json:"name"`
	Role             string  `json:"role"`
	ProviderID       string  `json:"provider_id"`
	Model            string  `json:"model"`
	ThinkingLevel    string  `json:"thinking_level"`
	Lifecycle        string  `json:"lifecycle"`
	CreatorID        string  `json:"creator_id"`
	OwnerID          string  `json:"owner_id"`
	Status           string  `json:"status"`
	Workspace        string  `json:"workspace"`
	JoinKind         string  `json:"join_kind"`
	PresetTemplateID string  `json:"preset_template_id"`
	OriginMessageID  *string `json:"origin_message_id"`
	CreatedAt        string  `json:"created_at"`
}

type ChannelPolicyRow struct {
	ID                        string  `json:"id"`
	ProjectID                 string  `json:"project_id"`
	ChannelID                 string  `json:"channel_id"`
	ThreadID                  *string `json:"thread_id"`
	Revision                  int     `json:"revision"`
	IsCurrent                 int     `json:"is_current"`
	Tier                      string  `json:"tier"`
	Enabled                   int     `json:"enabled"`
	AllowPreparation          int     `json:"allow_preparation"`
	AllowAutoText             int     `json:"allow_auto_text"`
	AllowWorkspaceChanges     int     `json:"allow_workspace_changes"`
	ScopeKind                 string  `json:"scope_kind"`
	InvestigationScopeJSON    string  `json:"investigation_scope_json"`
	MaxAdmissions             int     `json:"max_admissions"`
	MaxInviteHops             int     `json:"max_invite_hops"`
	MaxMembers                int     `json:"max_members"`
	AllowZeroMemberPreset     int     `json:"allow_zero_member_preset"`
	AllowZeroMemberCreate     int     `json:"allow_zero_member_create"`
	PresetCatalogJSON         string  `json:"preset_catalog_json"`
	CoordinatorMemberID       *string `json:"coordinator_member_id"`
	AllowedWorkerIDsJSON      string  `json:"allowed_worker_ids_json"`
	PreauthorizationMessageID *string `json:"preauthorization_message_id"`
	CommandSourceID           string  `json:"command_source_id"`
	AuthorizedBy              string  `json:"authorized_by"`
	CreatedAt                 string  `json:"created_at"`
}

type WorkspaceGrantRow struct {
	ID           string  `json:"id"`
	ProjectID    string  `json:"project_id"`
	ChannelID    string  `json:"channel_id"`
	MemberID     string  `json:"member_id"`
	Root         string  `json:"root"`
	ResolvedRoot string  `json:"resolved_root"`
	ResourceKey  string  `json:"resource_key"`
	Scope        string  `json:"scope"`
	NodeID       string  `json:"node_id"`
	AuthorizedBy string  `json:"authorized_by"`
	Status       string  `json:"status"`
	CreatedAt    string  `json:"created_at"`
	RevokedAt    *string `json:"revoked_at"`
	RevokedBy    *string `json:"revoked_by"`
}

type ArtifactReadGrantRow struct {
	ID                string  `json:"id"`
	ProjectID         string  `json:"project_id"`
	ChannelID         string  `json:"channel_id"`
	ThreadID          string  `json:"thread_id"`
	DeliveryID        *string `json:"delivery_id"`
	MessageID         *string `json:"message_id"`
	RecipientMemberID string  `json:"recipient_member_id"`
	ArtifactID        string  `json:"artifact_id"`
	VersionID         string  `json:"version_id"`
	AuthorizedBy      string  `json:"authorized_by"`
	Status            string  `json:"status"`
	CreatedAt         string  `json:"created_at"`
	RevokedAt         *string `json:"revoked_at"`
}

type ThreadRow struct {
	ID              string  `json:"id"`
	ProjectID       string  `json:"project_id"`
	ChannelID       string  `json:"channel_id"`
	TopicKey        string  `json:"topic_key"`
	Title           string  `json:"title"`
	IssueID         string  `json:"issue_id"`
	Status          string  `json:"status"`
	OriginMessageID *string `json:"origin_message_id"`
	CreatedAt       string  `json:"created_at"`
}

type ThreadStateRevisionRow struct {
	ProjectID                string  `json:"project_id"`
	ChannelID                string  `json:"channel_id"`
	ThreadID                 string  `json:"thread_id"`
	TaskID                   string  `json:"task_id"`
	TaskRevision             int     `json:"task_revision"`
	Revision                 int     `json:"revision"`
	IsHead                   int     `json:"is_head"`
	Slot                     int     `json:"slot"`
	Kind                     string  `json:"kind"`
	Content                  string  `json:"content"`
	SourceID                 string  `json:"source_id"`
	SourceMessageID          *string `json:"source_message_id"`
	SourceSequence           int64   `json:"source_sequence"`
	ConfirmedAt              string  `json:"confirmed_at"`
	ConfirmedAtCorrectionTip int     `json:"confirmed_at_correction_tip"`
	InvalidatesRevision      *int    `json:"invalidates_revision"`
	CoveredThroughMessageID  *string `json:"covered_through_message_id"`
	CoveredThroughSequence   *int64  `json:"covered_through_sequence"`
}

type ThreadCorrectionRow struct {
	Sequence          int64   `json:"sequence"`
	ID                string  `json:"id"`
	ProjectID         string  `json:"project_id"`
	ChannelID         string  `json:"channel_id"`
	CommandMessageID  string  `json:"command_message_id"`
	TargetMessageID   *string `json:"target_message_id"`
	OriginalThreadID  *string `json:"original_thread_id"`
	PreviousThreadID  *string `json:"previous_thread_id"`
	EffectiveThreadID *string `json:"effective_thread_id"`
	Question          string  `json:"question"`
	CreatedAt         string  `json:"created_at"`
}

type MessageRow struct {
	Sequence         int64   `json:"sequence"`
	ID               string  `json:"id"`
	ProjectID        string  `json:"project_id"`
	ChannelID        string  `json:"channel_id"`
	ThreadID         string  `json:"thread_id"`
	SenderID         string  `json:"sender_id"`
	SourceKind       string  `json:"source_kind"`
	CommandSourceID  string  `json:"command_source_id"`
	Content          string  `json:"content"`
	ReplyToMessageID *string `json:"reply_to_message_id"`
	QuoteExcerpt     string  `json:"quote_excerpt"`
	QuotedSourceKind string  `json:"quoted_source_kind"`
	CreatedAt        string  `json:"created_at"`
}

type DeliveryRow struct {
	ID                string  `json:"id"`
	ProjectID         string  `json:"project_id"`
	ChannelID         string  `json:"channel_id"`
	ThreadID          string  `json:"thread_id"`
	MessageID         string  `json:"message_id"`
	RecipientMemberID string  `json:"recipient_member_id"`
	State             string  `json:"state"`
	Error             string  `json:"error"`
	CreatedAt         string  `json:"created_at"`
	AckedAt           *string `json:"acked_at"`
}

type WakeupRow struct {
	ID         string `json:"id"`
	ProjectID  string `json:"project_id"`
	ChannelID  string `json:"channel_id"`
	ThreadID   string `json:"thread_id"`
	DeliveryID string `json:"delivery_id"`
	MemberID   string `json:"member_id"`
	Reason     string `json:"reason"`
	State      string `json:"state"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type ChannelDispatchIntentRow struct {
	Sequence            int64   `json:"sequence"`
	MessageID           string  `json:"message_id"`
	SourceID            string  `json:"source_id"`
	ProjectID           string  `json:"project_id"`
	ChannelID           string  `json:"channel_id"`
	ThreadID            string  `json:"thread_id"`
	State               string  `json:"state"`
	DeliveryID          *string `json:"delivery_id"`
	RecipientMemberID   *string `json:"recipient_member_id"`
	RouteKind           *string `json:"route_kind"`
	JoinNoticeMessageID *string `json:"join_notice_message_id"`
	CompletedAt         *string `json:"completed_at"`
	CreatedAt           string  `json:"created_at"`
}

type ChannelDiscussionRow struct {
	OriginMessageID               string  `json:"origin_message_id"`
	ProjectID                     string  `json:"project_id"`
	ChannelID                     string  `json:"channel_id"`
	ThreadID                      string  `json:"thread_id"`
	RootInviterID                 string  `json:"root_inviter_id"`
	MaxInviteHops                 int     `json:"max_invite_hops"`
	MaxTargetedWakes              int     `json:"max_targeted_wakes"`
	WorkReturnInvitationMessageID *string `json:"work_return_invitation_message_id"`
	WorkReturnHandbackID          *string `json:"work_return_handback_id"`
	WorkReturnMessageID           *string `json:"work_return_message_id"`
	WorkReturnDeliveryID          *string `json:"work_return_delivery_id"`
	WorkReturnedAt                *string `json:"work_returned_at"`
	CreatedAt                     string  `json:"created_at"`
}

type ChannelDiscussionEventRow struct {
	MessageID           string  `json:"message_id"`
	OriginMessageID     string  `json:"origin_message_id"`
	ProjectID           string  `json:"project_id"`
	ChannelID           string  `json:"channel_id"`
	ThreadID            string  `json:"thread_id"`
	Step                int     `json:"step"`
	SourceMessageID     string  `json:"source_message_id"`
	Kind                string  `json:"kind"`
	ActorID             string  `json:"actor_id"`
	RecipientID         *string `json:"recipient_id"`
	DeliveryID          *string `json:"delivery_id"`
	RelatedInvitationID *string `json:"related_invitation_id"`
	ExpectedReply       string  `json:"expected_reply"`
	MessageJSON         string  `json:"message_json"`
	CreatedAt           string  `json:"created_at"`
}

type SessionRow struct {
	ID                   string  `json:"id"`
	ProjectID            string  `json:"project_id"`
	ChannelID            string  `json:"channel_id"`
	ThreadID             string  `json:"thread_id"`
	MemberID             string  `json:"member_id"`
	ProviderID           string  `json:"provider_id"`
	NativeSessionID      string  `json:"native_session_id"`
	Purpose              string  `json:"purpose"`
	ProfileSHA256        *string `json:"profile_sha256"`
	BindingJSON          *string `json:"binding_json"`
	NativeRefJSON        *string `json:"native_ref_json"`
	ResumedFromSessionID *string `json:"resumed_from_session_id"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`
}

type SkillSnapshotRow struct {
	ID            string  `json:"id"`
	ProjectID     *string `json:"project_id"`
	ChannelID     *string `json:"channel_id"`
	Name          string  `json:"name"`
	SourceKind    string  `json:"source_kind"`
	SourceURI     string  `json:"source_uri"`
	ContentSHA256 string  `json:"content_sha256"`
	MetadataJSON  string  `json:"metadata_json"`
	CreatedAt     string  `json:"created_at"`
}

type TurnRow struct {
	ID                       string  `json:"id"`
	ProjectID                string  `json:"project_id"`
	ChannelID                string  `json:"channel_id"`
	ThreadID                 string  `json:"thread_id"`
	DeliveryID               string  `json:"delivery_id"`
	WakeupID                 string  `json:"wakeup_id"`
	SessionID                *string `json:"session_id"`
	MemberID                 string  `json:"member_id"`
	ClaimToken               string  `json:"claim_token"`
	State                    string  `json:"state"`
	NativeSessionID          string  `json:"native_session_id"`
	ExternalPID              int     `json:"external_pid"`
	ExternalPGID             int     `json:"external_pgid"`
	ExternalProcessStartedAt string  `json:"external_process_started_at"`
	ExternalBootID           string  `json:"external_boot_id"`
	AcceptedAt               *string `json:"accepted_at"`
	CancelRequestedAt        *string `json:"cancel_requested_at"`
	CandidateText            string  `json:"candidate_text"`
	CandidateTerminal        string  `json:"candidate_terminal"`
	ReplyMessageID           string  `json:"reply_message_id"`
	Reason                   string  `json:"reason"`
	ReceiptJSON              string  `json:"receipt_json"`
	CreatedAt                string  `json:"created_at"`
	UpdatedAt                string  `json:"updated_at"`
}

type TurnSkillBindingRow struct {
	TurnID          string `json:"turn_id"`
	SkillSnapshotID string `json:"skill_snapshot_id"`
	LoadedAt        string `json:"loaded_at"`
}

type RunExplanationRow struct {
	TurnID         string `json:"turn_id"`
	ProjectID      string `json:"project_id"`
	ChannelID      string `json:"channel_id"`
	ThreadID       string `json:"thread_id"`
	MemberID       string `json:"member_id"`
	IdempotencyKey string `json:"idempotency_key"`
	Text           string `json:"text"`
	CreatedAt      string `json:"created_at"`
}

type TaskRow struct {
	ID                  string  `json:"id"`
	ProjectID           string  `json:"project_id"`
	ChannelID           string  `json:"channel_id"`
	Title               string  `json:"title"`
	Description         string  `json:"description"`
	Acceptance          string  `json:"acceptance"`
	AssigneeMemberID    *string `json:"assignee_member_id"`
	Status              string  `json:"status"`
	Revision            int     `json:"revision"`
	ActiveAttemptID     *string `json:"active_attempt_id"`
	CurrentSubmissionID *string `json:"current_submission_id"`
	CancelledAt         *string `json:"cancelled_at"`
	CancelReason        string  `json:"cancel_reason"`
	CreatedAt           string  `json:"created_at"`
}

type TaskThreadLinkRow struct {
	TaskID    string `json:"task_id"`
	ThreadID  string `json:"thread_id"`
	ProjectID string `json:"project_id"`
	ChannelID string `json:"channel_id"`
	LinkKind  string `json:"link_kind"`
	CreatedAt string `json:"created_at"`
}

type MandateRow struct {
	ID                      string  `json:"id"`
	ProjectID               string  `json:"project_id"`
	ChannelID               string  `json:"channel_id"`
	ThreadID                string  `json:"thread_id"`
	TaskID                  string  `json:"task_id"`
	TaskRevisionAtAdmission int     `json:"task_revision_at_admission"`
	AuthorityGeneration     int     `json:"authority_generation"`
	RoutingDecisionID       string  `json:"routing_decision_id"`
	RoutingKind             string  `json:"routing_kind"`
	RoutingReason           string  `json:"routing_reason"`
	OriginTriggerID         string  `json:"origin_trigger_id"`
	OriginMessageID         *string `json:"origin_message_id"`
	AuthorityKind           string  `json:"authority_kind"`
	AuthorizedBy            string  `json:"authorized_by"`
	Strength                string  `json:"strength"`
	PolicyRevision          string  `json:"policy_revision"`
	Objective               string  `json:"objective"`
	Description             string  `json:"description"`
	Acceptance              string  `json:"acceptance"`
	AssigneeMemberID        *string `json:"assignee_member_id"`
	DependencyIDsJSON       string  `json:"dependency_ids_json"`
	Status                  string  `json:"status"`
	RevokedAt               *string `json:"revoked_at"`
	RevokedBy               *string `json:"revoked_by"`
	RevokeReason            string  `json:"revoke_reason"`
	CreatedAt               string  `json:"created_at"`
}

type TaskDependencyRow struct {
	TaskID                   string  `json:"task_id"`
	DependencyTaskID         string  `json:"dependency_task_id"`
	ProjectID                string  `json:"project_id"`
	ChannelID                string  `json:"channel_id"`
	ReadyWhen                string  `json:"ready_when"`
	PinnedDependencyRevision *int    `json:"pinned_dependency_revision"`
	PinnedSubmissionID       *string `json:"pinned_submission_id"`
	PinnedArtifactID         *string `json:"pinned_artifact_id"`
	PinnedVersionID          *string `json:"pinned_version_id"`
	ReboundFromVersionID     *string `json:"rebound_from_version_id"`
	ReboundBy                *string `json:"rebound_by"`
	ReboundAt                *string `json:"rebound_at"`
	RebindDecisionID         *string `json:"rebind_decision_id"`
	CreatedAt                string  `json:"created_at"`
}

type TaskLineageRow struct {
	ID                       string  `json:"id"`
	ProjectID                string  `json:"project_id"`
	ChannelID                string  `json:"channel_id"`
	ThreadID                 string  `json:"thread_id"`
	Kind                     string  `json:"kind"`
	ChildTaskID              string  `json:"child_task_id"`
	ParentTaskID             string  `json:"parent_task_id"`
	ParentTaskRevision       int     `json:"parent_task_revision"`
	ParentSubmissionID       string  `json:"parent_submission_id"`
	ParentReviewID           string  `json:"parent_review_id"`
	ParentMandateID          string  `json:"parent_mandate_id"`
	ChildMandateID           string  `json:"child_mandate_id"`
	AuthorizationKind        string  `json:"authorization_kind"`
	AuthorizationSourceKind  string  `json:"authorization_source_kind"`
	AuthorizationSourceID    string  `json:"authorization_source_id"`
	AuthorizationMessageID   *string `json:"authorization_message_id"`
	PolicyRevision           int     `json:"policy_revision"`
	ParentArtifactVersionsJS string  `json:"parent_artifact_versions_json"`
	CreatedAt                string  `json:"created_at"`
}

type AssignmentRow struct {
	ID             string  `json:"id"`
	ProjectID      string  `json:"project_id"`
	ChannelID      string  `json:"channel_id"`
	TaskID         string  `json:"task_id"`
	MandateID      *string `json:"mandate_id"`
	WorkerMemberID string  `json:"worker_member_id"`
	RequestID      string  `json:"request_id"`
	DecisionID     string  `json:"decision_id"`
	Status         string  `json:"status"`
	CreatedAt      string  `json:"created_at"`
	EndedAt        *string `json:"ended_at"`
}

type AttemptRow struct {
	ID                string  `json:"id"`
	ProjectID         string  `json:"project_id"`
	ChannelID         string  `json:"channel_id"`
	TaskID            string  `json:"task_id"`
	TaskRevision      int     `json:"task_revision"`
	AssignmentID      *string `json:"assignment_id"`
	ActorID           string  `json:"actor_id"`
	TurnID            *string `json:"turn_id"`
	State             string  `json:"state"`
	CancelRequestedAt *string `json:"cancel_requested_at"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

type TaskWorkInputRow struct {
	ID                    string  `json:"id"`
	SourceID              string  `json:"source_id"`
	SourceMessageID       *string `json:"source_message_id"`
	ProjectID             string  `json:"project_id"`
	ChannelID             string  `json:"channel_id"`
	ThreadID              string  `json:"thread_id"`
	TaskID                string  `json:"task_id"`
	TaskRevision          int     `json:"task_revision"`
	MandateID             string  `json:"mandate_id"`
	AssignmentID          string  `json:"assignment_id"`
	WorkerMemberID        string  `json:"worker_member_id"`
	BeforeRevision        int     `json:"before_revision"`
	BeforeConstraint      string  `json:"before_constraint"`
	AfterRevision         int     `json:"after_revision"`
	AfterConstraint       string  `json:"after_constraint"`
	Content               string  `json:"content"`
	Status                string  `json:"status"`
	ConsumedTurnID        *string `json:"consumed_turn_id"`
	ConsumedAttemptID     *string `json:"consumed_attempt_id"`
	ConsumedAt            *string `json:"consumed_at"`
	ReturnedTurnID        *string `json:"returned_turn_id"`
	ReturnedAttemptID     *string `json:"returned_attempt_id"`
	ReturnedByMemberID    *string `json:"returned_by_member_id"`
	ReturnReason          string  `json:"return_reason"`
	ReturnQuestion        string  `json:"return_question"`
	ReturnNoticeMessageID *string `json:"return_notice_message_id"`
	ReturnDisposition     string  `json:"return_disposition"`
	ReturnPolicyRevision  int     `json:"return_policy_revision"`
	ReturnPolicySourceID  string  `json:"return_policy_source_id"`
	ReturnedAt            *string `json:"returned_at"`
	CreatedAt             string  `json:"created_at"`
}

type TaskWorkDelegationRow struct {
	ID                   string `json:"id"`
	ProjectID            string `json:"project_id"`
	ChannelID            string `json:"channel_id"`
	ThreadID             string `json:"thread_id"`
	TaskID               string `json:"task_id"`
	TaskRevision         int    `json:"task_revision"`
	AssignmentID         string `json:"assignment_id"`
	MandateID            string `json:"mandate_id"`
	AuthorityGeneration  int    `json:"authority_generation"`
	OwnerMemberID        string `json:"owner_member_id"`
	AuthorTurnID         string `json:"author_turn_id"`
	AuthorAttemptID      string `json:"author_attempt_id"`
	MemberID             string `json:"member_id"`
	Question             string `json:"question"`
	AllowThreadMessages  int    `json:"allow_thread_messages"`
	ArtifactVersionsJSON string `json:"artifact_versions_json"`
	MaxDelegations       int    `json:"max_delegations"`
	Ordinal              int    `json:"ordinal"`
	DeliveryID           string `json:"delivery_id"`
	CreatedAt            string `json:"created_at"`
}

type TaskWorkReportRow struct {
	ID             string  `json:"id"`
	DelegationID   string  `json:"delegation_id"`
	ProjectID      string  `json:"project_id"`
	ChannelID      string  `json:"channel_id"`
	ThreadID       string  `json:"thread_id"`
	TaskID         string  `json:"task_id"`
	WorkerMemberID string  `json:"worker_member_id"`
	SourceTurnID   string  `json:"source_turn_id"`
	Kind           string  `json:"kind"`
	Summary        string  `json:"summary"`
	Ordinal        int     `json:"ordinal"`
	DeliveryID     *string `json:"delivery_id"`
	CreatedAt      string  `json:"created_at"`
}

type TaskWorkHandbackRow struct {
	ID                  string `json:"id"`
	ProjectID           string `json:"project_id"`
	ChannelID           string `json:"channel_id"`
	ThreadID            string `json:"thread_id"`
	TaskID              string `json:"task_id"`
	TaskRevision        int    `json:"task_revision"`
	AssignmentID        string `json:"assignment_id"`
	MandateID           string `json:"mandate_id"`
	AuthorityGeneration int    `json:"authority_generation"`
	OwnerMemberID       string `json:"owner_member_id"`
	AuthorTurnID        string `json:"author_turn_id"`
	AuthorAttemptID     string `json:"author_attempt_id"`
	CoordinatorMemberID string `json:"coordinator_member_id"`
	Summary             string `json:"summary"`
	NoticeMessageID     string `json:"notice_message_id"`
	CreatedAt           string `json:"created_at"`
}

type TaskConstraintImpactRow struct {
	ID                   string  `json:"id"`
	InputID              string  `json:"input_id"`
	ProjectID            string  `json:"project_id"`
	ChannelID            string  `json:"channel_id"`
	SourceTaskID         string  `json:"source_task_id"`
	TaskID               string  `json:"task_id"`
	TaskRevision         int     `json:"task_revision"`
	Kind                 string  `json:"kind"`
	RefID                string  `json:"ref_id"`
	NoticeMessageID      *string `json:"notice_message_id"`
	PinReviewID          *string `json:"pin_review_id"`
	AffectedSubmissionID *string `json:"affected_submission_id"`
	CreatedAt            string  `json:"created_at"`
}

type SubmissionRow struct {
	ID              string  `json:"id"`
	ProjectID       string  `json:"project_id"`
	ChannelID       string  `json:"channel_id"`
	TaskID          string  `json:"task_id"`
	TaskRevision    int     `json:"task_revision"`
	AttemptID       string  `json:"attempt_id"`
	Summary         string  `json:"summary"`
	SubmittedBy     string  `json:"submitted_by"`
	NoticeMessageID *string `json:"notice_message_id"`
	CreatedAt       string  `json:"created_at"`
}

type VerificationRow struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	ChannelID    string `json:"channel_id"`
	TaskID       string `json:"task_id"`
	SubmissionID string `json:"submission_id"`
	VerifierID   string `json:"verifier_id"`
	Kind         string `json:"kind"`
	Outcome      string `json:"outcome"`
	EvidenceJSON string `json:"evidence_json"`
	CreatedAt    string `json:"created_at"`
}

type ReviewRow struct {
	ID              string  `json:"id"`
	ProjectID       string  `json:"project_id"`
	ChannelID       string  `json:"channel_id"`
	TaskID          string  `json:"task_id"`
	TaskRevision    int     `json:"task_revision"`
	SubmissionID    string  `json:"submission_id"`
	Outcome         string  `json:"outcome"`
	ReviewedBy      string  `json:"reviewed_by"`
	Reason          string  `json:"reason"`
	NoticeMessageID *string `json:"notice_message_id"`
	CreatedAt       string  `json:"created_at"`
}

type ArtifactRow struct {
	ID               string `json:"id"`
	ProjectID        string `json:"project_id"`
	ChannelID        string `json:"channel_id"`
	Name             string `json:"name"`
	CurrentVersionID string `json:"current_version_id"`
	CreatedAt        string `json:"created_at"`
}

type ArtifactVersionRow struct {
	ID                        string  `json:"id"`
	ArtifactID                string  `json:"artifact_id"`
	ProjectID                 string  `json:"project_id"`
	ChannelID                 string  `json:"channel_id"`
	SourceTaskID              *string `json:"source_task_id"`
	SourceOperationID         *string `json:"source_operation_id"`
	PublicationIdempotencyKey string  `json:"publication_idempotency_key"`
	AuthorID                  string  `json:"author_id"`
	BlobHash                  string  `json:"blob_hash"`
	Size                      int64   `json:"size"`
	ExpectedVersionID         *string `json:"expected_version_id"`
	ObservedVersionID         *string `json:"observed_version_id"`
	Applied                   int     `json:"applied"`
	CreatedAt                 string  `json:"created_at"`
}

type SubmissionArtifactRow struct {
	SubmissionID string `json:"submission_id"`
	ArtifactID   string `json:"artifact_id"`
	VersionID    string `json:"version_id"`
	ProjectID    string `json:"project_id"`
	ChannelID    string `json:"channel_id"`
}

type DecisionRow struct {
	ID                   string  `json:"id"`
	ProjectID            string  `json:"project_id"`
	ChannelID            string  `json:"channel_id"`
	ThreadID             string  `json:"thread_id"`
	TaskID               *string `json:"task_id"`
	TaskRevision         *int    `json:"task_revision"`
	AssignmentID         *string `json:"assignment_id"`
	MandateID            *string `json:"mandate_id"`
	AuthorityGeneration  *int    `json:"authority_generation"`
	OwnerMemberID        *string `json:"owner_member_id"`
	Kind                 string  `json:"kind"`
	Relay                string  `json:"relay"`
	RecipientID          string  `json:"recipient_id"`
	SourceMessageID      string  `json:"source_message_id"`
	Version              int     `json:"version"`
	QuestionJSON         string  `json:"question_json"`
	VersionHistoryJSON   string  `json:"version_history_json"`
	AuthorMemberID       string  `json:"author_member_id"`
	AuthorTurnID         *string `json:"author_turn_id"`
	ExpiresAt            *string `json:"expires_at"`
	Status               string  `json:"status"`
	AnswerID             *string `json:"answer_id"`
	AnswerActorID        *string `json:"answer_actor_id"`
	AnswerText           *string `json:"answer_text"`
	AnswerOptionIndex    *int    `json:"answer_option_index"`
	AnswerReplyMessageID *string `json:"answer_reply_message_id"`
	CreatedAt            string  `json:"created_at"`
	AnsweredAt           *string `json:"answered_at"`
	WithdrawnAt          *string `json:"withdrawn_at"`
}

type ResourceClaimRow struct {
	ResourceKey    string  `json:"resource_key"`
	ProjectID      string  `json:"project_id"`
	ChannelID      string  `json:"channel_id"`
	TurnID         string  `json:"turn_id"`
	AttemptID      *string `json:"attempt_id"`
	HolderMemberID string  `json:"holder_member_id"`
	AcquiredAt     string  `json:"acquired_at"`
}

type WorkspaceOpRow struct {
	Sequence       int64   `json:"sequence"`
	ID             string  `json:"id"`
	ProjectID      string  `json:"project_id"`
	ChannelID      string  `json:"channel_id"`
	TaskID         string  `json:"task_id"`
	TaskRevision   int     `json:"task_revision"`
	AssignmentID   string  `json:"assignment_id"`
	AttemptID      string  `json:"attempt_id"`
	TurnID         string  `json:"turn_id"`
	MemberID       string  `json:"member_id"`
	ResourceKey    string  `json:"resource_key"`
	IdempotencyKey string  `json:"idempotency_key"`
	RelativePath   string  `json:"relative_path"`
	Kind           string  `json:"kind"`
	ExpectedHash   string  `json:"expected_hash"`
	AfterHash      string  `json:"after_hash"`
	AfterSize      int64   `json:"after_size"`
	PreimageExists int     `json:"preimage_exists"`
	PreimageHash   string  `json:"preimage_hash"`
	PreimageSize   int64   `json:"preimage_size"`
	Outcome        string  `json:"outcome"`
	ObservedHash   string  `json:"observed_hash"`
	ObservedSize   int64   `json:"observed_size"`
	ErrorCode      string  `json:"error_code"`
	CreatedAt      string  `json:"created_at"`
	FinishedAt     *string `json:"finished_at"`
}

type ProjectExperienceRow struct {
	ID                     string  `json:"id"`
	WorkspaceID            string  `json:"workspace_id"`
	ProjectID              string  `json:"project_id"`
	ChannelID              string  `json:"channel_id"`
	ThreadID               string  `json:"thread_id"`
	Problem                string  `json:"problem"`
	Decision               string  `json:"decision"`
	Component              string  `json:"component"`
	ApplicableVersion      string  `json:"applicable_version"`
	Conditions             string  `json:"conditions"`
	OriginalMessageID      string  `json:"original_message_id"`
	ConfirmationMessageID  *string `json:"confirmation_message_id"`
	ReviewID               *string `json:"review_id"`
	SubmissionID           *string `json:"submission_id"`
	TaskID                 *string `json:"task_id"`
	ArtifactID             *string `json:"artifact_id"`
	VersionID              *string `json:"version_id"`
	ConfirmedAt            string  `json:"confirmed_at"`
	SelectedAt             string  `json:"selected_at"`
	RetirementID           *string `json:"retirement_id"`
	RetiredAt              *string `json:"retired_at"`
	RetirementMessageID    *string `json:"retirement_message_id"`
	ReplacementVersion     string  `json:"replacement_version"`
	RetirementReviewID     *string `json:"retirement_review_id"`
	RetirementSubmissionID *string `json:"retirement_submission_id"`
	RetirementTaskID       *string `json:"retirement_task_id"`
	RetirementArtifactID   *string `json:"retirement_artifact_id"`
	RetirementVersionID    *string `json:"retirement_version_id"`
	RetirementWitnessJSON  *string `json:"retirement_witness_json"`
}

type IdempotencyKeyRow struct {
	Operation      string `json:"operation"`
	ActorID        string `json:"actor_id"`
	ScopeID        string `json:"scope_id"`
	IdempotencyKey string `json:"idempotency_key"`
	PayloadSHA256  string `json:"payload_sha256"`
	RecordID       string `json:"record_id"`
	CreatedAt      string `json:"created_at"`
}

func ptrStr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func ptrInt(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

func ptrInt64(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func hashSlice[T any](items []T) TableDigest {
	if items == nil {
		items = []T{}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return TableDigest{
		RowCount: len(items),
		SHA256:   hex.EncodeToString(sum[:]),
	}
}

func (s *DomainSnapshot) Digests() map[string]TableDigest {
	return map[string]TableDigest{
		"workspaces":                hashSlice(s.Workspaces),
		"projects":                  hashSlice(s.Projects),
		"channels":                  hashSlice(s.Channels),
		"channel_members":           hashSlice(s.ChannelMembers),
		"channel_policies":          hashSlice(s.ChannelPolicies),
		"workspace_grants":          hashSlice(s.WorkspaceGrants),
		"artifact_read_grants":      hashSlice(s.ArtifactReadGrants),
		"threads":                   hashSlice(s.Threads),
		"thread_state_revisions":    hashSlice(s.ThreadStateRevisions),
		"thread_corrections":        hashSlice(s.ThreadCorrections),
		"messages":                  hashSlice(s.Messages),
		"deliveries":                hashSlice(s.Deliveries),
		"wakeups":                   hashSlice(s.Wakeups),
		"channel_dispatch_intents":  hashSlice(s.ChannelDispatchIntents),
		"channel_discussions":       hashSlice(s.ChannelDiscussions),
		"channel_discussion_events": hashSlice(s.ChannelDiscussionEvents),
		"sessions":                  hashSlice(s.Sessions),
		"skill_snapshots":           hashSlice(s.SkillSnapshots),
		"turns":                     hashSlice(s.Turns),
		"turn_skill_bindings":       hashSlice(s.TurnSkillBindings),
		"run_explanations":          hashSlice(s.RunExplanations),
		"tasks":                     hashSlice(s.Tasks),
		"task_thread_links":         hashSlice(s.TaskThreadLinks),
		"mandates":                  hashSlice(s.Mandates),
		"task_dependencies":         hashSlice(s.TaskDependencies),
		"task_lineage":              hashSlice(s.TaskLineage),
		"assignments":               hashSlice(s.Assignments),
		"attempts":                  hashSlice(s.Attempts),
		"task_work_inputs":          hashSlice(s.TaskWorkInputs),
		"task_work_delegations":     hashSlice(s.TaskWorkDelegations),
		"task_work_reports":         hashSlice(s.TaskWorkReports),
		"task_work_handbacks":       hashSlice(s.TaskWorkHandbacks),
		"task_constraint_impacts":   hashSlice(s.TaskConstraintImpacts),
		"submissions":               hashSlice(s.Submissions),
		"verifications":             hashSlice(s.Verifications),
		"reviews":                   hashSlice(s.Reviews),
		"artifacts":                 hashSlice(s.Artifacts),
		"artifact_versions":         hashSlice(s.ArtifactVersions),
		"submission_artifacts":      hashSlice(s.SubmissionArtifacts),
		"decisions":                 hashSlice(s.Decisions),
		"resource_claims":           hashSlice(s.ResourceClaims),
		"workspace_operations":      hashSlice(s.WorkspaceOperations),
		"project_experiences":       hashSlice(s.ProjectExperiences),
		"idempotency_keys":          hashSlice(s.IdempotencyKeys),
	}
}

func CompareDigests(pre, post map[string]TableDigest) (bool, []string) {
	keySet := make(map[string]struct{}, len(pre)+len(post))
	for k := range pre {
		keySet[k] = struct{}{}
	}
	for k := range post {
		keySet[k] = struct{}{}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var diffs []string
	for _, k := range keys {
		a, okA := pre[k]
		b, okB := post[k]
		if !okA || !okB || a.RowCount != b.RowCount || a.SHA256 != b.SHA256 {
			diffs = append(diffs, fmt.Sprintf("%s: pre=(rows=%d sha=%s) post=(rows=%d sha=%s)", k, a.RowCount, a.SHA256, b.RowCount, b.SHA256))
		}
	}
	return len(diffs) == 0, diffs
}
