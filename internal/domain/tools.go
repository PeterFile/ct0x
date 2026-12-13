package domain

import (
	"context"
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

type SkillInput struct {
	Name        string `json:"name"`
	Content     string `json:"content"`
	ProjectID   ID     `json:"project_id,omitempty"`
	ChannelID   ID     `json:"channel_id,omitempty"`
	PromoteFrom ID     `json:"promote_from,omitempty"`
}

type SkillSnapshot struct {
	ID            ID          `json:"id"`
	ProjectID     ID          `json:"project_id,omitempty"`
	ChannelID     ID          `json:"channel_id,omitempty"`
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	Source        SkillSource `json:"source"`
	SourceURI     string      `json:"source_uri"`
	ContentSHA256 string      `json:"content_sha256"`
	Compatibility string      `json:"compatibility,omitempty"`
	Tools         []string    `json:"tools,omitempty"`
	Resources     []string    `json:"resources,omitempty"`
	Content       string      `json:"content,omitempty"`
	Conflict      bool        `json:"conflict,omitempty"`
	CreatedAt     time.Time   `json:"created_at"`
	ObservedAt    time.Time   `json:"-"`
	SourceMissing bool        `json:"source_missing,omitempty"`
}

type SkillSourceChange struct {
	ID        ID
	ProjectID ID
}

type ExperienceInput struct {
	ChannelID ID `json:"channel_id"`

	Problem               string       `json:"problem"`
	Decision              string       `json:"decision"`
	Component             string       `json:"component"`
	ApplicableVersion     string       `json:"applicable_version"`
	Conditions            string       `json:"conditions,omitempty"`
	OriginalMessageID     ID           `json:"original_message_id"`
	ConfirmationMessageID ID           `json:"confirmation_message_id,omitempty"`
	ReviewID              ID           `json:"review_id,omitempty"`
	SubmissionID          ID           `json:"submission_id,omitempty"`
	TaskID                ID           `json:"task_id,omitempty"`
	Artifact              *ArtifactRef `json:"artifact,omitempty"`
}

type RetireExperienceInput struct {
	RetirementMessageID ID           `json:"retirement_message_id"`
	ReplacementVersion  string       `json:"replacement_version,omitempty"`
	ReviewID            ID           `json:"review_id,omitempty"`
	SubmissionID        ID           `json:"submission_id,omitempty"`
	TaskID              ID           `json:"task_id,omitempty"`
	Artifact            *ArtifactRef `json:"artifact,omitempty"`
}

type ShareExperienceInput struct {
	ChannelID ID `json:"channel_id,omitempty"`

	RecipientMemberID ID `json:"recipient_member_id"`
}

type ProjectExperience struct {
	ID        ID `json:"id"`
	ProjectID ID `json:"project_id"`
	ExperienceInput
	ConfirmedAt time.Time              `json:"confirmed_at"`
	SelectedAt  time.Time              `json:"selected_at"`
	RetiredAt   *time.Time             `json:"retired_at,omitempty"`
	Retirement  *RetireExperienceInput `json:"retirement,omitempty"`
}

const MemberMCPName = "aw_member"
const MemberMCPPath = "/api/v1/member-tools/mcp"
const MemberMCPVersion = "2025-06-18"
const MemberToolCount = 28
const VerifierMCPName = "aw_verifier"
const VerifierMCPPath = "/api/v1/verifier-tools/mcp"
const VerifierToolCount = 2

type ToolName string

const (
	ToolListMembers            ToolName = "list_members"
	ToolCreateMember           ToolName = "create_member"
	ToolSendMessage            ToolName = "send_message"
	ToolReadChannel            ToolName = "read_channel"
	ToolSearchHistory          ToolName = "search_history"
	ToolReadAttachment         ToolName = "read_attachment"
	ToolReadHistory            ToolName = "read_history"
	ToolPublishRunExplanation  ToolName = "publish_run_explanation"
	ToolCreateTask             ToolName = "create_task"
	ToolConfirmWorkInput       ToolName = "confirm_work_input"
	ToolReadTaskProgress       ToolName = "read_task_progress"
	ToolProposeTaskDecision    ToolName = "propose_task_decision"
	ToolDelegateWork           ToolName = "delegate_work"
	ToolHandbackWork           ToolName = "handback_work"
	ToolSubmitResult           ToolName = "submit_result"
	ToolPublishArtifact        ToolName = "publish_artifact"
	ToolReadWorkspaceFile      ToolName = "read_workspace_file"
	ToolWriteWorkspaceFile     ToolName = "write_workspace_file"
	ToolEditWorkspaceFile      ToolName = "edit_workspace_file"
	ToolDeleteWorkspaceFile    ToolName = "delete_workspace_file"
	ToolRenameWorkspaceFile    ToolName = "rename_workspace_file"
	ToolReadArtifact           ToolName = "read_artifact"
	ToolListWorkspaceDirectory ToolName = "list_workspace_directory"
	ToolSearchSkills           ToolName = "search_skills"
	ToolLoadSkill              ToolName = "load_skill"
	ToolSearchExperiences      ToolName = "search_project_experiences"
	ToolRecordExperience       ToolName = "record_project_experience"
	ToolCreateSkillDraft       ToolName = "create_skill_draft"
	ToolRecordVerification     ToolName = "record_verification"
)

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
	Content            string `json:"content"`
	ReplyToMessageID   ID     `json:"reply_to_message_id,omitempty"`
	RecipientMemberIDs []ID   `json:"recipient_member_ids,omitempty"`
}

type ToolSearchHistoryInput struct {
	ToolPage
	Query string `json:"query"`
}

type ToolReadHistoryInput struct {
	ToolPage
	MessageID ID `json:"message_id,omitempty"`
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
	SourceMessageID     ID              `json:"source_message_id,omitempty"`
	ObjectiveMessageID  ID              `json:"objective_message_id,omitempty"`
	AcceptanceMessageID ID              `json:"acceptance_message_id,omitempty"`
	AcceptanceQuote     string          `json:"acceptance_quote,omitempty"`
	WorkspaceNeed       PolicyOperation `json:"workspace_need,omitempty"`
	GrantID             ID              `json:"grant_id,omitempty"`
	Title               string          `json:"title"`
	Description         string          `json:"description,omitempty"`
	Acceptance          string          `json:"acceptance,omitempty"`
}

type ToolProposeDecisionInput struct {
	ToolWrite
	Items           []QuestionItem   `json:"items,omitempty"`
	TaskID          ID               `json:"task_id,omitempty"`
	Question        string           `json:"question"`
	Facts           string           `json:"facts,omitempty"`
	Options         []DecisionOption `json:"options,omitempty"`
	Recommended     *int             `json:"recommended,omitempty"`
	PolicyOperation PolicyOperation  `json:"policy_operation,omitempty"`
}

type ToolDelegateInput struct {
	ToolWrite
	TaskID ID `json:"task_id"`
	DelegationInput
}

type DelegationInput struct {
	DelegateMemberID ID                        `json:"delegate_member_id"`
	Question         string                    `json:"question"`
	Artifacts        []ArtifactRef             `json:"artifacts,omitempty"`
	DirectoryRead    *DelegationDirectoryInput `json:"directory_read,omitempty"`
	DirectoryWrite   *DelegationDirectoryInput `json:"directory_write,omitempty"`
}

type DelegationDirectoryInput struct {
	GrantID ID     `json:"grant_id"`
	Path    string `json:"path"`
}

type DelegationDirectoryRead struct {
	DelegationDirectoryInput
	ParentRoot   string          `json:"-"`
	ParentKey    string          `json:"-"`
	RootKey      string          `json:"-"`
	ResolvedRoot string          `json:"-"`
	NodeID       ExecutionNodeID `json:"-"`
	Writable     bool            `json:"-"`
}

type WorkDelegation struct {
	ID ID `json:"id"`
	Scope
	TaskID              ID                       `json:"task_id"`
	TaskRevision        int64                    `json:"task_revision"`
	AssignmentID        ID                       `json:"assignment_id"`
	MandateID           ID                       `json:"mandate_id"`
	AuthorityGeneration int64                    `json:"authority_generation"`
	OwnerMemberID       ID                       `json:"owner_member_id"`
	ParentDelegationID  ID                       `json:"parent_delegation_id,omitempty"`
	DelegatorMemberID   ID                       `json:"delegator_member_id,omitempty"`
	Depth               int                      `json:"depth,omitempty"`
	AuthorID            ID                       `json:"author_id"`
	AuthorTurnID        ID                       `json:"author_turn_id"`
	AuthorAttemptID     ID                       `json:"author_attempt_id,omitempty"`
	DelegateMemberID    ID                       `json:"delegate_member_id"`
	Question            string                   `json:"question"`
	Artifacts           []ArtifactRef            `json:"artifacts,omitempty"`
	DirectoryRead       *DelegationDirectoryRead `json:"directory_read,omitempty"`
	DirectoryWrite      *DelegationDirectoryRead `json:"directory_write,omitempty"`
	NoticeMessageID     ID                       `json:"notice_message_id,omitempty"`
	Status              string                   `json:"status"`
	CreatedAt           time.Time                `json:"created_at"`
	DeliveryID          ID                       `json:"delivery_id,omitempty"`
	MaxDelegations      int                      `json:"-"`
	Notice              string                   `json:"notice,omitempty"`
}

func (d WorkDelegation) Directory() *DelegationDirectoryRead {
	if d.DirectoryWrite != nil {
		return d.DirectoryWrite
	}
	return d.DirectoryRead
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
	Report    string        `json:"report"`
	Artifacts []ArtifactRef `json:"artifacts,omitempty"`
}

type WorkReport struct {
	ID ID `json:"id"`
	Scope
	TaskID              ID            `json:"task_id"`
	TaskRevision        int64         `json:"task_revision"`
	DelegationID        ID            `json:"delegation_id,omitempty"`
	AssignmentID        ID            `json:"assignment_id"`
	MandateID           ID            `json:"mandate_id"`
	MemberID            ID            `json:"member_id"`
	AuthorID            ID            `json:"author_id"`
	AuthorTurnID        ID            `json:"author_turn_id"`
	AuthorAttemptID     ID            `json:"author_attempt_id,omitempty"`
	Kind                string        `json:"kind"`
	Report              string        `json:"report"`
	Artifacts           []ArtifactRef `json:"artifacts,omitempty"`
	NoticeMessageID     ID            `json:"notice_message_id,omitempty"`
	CreatedAt           time.Time     `json:"created_at"`
	DeliveryID          ID            `json:"delivery_id,omitempty"`
	CoordinatorMemberID ID            `json:"coordinator_member_id,omitempty"`
	AuthorityGeneration int64         `json:"authority_generation"`
}

type ToolRecordVerificationInput struct {
	ToolWrite
	Outcome  VerificationOutcome `json:"outcome"`
	Evidence string              `json:"evidence"`
}

type ToolSubmitInput struct {
	ToolWrite
	TaskAssertion *ID           `json:"task_id,omitempty"`
	Summary       string        `json:"summary"`
	Artifacts     []ArtifactRef `json:"artifacts,omitempty"`
}

type ToolPublishInput struct {
	ToolWrite
	PublishInput
}

type ToolWriteWorkspaceFileInput struct {
	ToolWrite
	WriteGrantID ID     `json:"write_grant_id"`
	Path         string `json:"path"`
	Content      string `json:"content"`
	ExpectedHash string `json:"expected_hash,omitempty"`
	Revision     string `json:"revision,omitempty"`
}

type ToolEditWorkspaceFileInput struct {
	ToolWrite
	WriteGrantID ID     `json:"write_grant_id"`
	Path         string `json:"path"`
	ExpectedHash string `json:"expected_hash,omitempty"`
	Revision     string `json:"revision,omitempty"`
	Base64       string `json:"base64"`
	Offset       int64  `json:"offset,omitempty"`
	DeleteBytes  int64  `json:"delete_bytes,omitempty"`
}

type ToolDeleteWorkspaceFileInput struct {
	ToolWrite
	WriteGrantID ID     `json:"write_grant_id"`
	Path         string `json:"path"`
	Revision     string `json:"revision"`
}

type ToolRenameWorkspaceFileInput struct {
	ToolWrite
	WriteGrantID ID     `json:"write_grant_id"`
	Path         string `json:"path"`
	Revision     string `json:"revision"`
	Destination  string `json:"destination"`
}

type ToolWorkspaceFileMutationResult struct {
	OperationID ID     `json:"operation_id"`
	Path        string `json:"path"`
	Destination string `json:"destination,omitempty"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

type ToolWriteWorkspaceFileResult = ToolWorkspaceFileMutationResult
type ToolEditWorkspaceFileResult = ToolWorkspaceFileMutationResult
type ToolDeleteWorkspaceFileResult = ToolWorkspaceFileMutationResult
type ToolRenameWorkspaceFileResult = ToolWorkspaceFileMutationResult

type ToolReadArtifactInput struct {
	ArtifactRef
	ReadGrantID ID `json:"read_grant_id,omitempty"`
}

type ToolReadWorkspaceFileInput struct {
	ReadGrantID ID     `json:"read_grant_id"`
	Path        string `json:"path"`
	Offset      *int64 `json:"offset,omitempty"`
	Length      int    `json:"length,omitempty"`
	Encoding    string `json:"encoding,omitempty"`
	Revision    string `json:"revision,omitempty"`
}

type ToolVerifierReadArtifactInput struct {
	ArtifactRef
	Offset   *int64 `json:"offset,omitempty"`
	Length   int    `json:"length,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	Revision string `json:"revision,omitempty"`
}

type ToolReadArtifactResult struct {
	*ArtifactContent
	ChunkSHA256 string `json:"chunk_sha256,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Offset      *int64 `json:"offset,omitempty"`
	NextOffset  *int64 `json:"next_offset,omitempty"`
}

type ToolReadWorkspaceFileResult struct {
	Path          string  `json:"path"`
	Text          *string `json:"text,omitempty"`
	Base64        *string `json:"base64,omitempty"`
	ChunkEncoding string  `json:"chunk_encoding"`
	FileSize      int64   `json:"file_size"`
	ChunkSHA256   string  `json:"chunk_sha256"`
	Revision      string  `json:"revision"`
	NextOffset    *int64  `json:"next_offset,omitempty"`
}

const MaxWorkspaceReadChunkBytes = 1 << 17

type ToolListWorkspaceDirectoryInput struct {
	ReadGrantID ID     `json:"read_grant_id"`
	Path        string `json:"path,omitempty"`
	Limit       int    `json:"limit,omitempty"`
	After       string `json:"after,omitempty"`
	Revision    string `json:"revision,omitempty"`
}

type WorkspaceDirectoryEntry struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}

type ToolListWorkspaceDirectoryResult struct {
	Path      string                    `json:"path"`
	Items     []WorkspaceDirectoryEntry `json:"items"`
	NextAfter string                    `json:"next_after,omitempty"`
	Revision  string                    `json:"revision"`
}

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
	Skill    SkillSnapshot `json:"skill"`
	Resource string        `json:"resource,omitempty"`
	Content  string        `json:"content"`
}

type ToolSearchExperiencesInput struct {
	ToolPage
	Query string `json:"query,omitempty"`
}

type ToolRecordExperienceInput struct {
	ToolWrite
	Problem               string       `json:"problem"`
	Decision              string       `json:"decision"`
	Component             string       `json:"component"`
	ApplicableVersion     string       `json:"applicable_version"`
	Conditions            string       `json:"conditions,omitempty"`
	OriginalMessageID     ID           `json:"original_message_id"`
	ConfirmationMessageID ID           `json:"confirmation_message_id,omitempty"`
	ReviewID              ID           `json:"review_id,omitempty"`
	SubmissionID          ID           `json:"submission_id,omitempty"`
	TaskID                ID           `json:"task_id,omitempty"`
	Artifact              *ArtifactRef `json:"artifact,omitempty"`
}

type ToolRecordExperienceResult struct {
	*ProjectExperience
	PendingConfirmation *Decision `json:"pending_confirmation,omitempty"`
}

type ToolCreateSkillDraftInput struct {
	ToolWrite
	Name    string `json:"name"`
	Content string `json:"content"`
}

type ToolResponseReceipt func(context.Context) error

type MemberCall struct {
	Name          ToolName
	Input         any
	PayloadSHA256 string
	DeferReceipt  func(ToolResponseReceipt) `json:"-"`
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
