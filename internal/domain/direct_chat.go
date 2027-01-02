package domain

import (
	"context"
	"io"
	"time"
)

type DirectChatInput struct {
	BotID     ID     `json:"bot_id"`
	Title     string `json:"title"`
	ProjectID ID     `json:"project_id,omitempty"`
}

type BranchSource struct {
	ProjectID    ID `json:"project_id,omitempty"`
	ChannelID    ID `json:"channel_id,omitempty"`
	SubareaID    ID `json:"subarea_id,omitempty"`
	DirectChatID ID `json:"direct_chat_id,omitempty"`
	MessageID    ID `json:"message_id"`
}

type BranchInput struct {
	Source   BranchSource         `json:"source"`
	BotID    ID                   `json:"bot_id"`
	Title    string               `json:"title,omitempty"`
	Model    *BotModel            `json:"model,omitempty"`
	Worktree *BranchWorktreeInput `json:"worktree,omitempty"`
}

type BranchWorktreeInput struct {
	RepositoryID   ID     `json:"repository_id"`
	BaseCommit     string `json:"base_commit"`
	SourceRevision string `json:"source_revision"`
}

type BranchWorktree struct {
	BranchWorktreeInput
	RepositoryName string `json:"repository_name"`
}

type ChatBranch struct {
	Source          BranchSource    `json:"source"`
	SourceTitle     string          `json:"source_title"`
	MessageCount    int             `json:"message_count"`
	AnchorMessageID ID              `json:"anchor_message_id"`
	Model           *BotModel       `json:"model,omitempty"`
	Worktree        *BranchWorktree `json:"worktree,omitempty"`
}

type BranchMessage struct {
	Message
	AttachmentNames []string
}

type DirectChat struct {
	Handoff bool `json:"handoff,omitempty"`
	DirectChatInput
	Branch               *ChatBranch     `json:"branch,omitempty"`
	ParentGeneration     int64           `json:"-"`
	WorktreeIdentity     string          `json:"-"`
	ID                   ID              `json:"id"`
	BotName              string          `json:"bot_name"`
	BotAvatar            BotAvatar       `json:"bot_avatar"`
	ProjectName          string          `json:"project_name,omitempty"`
	ReadOnly             bool            `json:"read_only,omitempty"`
	Unread               int             `json:"unread"`
	ThroughMessageID     ID              `json:"through_message_id,omitempty"`
	LastMessageID        ID              `json:"last_message_id,omitempty"`
	FirstUnreadMessageID ID              `json:"first_unread_message_id,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
	OwnerID              ID              `json:"-"`
	WorkspaceID          ID              `json:"-"`
	NodeID               ExecutionNodeID `json:"-"`
	Session              DirectSession   `json:"-"`
}

type DirectSession struct {
	ID            ID
	Generation    int64
	Revision      string
	NativeID      string
	Delivered     int64
	Sandboxed     bool   `json:",omitempty"`
	BotRosterJSON string `json:",omitempty"`
	SkillSentMask string `json:",omitempty"`
}

type DirectMessageInput struct {
	Timezone         string `json:"timezone,omitempty"`
	LocalInput       bool   `json:"-"`
	Content          string `json:"content"`
	ReplyToMessageID ID     `json:"reply_to_message_id,omitempty"`
	AttachmentIDs    []ID   `json:"attachment_ids,omitempty"`
}

type DirectReadInput struct {
	ThroughMessageID ID `json:"through_message_id"`
}

type DirectReconcileInput struct {
	TurnID ID `json:"turn_id"`
}

type DirectReconcileResult struct {
	DirectChatID ID       `json:"direct_chat_id"`
	TurnID       ID       `json:"turn_id"`
	State        RunState `json:"state"`
}

type DirectActivity struct {
	Handoffs  []HandoffPreview  `json:"handoffs,omitempty"`
	MessageID ID                `json:"message_id,omitempty"`
	TurnID    ID                `json:"turn_id,omitempty"`
	State     RunState          `json:"state,omitempty"`
	Phase     LivePhase         `json:"phase,omitempty"`
	Tool      *LiveToolActivity `json:"tool,omitempty"`
	Text      string            `json:"text,omitempty"`
	Reason    string            `json:"reason,omitempty"`
}

const DirectQueued RunState = "queued"

type DirectGreeting struct {
	Locale     string
	BotVersion time.Time
}

type DirectTurn struct {
	Greeting          *DirectGreeting `json:"-"`
	SkillDraftVersion *time.Time      `json:"-"`
	BrowserRead       *BrowserRead    `json:"-"`
	Turn
	Origin     DirectInputOrigin
	ChatID     ID
	MessageID  ID
	Route      ExecutionRoute
	Generation int64
}

type DirectChatService interface {
	BotHandoffService
	BotRelayService
	BrowserDevice(context.Context, BrowserControl) (BrowserState, error)
	SendBrowserMessage(context.Context, ID, BrowserMessage, Mutation) (MessageResult, error)
	DirectLookup(context.Context, ID, ID) (DirectLookup, error)
	DirectTeamPlan(context.Context, ID, ID) (DirectTeamPlan, error)
	DecideDirectTeam(context.Context, ID, ID, DirectTeamDecision, Mutation) (DirectTeamPlan, error)
	DirectRoutine(context.Context, ID, ID) (DirectRoutine, error)
	DecideDirectRoutine(context.Context, ID, ID, DirectRoutineDecision, Mutation) (DirectRoutine, error)
	PreviewDirectMemory(context.Context, ID, DirectMemoryInput) (DirectMemoryPreview, error)
	ApplyDirectMemory(context.Context, ID, DirectMemoryConfirmation, Mutation) (DirectMemoryReceipt, error)
	DirectDecisions(context.Context, ID, PageQuery) (Page[Decision], error)
	DirectChats(context.Context, PageQuery) (Page[DirectChat], error)
	CreateDirectChat(context.Context, DirectChatInput, Mutation) (DirectChat, error)
	CreateBranch(context.Context, BranchInput, Mutation) (DirectChat, error)
	BranchWorktreeBase(context.Context, ID, ID) (BranchWorktree, error)
	DirectHistory(context.Context, ID, HistoryQuery) (Page[Message], error)
	SendDirectMessage(context.Context, ID, DirectMessageInput, Mutation) (MessageResult, error)
	ReadDirectChat(context.Context, ID, DirectReadInput, Mutation) (DirectChat, error)
	UploadDirectAttachment(context.Context, ID, string, io.Reader, string) (Attachment, error)
	DirectAttachmentContent(context.Context, ID, ID) (AttachmentContent, error)
	DirectActivity(context.Context, ID) (DirectActivity, error)
	ReconcileDirectChat(context.Context, ID, DirectReconcileInput, Mutation) (DirectReconcileResult, error)
}

type DirectChatReader interface {
	DirectBotParts(ID, []Message) error
	BotHandoffReader
	BotRelayReader
	DirectLookupNames(ID) ([]BotRosterEntry, error)
	DirectLookup(ID, ID) (DirectLookup, error)
	DirectTeamPlan(ID, ID) (DirectTeamPlan, error)
	DirectRoutine(ID, ID) (DirectRoutine, error)
	DirectRoutineInput(ID) (DirectRoutineInput, error)
	RepeatedDirectTask(DirectTurn, time.Time) (bool, error)
	BotNameInUse(string) (bool, error)
	DirectMemoryRecord(chat, reply ID) (DirectMemoryRecord, error)
	DirectDecision(ID) (Decision, error)
	DirectDecisions(ID, PageQuery) (Page[Decision], error)
	DirectProtectedPaths(ExecutionNodeID) ([]string, error)
	DirectChats(PageQuery) (Page[DirectChat], error)
	DirectChat(ID) (DirectChat, error)
	DirectHistory(ID, HistoryQuery) (Page[Message], error)
	DirectMessage(ID, ID) (Message, error)
	BranchMessages(BranchSource, int64, int64) ([]BranchMessage, error)
	DirectContext(ID, int64, int64) ([]Message, error)
	DirectAttachment(ID, ID) (Attachment, error)
	DirectMessageFiles(ID, ID) ([]Attachment, error)
	DirectQueue() ([]ID, error)
	DirectTurn(ID) (DirectTurn, error)
	DirectActivity(ID) (DirectActivity, error)
	ActiveDirectTurns() ([]DirectTurn, error)
	CountActiveDirectTurns() (int, error)
}

type DirectChatTransaction interface {
	RecordDirectBotParts(Message, []DirectBotSpan) error
	BotHandoffTransaction
	BotRelayTransaction
	InsertBrowserRead(BrowserRead) error
	GrantBrowserRead(BrowserRead, BrowserGrant, string, time.Time) error
	ConsumeBrowserRead(BrowserRead, BrowserGrant, string, time.Time) error
	InsertDirectLookup(ID, DirectLookup) error
	RecordDirectInput(ID, DirectInputOrigin, string) error
	RecordSkillDraft(ID, time.Time) error
	RecordDirectGreeting(int64, DirectGreeting) error
	InsertDirectTeamPlan(DirectTeamPlan) error
	ResolveDirectTeamPlan(DirectTeamPlan) error
	LinkDirectTeamGroup(ID, Scope) error
	RecordDirectRoutineInput(ID, DirectRoutineInput) error
	InsertDirectRoutine(DirectRoutine) error
	ResolveDirectRoutine(DirectRoutine, ID) error
	RecordDirectMemory(ID, []MemoryReferenceKey) error
	InsertDirectQuestion(Decision) error
	AnswerDirectQuestion(Decision) error
	RecordDirectReply(Decision, NativeReplyState) error
	WithdrawDirectQuestions(ID, ID, time.Time) ([]ID, error)
	InsertDirectChat(DirectChat) error
	InsertChatBranch(DirectChat) error
	BindBranchCheckout(DirectTurn, string) error
	MarkDirectRead(ID, int64) error
	SaveDirectSession(ID, DirectSession, DirectSession) error
	InsertDirectMessage(Message) (Message, error)
	InsertDirectAttachment(Attachment) error
	BindDirectAttachment(ID, ID, ID) error
	EnqueueDirectTurn(ID, Message) error
	UpdateDirectTurn(DirectTurn, string) error
	ReconcileDirectTurn(DirectTurn) error
}
