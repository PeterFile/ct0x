package domain

import "time"

const SchemaRevision = "r25"

type ExecutionNodeID string

type ID string

const (
	LocalUser ID = "user"
	Platform  ID = "platform"
)

type Scope struct {
	ProjectID ID `json:"project_id"`
	ChannelID ID `json:"channel_id,omitempty"`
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
	TeamHostID ExecutionNodeID `json:"team_host_id,omitempty"`
	ID         ID              `json:"id"`
	Name       string          `json:"name"`
}

type NetworkMode string

const (
	NetworkOffline      NetworkMode = "offline"
	NetworkPublicEgress NetworkMode = "public_egress"
)

func (m NetworkMode) Valid() bool {
	return m == NetworkOffline || m == NetworkPublicEgress
}

type ProjectInput struct {
	Name                 string `json:"name"`
	Description          string `json:"description,omitempty"`
	RootPath             string `json:"root_path,omitempty"`
	CreateDefaultChannel bool   `json:"create_default_channel,omitempty"`
}

type Project struct {
	RootResourceKey string `json:"-"`
	ID              ID     `json:"id"`
	WorkspaceID     ID     `json:"workspace_id"`
	ProjectInput
	NodeID           ExecutionNodeID `json:"node_id"`
	CreatedAt        time.Time       `json:"created_at"`
	Unassigned       bool            `json:"unassigned,omitempty"`
	DefaultChannelID ID              `json:"default_channel_id,omitempty"`
	ArchivedAt       *time.Time      `json:"archived_at,omitempty"`
}

const (
	MinBotGroupMembers = 2
	MaxBotGroupMembers = 6
)

type TeamBotRef struct {
	TeamHostID ExecutionNodeID `json:"team_host_id"`
	BotID      ID              `json:"bot_id"`
	Name       string          `json:"name"`
	PublicRole string          `json:"public_role,omitempty"`
}

type TeamGroupInput struct {
	GroupName string       `json:"group_name"`
	Bots      []TeamBotRef `json:"bots"`
}

type TeamGroupReceipt struct {
	Scope
	TeamGroupInput
	MemberID ID `json:"member_id,omitempty"`
}

type QuickChannelInput struct {
	BotGroup  bool   `json:"bot_group,omitempty"`
	GroupName string `json:"group_name,omitempty"`
	ProjectID ID     `json:"project_id,omitempty"`
	RootPath  string `json:"root_path,omitempty"`
	BotIDs    []ID   `json:"bot_ids,omitempty"`
}

type ChannelInput struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type Channel struct {
	BotGroup  bool `json:"bot_group,omitempty"`
	ID        ID   `json:"id"`
	ProjectID ID   `json:"project_id"`
	ChannelInput
	LookupName          string     `json:"lookup_name,omitempty"`
	DefaultChatMemberID ID         `json:"default_chat_member_id,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	ArchivedAt          *time.Time `json:"archived_at,omitempty"`
}

type ScopeUpdate struct {
	DefaultChatMemberID *ID     `json:"default_chat_member_id,omitempty"`
	Name                *string `json:"name,omitempty"`
	Description         *string `json:"description,omitempty"`
	Archived            *bool   `json:"archived,omitempty"`
}

type ScopeDeleteInput struct {
	ConfirmName string `json:"confirm_name"`
}

type ScopeDeleteReceipt struct {
	Scope   Scope `json:"scope"`
	AuditID ID    `json:"audit_id"`
}

type ProfileInput struct {
	AccountPolicy *AccountPolicy `json:"account_policy,omitempty"`
	Name          string         `json:"name"`
	Role          string         `json:"role"`
	ProviderID    string         `json:"provider_id"`
	Model         string         `json:"model,omitempty"`
	ThinkingLevel string         `json:"thinking_level,omitempty"`
	Skills        []string       `json:"skills,omitempty"`
	Tools         []ToolName     `json:"tools,omitempty"`
}

type AgentProfile struct {
	AssignedAccount AccountPolicy `json:"-"`
	ID              ID            `json:"id"`
	WorkspaceID     ID            `json:"workspace_id"`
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
	BotID                  ID              `json:"bot_id,omitempty"`
	BotOverrides           *BotOverrides   `json:"bot_overrides,omitempty"`
	AccountPolicy          *AccountPolicy  `json:"account_policy,omitempty"`
	UseRunnerThinkingLevel bool            `json:"use_runner_thinking_level,omitempty"`
	UseRunnerModel         bool            `json:"use_runner_model,omitempty"`
	Name                   string          `json:"name,omitempty"`
	Role                   string          `json:"role,omitempty"`
	ProfileID              ID              `json:"profile_id,omitempty"`
	ProviderID             string          `json:"provider_id,omitempty"`
	Model                  string          `json:"model,omitempty"`
	ThinkingLevel          string          `json:"thinking_level,omitempty"`
	Lifecycle              MemberLifecycle `json:"lifecycle,omitempty"`
	Skills                 []string        `json:"skills,omitempty"`
	Tools                  []ToolName      `json:"tools,omitempty"`

	TaskID ID `json:"task_id,omitempty"`
}

type Member struct {
	BotPublicRole   string        `json:"-"`
	Avatar          *BotAvatar    `json:"avatar,omitempty"`
	AssignedAccount AccountPolicy `json:"-"`
	ToolRevision    int64         `json:"-"`
	ID              ID            `json:"id"`
	ProjectID       ID            `json:"project_id"`
	ChannelID       ID            `json:"channel_id"`
	MemberInput
	Status          MemberStatus `json:"status"`
	JoinKind        JoinKind     `json:"join_kind"`
	CreatorID       ID           `json:"creator_id,omitempty"`
	OwnerID         ID           `json:"owner_id,omitempty"`
	OriginMessageID ID           `json:"origin_message_id,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
}

type MemberWorkItem struct {
	ID        ID        `json:"id"`
	Kind      string    `json:"kind"`
	Section   string    `json:"section"`
	TaskID    ID        `json:"task_id,omitempty"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

type PolicyInput struct {
	Enabled               bool   `json:"enabled"`
	AllowPreparation      bool   `json:"allow_preparation"`
	AllowZeroMemberPreset bool   `json:"allow_zero_member_preset"`
	AllowZeroMemberCreate bool   `json:"allow_zero_member_create"`
	PreferredProfileID    ID     `json:"preferred_profile_id,omitempty"`
	DefaultProviderID     string `json:"default_provider_id,omitempty"`
	DefaultModel          string `json:"default_model,omitempty"`
	CoordinatorMemberID   ID     `json:"coordinator_member_id,omitempty"`
	AllowedWorkerIDs      []ID   `json:"allowed_worker_ids,omitempty"`
	MaxInviteHops         int    `json:"max_invite_hops"`
	MaxMembers            int    `json:"max_members"`
	DiscussionBudget      int    `json:"discussion_budget"`
}

type Policy struct {
	ID ID `json:"id"`
	Scope
	PolicyInput
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
}

type ProjectRoot struct {
	ID           ID
	NodeID       ExecutionNodeID
	MemberID     ID
	ResolvedRoot string
	ResourceKey  string
}

type ContextFactKind string

const (
	FactGoal       ContextFactKind = "goal"
	FactConstraint ContextFactKind = "constraint"
	FactDecision   ContextFactKind = "confirmed_decision"
	FactPlan       ContextFactKind = "plan"
)

type ContextFact struct {
	Scope
	TaskID                  ID              `json:"task_id,omitempty"`
	TaskRevision            int64           `json:"task_revision,omitempty"`
	Revision                int64           `json:"revision"`
	Kind                    ContextFactKind `json:"kind"`
	Content                 string          `json:"content"`
	SourceMessageID         ID              `json:"source_message_id,omitempty"`
	SourceSequence          int64           `json:"source_sequence"`
	CoveredThroughMessageID ID              `json:"covered_through_message_id,omitempty"`
	CoveredThroughSequence  int64           `json:"covered_through_sequence,omitempty"`
	ConfirmedAt             time.Time       `json:"confirmed_at"`
	Slot                    int             `json:"-"`
}

type SourceKind string

const (
	SourceUser     SourceKind = "local_user_chat"
	SourcePolicy   SourceKind = "local_user_policy"
	SourceMember   SourceKind = "member"
	SourcePlatform SourceKind = "platform"
)

type ReferenceFiles struct {
	Items   []MessageReference `json:"items"`
	Partial bool               `json:"partial,omitempty"`
}

type MessageReference struct {
	Kind     string `json:"kind"`
	TaskID   ID     `json:"task_id,omitempty"`
	Title    string `json:"title,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	Excerpt  string `json:"excerpt,omitempty"`
	Path     string `json:"path,omitempty"`
	CopyID   ID     `json:"copy_id,omitempty"`
	CopyName string `json:"copy_name,omitempty"`
}

type MessageInput struct {
	TeamHostID    ExecutionNodeID    `json:"-"`
	References    []MessageReference `json:"references,omitempty"`
	SubareaID     ID                 `json:"subarea_id,omitempty"`
	AttachmentIDs []ID               `json:"attachment_ids,omitempty"`
	Content       string             `json:"content"`

	ReplyToMessageID   ID   `json:"reply_to_message_id,omitempty"`
	RecipientMemberIDs []ID `json:"recipient_member_ids,omitempty"`
	TaskID             ID   `json:"task_id,omitempty"`
	SteerTurnID        ID   `json:"steer_turn_id,omitempty"`
	QueueTurnID        ID   `json:"queue_turn_id,omitempty"`
}

type RerouteMessageInput struct {
	FailureID          ID   `json:"failure_id,omitempty"`
	RecipientMemberIDs []ID `json:"recipient_member_ids,omitempty"`
}

type MessageRouteStatus string

const (
	MessageRoutePending       MessageRouteStatus = "pending"
	MessageRouteResolved      MessageRouteStatus = "resolved"
	MessageRouteClarification MessageRouteStatus = "clarification"
	MessageRouteUnavailable   MessageRouteStatus = "unavailable"
)

type DeliveryOutcomeStatus string

const (
	DeliveryOutcomeDelivered            DeliveryOutcomeStatus = "delivered"
	DeliveryOutcomeQueued               DeliveryOutcomeStatus = "queued"
	DeliveryOutcomeSteered              DeliveryOutcomeStatus = "steered"
	DeliveryOutcomeSuppressed           DeliveryOutcomeStatus = "suppressed"
	DeliveryOutcomeAwaitingDecision     DeliveryOutcomeStatus = "awaiting_decision"
	DeliveryOutcomeDuplicateInTurn      DeliveryOutcomeStatus = "duplicate_in_turn"
	DeliveryOutcomeBranchClosed         DeliveryOutcomeStatus = "branch_closed"
	DeliveryOutcomeRecipientUnavailable DeliveryOutcomeStatus = "recipient_unavailable"
	DeliveryOutcomeBudgetExhausted      DeliveryOutcomeStatus = "budget_exhausted"
	DeliveryOutcomeCircuitOpen          DeliveryOutcomeStatus = "circuit_open"
	DeliveryOutcomeHopLimit             DeliveryOutcomeStatus = "hop_limit"
	DeliveryOutcomeRepeated             DeliveryOutcomeStatus = "repeated"
	DeliveryOutcomePolicyChanged        DeliveryOutcomeStatus = "policy_changed"
	DeliveryOutcomeCollecting           DeliveryOutcomeStatus = "collecting"
	DeliveryOutcomeTaskStateDisallowed  DeliveryOutcomeStatus = "task_state_disallowed"
	DeliveryOutcomeDriverUnsupported    DeliveryOutcomeStatus = "driver_unsupported"
	DeliveryOutcomeFailed               DeliveryOutcomeStatus = "failed"
)

type RecipientDeliveryOutcome struct {
	RecipientMemberID ID                    `json:"recipient_member_id"`
	Status            DeliveryOutcomeStatus `json:"status"`
	DeliveryID        ID                    `json:"delivery_id,omitempty"`
	Reason            string                `json:"reason,omitempty"`
}

type MessageRouteReceipt struct {
	Archived           bool                       `json:"archived,omitempty"`
	FailureID          ID                         `json:"failure_id,omitempty"`
	WorkInputState     string                     `json:"work_input_state,omitempty"`
	Status             MessageRouteStatus         `json:"status"`
	Detail             string                     `json:"detail,omitempty"`
	RecipientMemberIDs []ID                       `json:"recipient_member_ids,omitempty"`
	DeliveryOutcomes   []RecipientDeliveryOutcome `json:"delivery_outcomes,omitempty"`
	SteerState         SteerState                 `json:"steer_state,omitempty"`
	QueueState         string                     `json:"queue_state,omitempty"`
}

type ReplyTool struct {
	Index     int            `json:"index"`
	Kind      LiveToolKind   `json:"kind"`
	State     LiveToolState  `json:"state"`
	Source    LiveToolSource `json:"source,omitempty"`
	Operation ToolName       `json:"operation,omitempty"`
	Name      string         `json:"name,omitempty"`
}

type ReplySteps struct {
	ElapsedMS         *int64      `json:"elapsed_ms,omitempty"`
	TaskID            ID          `json:"task_id,omitempty"`
	QuestionMessageID ID          `json:"question_message_id,omitempty"`
	Tools             []ReplyTool `json:"tools,omitempty"`
	State             RunState    `json:"state"`
	TurnID            ID          `json:"turn_id"`
	Count             int         `json:"count"`
	Failed            int         `json:"failed,omitempty"`
	Uncertain         int         `json:"uncertain,omitempty"`
	Cropped           bool        `json:"cropped,omitempty"`
}

type DirectBotSpan struct {
	Start  int `json:"start"`
	Length int `json:"length"`
	BotID  ID  `json:"bot_id"`
}

type Message struct {
	RelayRequest    bool               `json:"relay_request,omitempty"`
	RelayID         ID                 `json:"relay_id,omitempty"`
	DirectBotParts  []DirectBotSpan    `json:"direct_bot_parts,omitempty"`
	HasBotLookup    bool               `json:"has_bot_lookup,omitempty"`
	HasTeamPlan     bool               `json:"has_team_plan,omitempty"`
	HandoffRequest  bool               `json:"handoff_request,omitempty"`
	HasRoutine      bool               `json:"has_routine,omitempty"`
	RoutineNotice   bool               `json:"routine_notice,omitempty"`
	InheritedAuthor string             `json:"inherited_author,omitempty"`
	DirectChatID    ID                 `json:"direct_chat_id,omitempty"`
	References      []MessageReference `json:"references,omitempty"`
	SubareaEntry    bool               `json:"subarea_entry,omitempty"`
	Background      bool               `json:"-"`
	SubareaID       ID                 `json:"subarea_id,omitempty"`
	ID              ID                 `json:"id"`
	Sequence        int64              `json:"sequence"`
	Scope
	SenderID           ID                   `json:"sender_id"`
	SourceKind         SourceKind           `json:"source_kind"`
	Content            string               `json:"content"`
	ReplyToMessageID   ID                   `json:"reply_to_message_id,omitempty"`
	QuoteExcerpt       string               `json:"quote_excerpt,omitempty"`
	QuotedSourceKind   SourceKind           `json:"quoted_source_kind,omitempty"`
	TaskID             ID                   `json:"task_id,omitempty"`
	RecipientMemberIDs []ID                 `json:"recipient_member_ids,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
	WorkHold           bool                 `json:"-"`
	Route              *MessageRouteReceipt `json:"route,omitempty"`
	ReplySteps         *ReplySteps          `json:"reply_steps,omitempty"`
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
	TaskInput         bool          `json:"-"`
	State             DeliveryState `json:"state"`
	Error             string        `json:"error,omitempty"`
	CreatedAt         time.Time     `json:"created_at"`
	AckedAt           *time.Time    `json:"acked_at,omitempty"`
}

type MessageResult struct {
	Delegation       *WorkDelegation            `json:"delegation,omitempty"`
	Message          Message                    `json:"message"`
	Deliveries       []Delivery                 `json:"deliveries"`
	DeliveryOutcomes []RecipientDeliveryOutcome `json:"delivery_outcomes,omitempty"`
	DeliveryNotice   string                     `json:"delivery_notice,omitempty"`
	Decision         *Decision                  `json:"decision,omitempty"`
	Task             *Task                      `json:"task,omitempty"`
}

type HistoryQuery struct {
	SubareaID *ID
	PageQuery
	Text              string
	Fuzzy             bool
	AfterSequence     int64
	ThroughSequence   int64
	MessageID         ID
	SourceKinds       []SourceKind
	IncludeReplySteps bool
}

type TurnExecutionRoot struct {
	TurnID      ID              `json:"turn_id"`
	NodeID      ExecutionNodeID `json:"node_id"`
	ResourceKey string          `json:"resource_key"`
	Scope
	AttemptID    ID        `json:"attempt_id"`
	MemberID     ID        `json:"member_id"`
	SourceRootID ID        `json:"source_root_id,omitempty"`
	DelegationID ID        `json:"delegation_id,omitempty"`
	ResolvedRoot string    `json:"resolved_root"`
	SharedSource bool      `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}
