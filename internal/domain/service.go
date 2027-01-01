package domain

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

type Code string

const (
	Invalid              Code = "invalid"
	Unauthorized         Code = "unauthorized"
	Forbidden            Code = "forbidden"
	NotFound             Code = "not_found"
	Conflict             Code = "conflict"
	Unavailable          Code = "unavailable"
	PreconditionFailed   Code = "precondition_failed"
	PreconditionRequired Code = "precondition_required"
	Internal             Code = "internal"
)

func (c Code) Error() string {
	switch c {
	case Invalid:
		return "请求参数有误"
	case Unauthorized:
		return "执行会话凭证无效"
	case Forbidden:
		return "当前授权不允许此操作"
	case NotFound:
		return "找不到此记录"
	case Conflict:
		return "操作与当前状态冲突"
	case Unavailable:
		return "服务暂时不可用"
	case PreconditionFailed:
		return "当前执行身份或状态与记录不符"
	case PreconditionRequired:
		return "请先核对本轮执行记录"
	default:
		return "内部错误"
	}
}

type Problem struct {
	Code         Code                   `json:"code"`
	Message      string                 `json:"message"`
	NativeReview *NativeReconcileReview `json:"native_review,omitempty"`
}

func (p Problem) Error() string {
	if p.Message == "" {
		return p.Code.Error()
	}
	return p.Message
}

func (p Problem) Unwrap() error { return p.Code }

type Mutation struct {
	Key           string
	PayloadSHA256 string
}

type ReceiptQuery struct {
	TeamHostID ExecutionNodeID
	Operation  string
	Scope
	TargetID ID
	Source   BranchSource
	Answer   AnswerInput
	Channels []InboxBoundary
}

type EventType string

const (
	EventProject    EventType = "project"
	EventChannel    EventType = "channel"
	EventMessage    EventType = "message"
	EventDelivery   EventType = "delivery"
	EventMember     EventType = "member"
	EventPolicy     EventType = "policy"
	EventSession    EventType = "session"
	EventTurn       EventType = "turn"
	EventTask       EventType = "task"
	EventInbox      EventType = "inbox"
	EventDecision   EventType = "decision"
	EventSkill      EventType = "skill"
	EventExperience EventType = "experience"
	EventBot        EventType = "bot"
	EventDirectChat EventType = "direct_chat"
	EventProfile    EventType = "agent_profile"
	EventProvider   EventType = "provider"
	EventReset      EventType = "reset"
)

type Event struct {
	SubareaID ID        `json:"subarea_id,omitempty"`
	ID        string    `json:"id"`
	Type      EventType `json:"type"`
	Scope
	EntityID      ID        `json:"entity_id,omitempty"`
	TaskCompleted bool      `json:"task_completed,omitempty"`
	At            time.Time `json:"at"`
}

type EventBus interface {
	Publish(Event)
	Subscribe(ctx context.Context, scope Scope, after string) (<-chan Event, error)
}

type ExecutionTransport interface {
	Run(context.Context, RunRequest, func(ProviderEvent) error) (ExecutionReceipt, error)
	Compact(context.Context, RunRequest) (CompactionReceipt, error)
	Inspect(context.Context, string, ProcessIdentity) (ProcessState, error)
	Cancel(context.Context, string, ProcessIdentity, string) error
}

type Provider interface {
	ExecutionTransport
	Probe(context.Context) ([]ProviderStatus, error)
}

type NativeWorkerInspector interface {
	InspectNativeWorker(context.Context, NativeWorkerIdentity) (ProcessState, error)
}

type OrdinaryKernelProvider interface {
	OrdinaryKernelRun(providerID string) bool
}

type GatedLaunchProvider interface {
	Provider
	LaunchBootID() (string, error)
	GatesLaunch(providerID string) bool
}

type SessionProcessInspector interface {
	ParkedSession(RunRequest, ExecutionReceipt) (discard func())
}

type ModelAccountProvider interface {
	AlternateModelCandidate(ProviderSelection) func(model string) bool
}

type Service interface {
	ArtifactNotes(context.Context, ID, ID, PageQuery) (Page[ArtifactNote], error)
	ChangeArtifactNotes(context.Context, ID, ArtifactNoteAction, Mutation) (ArtifactNoteResult, error)
	ReadReceipt(context.Context, ReceiptQuery, Mutation) (json.RawMessage, error)
	BotCheckins(context.Context, ID) (BotCheckins, error)
	DismissBotCheckin(context.Context, ID, BotCheckinKey, Mutation) (BotCheckinKey, error)
	Conversations(context.Context) (Conversations, error)
	SetConversationPin(context.Context, ConversationPin, Mutation) (ConversationPin, error)
	OpenPrimaryChat(context.Context, ID, Mutation) (DirectChat, error)
	DirectChatService
	ScheduleService
	Routing(context.Context) (RoutingReport, error)
	SaveRouting(context.Context, RoutingPolicy, Mutation) (RoutingReport, error)
	Events() EventBus
	Workspace(context.Context) (Workspace, error)
	Projects(context.Context, PageQuery) (Page[Project], error)
	Project(context.Context, ID) (Project, error)
	CreateProject(context.Context, ProjectInput, Mutation) (Project, error)
	UpdateProject(context.Context, ID, ScopeUpdate, Mutation) (Project, error)
	ProjectRepositories(context.Context, ID) ([]ProjectRepository, error)
	AddProjectRepository(context.Context, ID, ProjectRepositoryInput, Mutation) (ProjectRepository, error)
	UpdateProjectRepository(context.Context, ID, ID, ProjectRepositoryUpdate, Mutation) (ProjectRepository, error)
	RemoveProjectRepository(context.Context, ID, ID, Mutation) (ProjectRepository, error)
	RepositorySetup(context.Context, ID, ID) (RepositorySetupPreview, error)
	TrustRepositorySetup(context.Context, ID, ID, RepositorySetupConfirmation, Mutation) (ProjectRepository, error)
	RevokeRepositorySetup(context.Context, ID, ID, Mutation) (ProjectRepository, error)
	Channels(context.Context, ID, PageQuery) (Page[Channel], error)
	Channel(context.Context, Scope) (Channel, error)
	ChannelByName(context.Context, ID, string) (Channel, error)
	CreateQuickChannel(context.Context, QuickChannelInput, Mutation) (Channel, error)
	CreateTeamGroup(context.Context, TeamGroupInput, Mutation) (TeamGroupReceipt, error)
	AddTeamGroupMember(context.Context, Scope, TeamBotRef, Mutation) (TeamGroupReceipt, error)
	CreateChannel(context.Context, ID, ChannelInput, Mutation) (Channel, error)
	UpdateChannel(context.Context, Scope, ScopeUpdate, Mutation) (Channel, error)
	DeleteScope(context.Context, Scope, ScopeDeleteInput, Mutation) (ScopeDeleteReceipt, error)
	Bots(context.Context, PageQuery) (Page[Bot], error)
	Bot(context.Context, ID) (Bot, error)
	BotWorkLog(context.Context, ID, BotWorkQuery) (Page[BotWorkEntry], error)
	SaveBot(context.Context, ID, BotInput, Mutation) (Bot, error)
	SetPrimaryBot(context.Context, ID, Mutation) (Bot, error)
	BotDocument(context.Context, ID, BotDocumentKind) (BotDocument, error)
	BotDocumentVersions(context.Context, ID, BotDocumentKind, PageQuery) (Page[BotDocument], error)
	SaveBotDocument(context.Context, ID, BotDocumentKind, BotDocumentInput, Mutation) (BotDocument, error)
	BotMemory(context.Context, ID) (BotMemory, error)
	BotMemoryCandidates(context.Context, ID, string, PageQuery) (MemoryCandidatePage, error)
	ApplyMemoryAction(context.Context, ID, MemoryAction, Mutation) (BotMemory, error)
	PreviewMemoryPromotion(context.Context, ID, MemoryPromotionDraft) (MemoryPromotionPreview, error)
	PromoteMemory(context.Context, ID, MemoryPromotionConfirmation, Mutation) (ProjectExperience, error)
	Profiles(context.Context, PageQuery) (Page[AgentProfile], error)
	SaveProfile(context.Context, ID, ProfileInput, Mutation) (AgentProfile, error)
	ArchiveProfile(context.Context, ID, Mutation) (AgentProfile, error)
	Members(context.Context, Scope, PageQuery) (Page[Member], error)
	MemberDirectory(context.Context, Scope, PageQuery) (Page[Member], error)
	MemberWork(context.Context, Scope, ID, PageQuery) (Page[MemberWorkItem], error)
	SaveMember(context.Context, Scope, ID, MemberInput, Mutation) (Member, error)
	LeaveMember(context.Context, Scope, ID, Mutation) (Member, error)
	ReferenceFiles(context.Context, Scope, ID, string) (ReferenceFiles, error)
	History(context.Context, Scope, HistoryQuery) (Page[Message], error)
	SendMessage(context.Context, Scope, MessageInput, Mutation) (MessageResult, error)
	RerouteMessage(context.Context, Scope, ID, RerouteMessageInput, Mutation) (MessageResult, error)
	DeadLetters(context.Context, Scope, DeadLetterQuery) (Page[DeadLetter], error)
	ResolveDeadLetters(context.Context, Scope, DeadLetterInput, Mutation) (DeadLetterResult, error)
	Policy(context.Context, Scope) (Policy, error)
	SavePolicy(context.Context, Scope, PolicyInput, Mutation) (Policy, error)
	Sessions(context.Context, Scope, PageQuery) (Page[Session], error)
	SessionContext(context.Context, Scope, ID, PageQuery) (SessionContext, error)
	CompactSession(context.Context, Scope, ID, Mutation) (Session, error)
	RecoverCompaction(context.Context, Scope, ID, Mutation) (Session, error)
	ChannelTodos(context.Context, Scope, PageQuery) (Page[ChannelTodo], error)
	Tasks(context.Context, Scope, PageQuery) (Page[Task], error)
	Task(context.Context, Scope, ID) (TaskDetails, error)
	TaskGraph(context.Context, Scope) (TaskGraph, error)
	SetTaskDependencies(context.Context, Scope, ID, TaskDependencyInput, Mutation) (Task, error)
	RestoreTask(context.Context, Scope, ID, RestoreTaskInput, Mutation) (Task, error)
	CreateSubarea(context.Context, Scope, SubareaInput, Mutation) (Task, error)
	SyncMessage(context.Context, Scope, ID, SyncMessageInput, Mutation) (TaskWorkInput, error)
	SwitchTaskExecutor(context.Context, Scope, ID, ExecutorSwitchInput, Mutation) (ExecutorSwitch, error)
	SetTaskPause(context.Context, Scope, ID, bool, Mutation) (Task, error)
	CreateTask(context.Context, Scope, TaskInput, Mutation) (Task, error)
	CancelTask(context.Context, Scope, ID, string, Mutation) (Task, error)
	Attempts(context.Context, Scope, ID, PageQuery) (Page[Attempt], error)
	StartAttempt(context.Context, Scope, ID, AttemptInput, Mutation) (Attempt, error)
	ArtifactVersions(context.Context, Scope, ArtifactQuery) (Page[ArtifactVersion], error)
	ArtifactVersion(context.Context, ID, ID) (ArtifactVersion, error)
	ArtifactContent(context.Context, ID, ID, string) (ArtifactContent, error)
	Changes(context.Context, Scope, ChangesQuery) (Page[RunChanges], error)
	ChangeFile(context.Context, ID, ID, string) (WorktreeDiffPage, error)
	ChangeFileContent(context.Context, ID, ID, string) (ChangeFilePage, error)
	WorkspaceChanges(context.Context, ID) (WorkspaceChanges, error)
	WorkspaceFile(context.Context, ID, string, ID) (WorkspaceFileContent, error)
	WorktreeReview(context.Context, ID, ID, WorktreeReviewQuery) (WorktreeReview, error)
	WorktreeThreeWay(context.Context, ID, ID, string) (WorktreeMergePlan, error)
	SyncWorktree(context.Context, ID, ID, WorktreeSyncInput, Mutation) (WorktreeSyncResult, error)
	WorktreeThreeWayDiff(context.Context, ID, ID, string, string, string, int64, string) (WorktreeDiffPage, error)
	WorktreeDiscardPreview(context.Context, ID, ID) (WorktreeDiscardPreview, error)
	DiscardWorktree(context.Context, ID, ID, WorktreeDiscardInput, Mutation) (Attempt, error)
	WorktreeDiffFile(context.Context, ID, ID, string, string, int64, string) (WorktreeDiffPage, error)
	WriteWorktreePatch(context.Context, ID, ID, string, io.Writer) error
	ApplyWorktree(context.Context, ID, ID, WorktreeApplyInput, Mutation) (WorktreeApplyResult, error)
	WorktreePublication(context.Context, ID, ID, PublicationAction) (PublicationView, error)
	PublishWorktree(context.Context, ID, ID, PublicationInput, Mutation) (PublicationView, error)
	ReleaseWorktree(context.Context, ID, ID, Mutation) (Attempt, error)
	CancelAttempt(context.Context, ID, ID, Mutation) (Attempt, error)
	ReconcileAttempt(context.Context, ID, ID, ReconcileInput, Mutation) (ReconcileResult, error)
	WorkInputs(context.Context, Scope, ID, PageQuery) (Page[TaskWorkInput], error)
	AddWorkInput(context.Context, Scope, ID, WorkInput, Mutation) (TaskWorkInput, error)
	Delegations(context.Context, Scope, ID, PageQuery) (Page[WorkDelegation], error)
	DelegateWork(context.Context, Scope, ID, DelegationInput, Mutation) (WorkDelegation, error)
	WorkReport(context.Context, Scope, ID, ID) (WorkReport, error)
	WorkReports(context.Context, Scope, ID, PageQuery) (Page[WorkReport], error)
	HandbackWork(context.Context, Scope, ID, HandbackInput, Mutation) (WorkReport, error)
	UploadAttachment(context.Context, Scope, string, io.Reader, string) (Attachment, error)
	AttachmentContent(context.Context, Scope, ID) (AttachmentContent, error)
	Experiences(context.Context, Scope, string, PageQuery) (Page[ProjectExperience], error)
	SaveExperience(context.Context, ID, ExperienceInput, Mutation) (ProjectExperience, error)
	RetireExperience(context.Context, ID, ID, RetireExperienceInput, Mutation) (ProjectExperience, error)
	ShareExperience(context.Context, ID, ID, ShareExperienceInput, Mutation) (MessageResult, error)
	Inbox(context.Context) ([]InboxChannel, error)
	InboxMessages(context.Context, Scope, ID, bool, PageQuery) (Page[InboxMessage], error)
	MarkInboxRead(context.Context, InboxReadInput, Mutation) (int, error)
	PendingDecisions(context.Context, Scope, PageQuery) (Page[Decision], error)
	DecisionReceipts(context.Context, Scope, PageQuery) (Page[Decision], error)
	AnswerDecision(context.Context, ID, AnswerInput, Mutation) (Decision, error)
	DraftSkill(context.Context, SkillDraftRequest, Mutation) (SkillDraftJob, error)
	InstalledSkills(context.Context, string, PageQuery) (Page[SkillSnapshot], error)
	Skills(context.Context, Scope, string, PageQuery) (Page[SkillSnapshot], error)
	Skill(context.Context, Scope, ID) (SkillSnapshot, error)
	SaveSkill(context.Context, SkillInput, Mutation) (SkillSnapshot, error)
	PreviewSkills(context.Context, SkillPreviewInput) (SkillImportPreview, error)
	ImportSkills(context.Context, SkillImportInput, Mutation) (Page[SkillSnapshot], error)
	SkillVersions(context.Context, ID, ID, PageQuery) (SkillVersions, error)
	RollbackSkill(context.Context, ID, SkillRollbackInput, Mutation) (SkillSnapshot, error)
	SetSkillAccess(context.Context, ID, SkillAccessInput, Mutation) (SkillSnapshot, error)
	SetSkillLocalWatch(context.Context, ID, SkillWatchInput, Mutation) (SkillSnapshot, error)
	ProviderAccounts(context.Context) ([]ProviderAccountStatus, error)
	CreateProviderAccount(context.Context, ProviderAccountInput, Mutation) (ProviderAccountStatus, error)
	UpdateProviderAccount(context.Context, ID, ProviderAccountUpdate, Mutation) (ProviderAccountStatus, error)
	RemoveProviderAccount(context.Context, ID, int64, Mutation) (ProviderAccount, error)
	Providers(context.Context) ([]ProviderStatus, error)
	ReprobeProviders(context.Context) ([]ProviderStatus, error)
	ProviderInstallations(context.Context) ([]ProviderInstallations, error)
	SelectProviderBinary(context.Context, string, ProviderBinary, Mutation) (ProviderBinary, error)
	ConfigureProviderConnection(context.Context, string, ConnectionModel, Mutation) (ConnectionModel, error)
	UnknownAttempts(context.Context, Scope, PageQuery) (Page[UnknownAttempt], error)
	SessionLogs(context.Context, SessionLogQuery) (Page[SessionLog], error)
	RunTargets(context.Context, Scope) (Page[RunTarget], error)
	AgentRuns(context.Context, Scope, ID, PageQuery) (Page[AgentRun], error)
	InspectionService
	Budgets(context.Context) (BudgetReport, error)
	BudgetTargets(context.Context, BudgetScope, string) (Page[BudgetTarget], error)
	SaveBudgets(context.Context, BudgetConfig, Mutation) (BudgetReport, error)
	SettleBudget(context.Context, ID, float64, Mutation) (BudgetReport, error)
	Usage(context.Context, UsageQuery) (UsageReport, error)
	Quotas(context.Context) (QuotaReport, error)
	SetQuotaSettings(context.Context, QuotaSettings, Mutation) (QuotaReport, error)
	DismissQuotaAlert(context.Context, ID, Mutation) (QuotaReport, error)
	RefreshQuota(context.Context, QuotaTarget) (QuotaReport, error)
	AgentRun(context.Context, ID) (AgentRun, error)
	AgentRunActivity(context.Context, ID, PageQuery) (RunActivity, error)
	AgentRunTrace(context.Context, ID) (RunTrace, error)
	ListMemberTools(context.Context, ExecutionIdentity) ([]ToolName, error)
	AuthenticateMember(context.Context, string) (ExecutionIdentity, error)
	CallMemberTool(context.Context, ExecutionIdentity, MemberCall) (any, error)
	ObserveMCP(context.Context, ExecutionIdentity)
}
