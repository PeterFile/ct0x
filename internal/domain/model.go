package domain

import "time"

const SchemaRevision = "r12"

type ExecutionNodeID string

type ID string

const (
	LocalUser ID = "user"
	Platform  ID = "platform"
)

type Scope struct {
	ProjectID ID `json:"project_id"`
	ChannelID ID `json:"channel_id,omitempty"`
	ThreadID  ID `json:"thread_id,omitempty"`
}

type SourceChannel struct {
	SourceProjectID ID `json:"source_project_id,omitempty"`
	SourceChannelID ID `json:"source_channel_id,omitempty"`
}

func (s SourceChannel) Resolve(recipient Scope) (SourceChannel, error) {
	if s.SourceProjectID == "" && s.SourceChannelID == "" {
		return SourceChannel{SourceProjectID: recipient.ProjectID, SourceChannelID: recipient.ChannelID}, nil
	}
	if s.SourceProjectID == "" || s.SourceChannelID == "" {
		return SourceChannel{}, Invalid
	}
	return s, nil
}

func (s SourceChannel) Scope() Scope {
	return Scope{ProjectID: s.SourceProjectID, ChannelID: s.SourceChannelID}
}

func (s SourceChannel) Crosses(recipient Scope) bool {
	return s.SourceProjectID != recipient.ProjectID || s.SourceChannelID != recipient.ChannelID
}

type PageQuery struct {
	Before string
	Limit  int
}

type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

type Workspace struct {
	ID   ID     `json:"id"`
	Name string `json:"name"`
}

type PolicyTier string

const (
	ChatOnly        PolicyTier = "chat_only"
	ReadOnlyCollab  PolicyTier = "read_only_collab"
	AuthorizedWrite PolicyTier = "authorized_write"
)

type NetworkMode string

const (
	NetworkOffline      NetworkMode = "offline"
	NetworkPublicEgress NetworkMode = "public_egress"
)

func (m NetworkMode) Valid() bool {
	return m == NetworkOffline || m == NetworkPublicEgress
}

type ProjectInput struct {
	Name                 string     `json:"name"`
	Description          string     `json:"description,omitempty"`
	RootPath             string     `json:"root_path,omitempty"`
	PolicyTier           PolicyTier `json:"default_policy_tier,omitempty"`
	CreateDefaultChannel bool       `json:"create_default_channel,omitempty"`
}

type Project struct {
	ID          ID `json:"id"`
	WorkspaceID ID `json:"workspace_id"`
	ProjectInput
	NodeID           ExecutionNodeID `json:"node_id"`
	CreatedAt        time.Time       `json:"created_at"`
	DefaultChannelID ID              `json:"default_channel_id,omitempty"`
	ArchivedAt       *time.Time      `json:"archived_at,omitempty"`
}

type ChannelInput struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type Channel struct {
	ID        ID `json:"id"`
	ProjectID ID `json:"project_id"`
	ChannelInput
	CreatedAt  time.Time  `json:"created_at"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
}

type ScopeUpdate struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Archived    *bool   `json:"archived,omitempty"`
}

type ScopeDeleteInput struct {
	ConfirmName string `json:"confirm_name"`
}

type ScopeDeleteReceipt struct {
	Scope   Scope `json:"scope"`
	AuditID ID    `json:"audit_id"`
}

type ProfileInput struct {
	Name                   string       `json:"name"`
	Role                   string       `json:"role"`
	ProviderID             string       `json:"provider_id"`
	Model                  string       `json:"model,omitempty"`
	ThinkingLevel          string       `json:"thinking_level,omitempty"`
	Skills                 []string     `json:"skills,omitempty"`
	Tools                  []ToolName   `json:"tools,omitempty"`
	PermissionRequirements []GrantScope `json:"permission_requirements,omitempty"`
}

type AgentProfile struct {
	ID          ID `json:"id"`
	WorkspaceID ID `json:"workspace_id"`
	ProfileInput
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
}

type MemberLifecycle string

const (
	Permanent MemberLifecycle = "permanent"
	Temporary MemberLifecycle = "temporary"
)

type MemberStatus string

const (
	MemberActive MemberStatus = "active"
	MemberLeft   MemberStatus = "left"
)

type JoinKind string

const (
	ManualJoin  JoinKind = "manual"
	PresetJoin  JoinKind = "preset"
	CreatedJoin JoinKind = "create"
)

type MemberInput struct {
	Name          string          `json:"name,omitempty"`
	Role          string          `json:"role,omitempty"`
	ProfileID     ID              `json:"profile_id,omitempty"`
	ProviderID    string          `json:"provider_id,omitempty"`
	Model         string          `json:"model,omitempty"`
	ThinkingLevel string          `json:"thinking_level,omitempty"`
	Lifecycle     MemberLifecycle `json:"lifecycle,omitempty"`
	Workspace     string          `json:"workspace,omitempty"`
	Skills        []string        `json:"skills,omitempty"`
	Tools         []ToolName      `json:"tools,omitempty"`
	ThreadID      ID              `json:"thread_id,omitempty"`
	TaskID        ID              `json:"task_id,omitempty"`
}

type Member struct {
	ID        ID `json:"id"`
	ProjectID ID `json:"project_id"`
	ChannelID ID `json:"channel_id"`
	MemberInput
	Status          MemberStatus `json:"status"`
	JoinKind        JoinKind     `json:"join_kind"`
	CreatorID       ID           `json:"creator_id,omitempty"`
	OwnerID         ID           `json:"owner_id,omitempty"`
	OriginMessageID ID           `json:"origin_message_id,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
}

type PolicyInput struct {
	Tier                  PolicyTier         `json:"tier"`
	NetworkMode           *NetworkMode       `json:"network_mode,omitempty"`
	Enabled               bool               `json:"enabled"`
	AllowPreparation      bool               `json:"allow_preparation"`
	AllowAutoText         bool               `json:"allow_auto_text"`
	AllowWorkspaceChanges bool               `json:"allow_workspace_changes"`
	AllowZeroMemberPreset bool               `json:"allow_zero_member_preset"`
	AllowZeroMemberCreate bool               `json:"allow_zero_member_create"`
	PreferredProfileID    ID                 `json:"preferred_profile_id,omitempty"`
	DefaultProviderID     string             `json:"default_provider_id,omitempty"`
	DefaultModel          string             `json:"default_model,omitempty"`
	CoordinatorMemberID   ID                 `json:"coordinator_member_id,omitempty"`
	AutoVerifierMemberID  ID                 `json:"auto_verifier_member_id,omitempty"`
	AllowedWorkerIDs      []ID               `json:"allowed_worker_ids,omitempty"`
	MaxAdmissions         int                `json:"max_admissions"`
	MaxInviteHops         int                `json:"max_invite_hops"`
	MaxMembers            int                `json:"max_members"`
	DiscussionBudget      int                `json:"discussion_budget"`
	Investigation         *InvestigationRule `json:"investigation,omitempty"`
}

type InvestigationRule struct {
	Keywords     []string `json:"keywords"`
	MemberID     ID       `json:"member_id"`
	ReadGrantIDs []ID     `json:"read_grant_ids,omitempty"`
}

type TopicGrantAuthorization struct {
	MemberID        ID   `json:"member_id"`
	GrantID         ID   `json:"grant_id"`
	InheritsChannel bool `json:"inherits_channel,omitempty"`
	ChannelPolicyID ID   `json:"channel_policy_id,omitempty"`
}

type Policy struct {
	ID ID `json:"id"`
	Scope
	PolicyInput
	EffectiveNetworkMode NetworkMode              `json:"effective_network_mode,omitempty"`
	Revision             int64                    `json:"revision"`
	CreatedAt            time.Time                `json:"created_at"`
	OriginMessageID      ID                       `json:"origin_message_id,omitempty"`
	TopicWrite           *TopicGrantAuthorization `json:"topic_write,omitempty"`
	TopicRead            *TopicGrantAuthorization `json:"topic_read,omitempty"`
}

type PolicyOperation string

const (
	TextWork              PolicyOperation = "text_work"
	ReadOnlyInvestigation PolicyOperation = "read_only_investigation"
	WorkspaceWrite        PolicyOperation = "workspace_write"
)

type PolicyPreviewInput struct {
	Operation PolicyOperation `json:"operation"`
	MemberID  ID              `json:"member_id,omitempty"`
}

type PolicyPreview struct {
	Eligible       bool   `json:"eligible"`
	PolicyRevision int64  `json:"policy_revision"`
	MemberID       ID     `json:"member_id,omitempty"`
	GrantIDs       []ID   `json:"grant_ids"`
	Reason         string `json:"reason,omitempty"`
}

type GrantScope string

const (
	ReadOnly  GrantScope = "read_only"
	ReadWrite GrantScope = "read_write"
)

type GrantInput struct {
	MemberID ID         `json:"member_id"`
	Root     string     `json:"root"`
	Scope    GrantScope `json:"scope"`
}

type GrantStatus string

const (
	GrantActive  GrantStatus = "active"
	GrantRevoked GrantStatus = "revoked"
)

type WorkspaceGrant struct {
	ID        ID `json:"id"`
	ProjectID ID `json:"project_id"`
	ChannelID ID `json:"channel_id"`
	GrantInput
	ResolvedRoot string          `json:"resolved_root"`
	ResourceKey  string          `json:"resource_key"`
	NodeID       ExecutionNodeID `json:"node_id"`
	Status       GrantStatus     `json:"status"`
	CreatedAt    time.Time       `json:"created_at"`
	RevokedAt    *time.Time      `json:"revoked_at,omitempty"`
}

type ArtifactReadGrantInput struct {
	SourceChannel
	ThreadID          ID `json:"thread_id"`
	RecipientMemberID ID `json:"recipient_member_id"`
	ArtifactID        ID `json:"artifact_id"`
	VersionID         ID `json:"version_id"`
}

type ArtifactReadGrant struct {
	ID        ID `json:"id"`
	ProjectID ID `json:"project_id"`
	ChannelID ID `json:"channel_id"`
	ArtifactReadGrantInput
	Status    GrantStatus `json:"status"`
	CreatedAt time.Time   `json:"created_at"`
	RevokedAt *time.Time  `json:"revoked_at,omitempty"`
}

type Thread struct {
	ID ID `json:"id"`
	Scope
	TopicKey        string       `json:"topic_key"`
	Title           string       `json:"title"`
	IssueID         string       `json:"issue_id,omitempty"`
	Status          ThreadStatus `json:"status"`
	OriginMessageID ID           `json:"origin_message_id,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
}

type ThreadStatus string

const (
	ThreadOpen   ThreadStatus = "open"
	ThreadClosed ThreadStatus = "closed"
)

type ThreadFactKind string

const (
	ThreadGoal       ThreadFactKind = "goal"
	ThreadConstraint ThreadFactKind = "constraint"
	ThreadDecision   ThreadFactKind = "confirmed_decision"
	ThreadPlan       ThreadFactKind = "plan"
)

type ThreadFact struct {
	Scope
	TaskID                  ID             `json:"task_id,omitempty"`
	TaskRevision            int64          `json:"task_revision,omitempty"`
	Revision                int64          `json:"revision"`
	Kind                    ThreadFactKind `json:"kind"`
	Content                 string         `json:"content"`
	SourceMessageID         ID             `json:"source_message_id,omitempty"`
	SourceSequence          int64          `json:"source_sequence"`
	CoveredThroughMessageID ID             `json:"covered_through_message_id,omitempty"`
	CoveredThroughSequence  int64          `json:"covered_through_sequence,omitempty"`
	ConfirmedAt             time.Time      `json:"confirmed_at"`
	Slot                    int            `json:"-"`
}

type ThreadCorrectionInput struct {
	MessageID ID     `json:"message_id"`
	ThreadID  ID     `json:"thread_id"`
	Reason    string `json:"reason,omitempty"`
}

type ThreadCorrection struct {
	ID        int64 `json:"id"`
	ProjectID ID    `json:"project_id"`
	ChannelID ID    `json:"channel_id"`
	ThreadCorrectionInput
	PreviousThreadID ID        `json:"previous_thread_id"`
	CreatedAt        time.Time `json:"created_at"`
}

type Routing string

const (
	RouteDefault Routing = "default"
	RoutePublic  Routing = "public"
	RouteDirect  Routing = "direct"
)

type SourceKind string

const (
	SourceUser     SourceKind = "local_user_chat"
	SourcePolicy   SourceKind = "local_user_policy"
	SourceMember   SourceKind = "member"
	SourcePlatform SourceKind = "platform"
)

type MessageInput struct {
	Content            string  `json:"content"`
	ThreadID           ID      `json:"thread_id,omitempty"`
	ReplyToMessageID   ID      `json:"reply_to_message_id,omitempty"`
	RecipientMemberIDs []ID    `json:"recipient_member_ids,omitempty"`
	Routing            Routing `json:"routing,omitempty"`
}

type MessageRouteStatus string

const (
	MessageRouteResolved      MessageRouteStatus = "resolved"
	MessageRouteClarification MessageRouteStatus = "clarification"
	MessageRouteUnavailable   MessageRouteStatus = "unavailable"
)

type MessageRouteReceipt struct {
	Status MessageRouteStatus `json:"status"`
	Detail string             `json:"detail,omitempty"`
}

type Message struct {
	ID       ID    `json:"id"`
	Sequence int64 `json:"sequence"`
	Scope
	SenderID          ID                   `json:"sender_id"`
	SourceKind        SourceKind           `json:"source_kind"`
	Content           string               `json:"content"`
	ReplyToMessageID  ID                   `json:"reply_to_message_id,omitempty"`
	QuoteExcerpt      string               `json:"quote_excerpt,omitempty"`
	QuotedSourceKind  SourceKind           `json:"quoted_source_kind,omitempty"`
	EffectiveThreadID ID                   `json:"effective_thread_id,omitempty"`
	CreatedAt         time.Time            `json:"created_at"`
	WorkHold          bool                 `json:"-"`
	Route             *MessageRouteReceipt `json:"route,omitempty"`
}

type DeliveryState string

const (
	DeliveryQueued   DeliveryState = "queued"
	DeliveryAccepted DeliveryState = "accepted"
	DeliveryFailed   DeliveryState = "failed"
)

type Delivery struct {
	ID ID `json:"id"`
	Scope
	MessageID         ID            `json:"message_id"`
	RecipientMemberID ID            `json:"recipient_member_id"`
	State             DeliveryState `json:"state"`
	Error             string        `json:"error,omitempty"`
	CreatedAt         time.Time     `json:"created_at"`
	AckedAt           *time.Time    `json:"acked_at,omitempty"`
}

type MessageResult struct {
	Message    Message    `json:"message"`
	Deliveries []Delivery `json:"deliveries"`
	Decision   *Decision  `json:"decision,omitempty"`
	Task       *Task      `json:"task,omitempty"`
}

type HistoryQuery struct {
	PageQuery
	Text          string
	AfterSequence int64
	MessageID     ID
	SourceKinds   []SourceKind
}

type TurnExecutionRoot struct {
	TurnID        ID              `json:"turn_id"`
	NodeID        ExecutionNodeID `json:"node_id"`
	ResourceKey   string          `json:"resource_key"`
	Scope
	AttemptID     ID        `json:"attempt_id"`
	MemberID      ID        `json:"member_id"`
	SourceGrantID ID        `json:"source_grant_id,omitempty"`
	DelegationID  ID        `json:"delegation_id,omitempty"`
	ResolvedRoot  string    `json:"resolved_root"`
	CreatedAt     time.Time `json:"created_at"`
}
