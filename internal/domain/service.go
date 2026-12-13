package domain

import (
	"context"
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
		return "请核对写入前后的文件哈希并再次确认"
	default:
		return "内部错误"
	}
}

type Problem struct {
	Code         Code                   `json:"code"`
	Message      string                 `json:"message"`
	Writes       []ReconcileDetail      `json:"writes,omitempty"`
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

type EventType string

const (
	EventProject    EventType = "project"
	EventChannel    EventType = "channel"
	EventMessage    EventType = "message"
	EventDelivery   EventType = "delivery"
	EventMember     EventType = "member"
	EventPolicy     EventType = "policy"
	EventGrant      EventType = "grant"
	EventSession    EventType = "session"
	EventTurn       EventType = "turn"
	EventTask       EventType = "task"
	EventInbox      EventType = "inbox"
	EventDecision   EventType = "decision"
	EventArtifact   EventType = "artifact"
	EventOperation  EventType = "workspace_operation"
	EventSkill      EventType = "skill"
	EventExperience EventType = "experience"
	EventProfile    EventType = "agent_profile"
	EventProvider   EventType = "provider"
	EventReset      EventType = "reset"
)

type Event struct {
	ID   string    `json:"id"`
	Type EventType `json:"type"`
	Scope
	EntityID ID        `json:"entity_id,omitempty"`
	At       time.Time `json:"at"`
}

type EventBus interface {
	Publish(Event)
	Subscribe(ctx context.Context, scope Scope, after string) (<-chan Event, error)
}

type ExecutionTransport interface {
	Run(context.Context, RunRequest, func(ProviderEvent) error) (ExecutionReceipt, error)
	Compact(context.Context, RunRequest) (CompactionReceipt, error)
	Inspect(context.Context, ProcessIdentity) (ProcessState, error)
	Cancel(context.Context, ProcessIdentity, string) error
}

type Provider interface {
	ExecutionTransport
	Probe(context.Context) ([]ProviderStatus, error)
}

type NativeExecutionProvider interface {
	Provider
	SupportsNativeExecution(providerID string) bool
	InspectNativeWorker(context.Context, NativeWorkerIdentity) (ProcessState, error)
}

type OrdinaryKernelProvider interface {
	OrdinaryKernelRun(providerID string) bool
}

type NativeVerificationProvider interface {
	SupportsNativeVerification(providerID string) bool
}

type GatedLaunchProvider interface {
	Provider
	LaunchBootID() (string, error)
	GatesLaunch(providerID string) bool
}

type ModelAccountProvider interface {
	AlternateModelCandidate(ProviderSelection) func(model string) bool
}

type ModelAccountChecker interface {
	CheckModelAccount(context.Context, ProviderSelection, string) error
}

type Service interface {
	Events() EventBus
	Workspace(context.Context) (Workspace, error)
	Projects(context.Context, PageQuery) (Page[Project], error)
	Project(context.Context, ID) (Project, error)
	CreateProject(context.Context, ProjectInput, Mutation) (Project, error)
	UpdateProject(context.Context, ID, ScopeUpdate, Mutation) (Project, error)
	Channels(context.Context, ID, PageQuery) (Page[Channel], error)
	Channel(context.Context, Scope) (Channel, error)
	ChannelByName(context.Context, ID, string) (Channel, error)
	CreateChannel(context.Context, ID, ChannelInput, Mutation) (Channel, error)
	UpdateChannel(context.Context, Scope, ScopeUpdate, Mutation) (Channel, error)
	DeleteScope(context.Context, Scope, ScopeDeleteInput, Mutation) (ScopeDeleteReceipt, error)
	Profiles(context.Context, PageQuery) (Page[AgentProfile], error)
	SaveProfile(context.Context, ID, ProfileInput, Mutation) (AgentProfile, error)
	ArchiveProfile(context.Context, ID, Mutation) (AgentProfile, error)
	Members(context.Context, Scope, PageQuery) (Page[Member], error)
	MemberDirectory(context.Context, Scope, PageQuery) (Page[Member], error)
	MemberWork(context.Context, Scope, ID, PageQuery) (Page[MemberWorkItem], error)
	SaveMember(context.Context, Scope, ID, MemberInput, Mutation) (Member, error)
	LeaveMember(context.Context, Scope, ID, Mutation) (Member, error)
	History(context.Context, Scope, HistoryQuery) (Page[Message], error)
	SendMessage(context.Context, Scope, MessageInput, Mutation) (MessageResult, error)
	RerouteMessage(context.Context, Scope, ID, RerouteMessageInput, Mutation) (MessageResult, error)
	Policy(context.Context, Scope) (Policy, error)
	PreviewPolicy(context.Context, Scope, PolicyPreviewInput) (PolicyPreview, error)
	SavePolicy(context.Context, Scope, PolicyInput, Mutation) (Policy, error)
	Grants(context.Context, Scope, PageQuery) (Page[WorkspaceGrant], error)
	SaveGrant(context.Context, Scope, ID, GrantInput, Mutation) (WorkspaceGrant, error)
	RevokeGrant(context.Context, Scope, ID, Mutation) (WorkspaceGrant, error)
	ArtifactGrants(context.Context, Scope, PageQuery) (Page[ArtifactReadGrant], error)
	GrantArtifactRead(context.Context, Scope, ArtifactReadGrantInput, Mutation) (ArtifactReadGrant, error)
	RevokeArtifactRead(context.Context, Scope, ID, Mutation) (ArtifactReadGrant, error)
	Sessions(context.Context, Scope, PageQuery) (Page[Session], error)
	SessionContext(context.Context, Scope, ID, PageQuery) (SessionContext, error)
	CompactSession(context.Context, Scope, ID, Mutation) (Session, error)
	RecoverCompaction(context.Context, Scope, ID, Mutation) (Session, error)
	Tasks(context.Context, Scope, PageQuery) (Page[Task], error)
	Task(context.Context, Scope, ID) (TaskDetails, error)
	CreateTask(context.Context, Scope, TaskInput, Mutation) (Task, error)
	CancelTask(context.Context, Scope, ID, string, Mutation) (Task, error)
	RebindDependency(context.Context, Scope, ID, ID, DependencyPin, Mutation) (Dependency, error)
	Attempts(context.Context, Scope, ID, PageQuery) (Page[Attempt], error)
	StartAttempt(context.Context, Scope, ID, AttemptInput, Mutation) (Attempt, error)
	Changes(context.Context, Scope, ChangesQuery) (Page[RunChanges], error)
	ChangeFile(context.Context, ID, ID, string) (WorktreeDiffPage, error)
	WorktreeReview(context.Context, ID, ID, WorktreeReviewQuery) (WorktreeReview, error)
	WorktreeThreeWay(context.Context, ID, ID, string) (WorktreeMergePlan, error)
	WorktreeThreeWayDiff(context.Context, ID, ID, string, string, string, int64, string) (WorktreeDiffPage, error)
	WorktreeDiscardPreview(context.Context, ID, ID) (WorktreeDiscardPreview, error)
	DiscardWorktree(context.Context, ID, ID, WorktreeDiscardInput, Mutation) (Attempt, error)
	WorktreeDiffFile(context.Context, ID, ID, string, string, int64, string) (WorktreeDiffPage, error)
	WriteWorktreePatch(context.Context, ID, ID, string, io.Writer) error
	ApplyWorktree(context.Context, ID, ID, WorktreeApplyInput, Mutation) (WorktreeApplyResult, error)
	ReleaseWorktree(context.Context, ID, ID, Mutation) (Attempt, error)
	CancelAttempt(context.Context, ID, ID, Mutation) (Attempt, error)
	ReconcileAttempt(context.Context, ID, ID, ReconcileInput, Mutation) (ReconcileResult, error)
	WorkInputs(context.Context, Scope, ID, PageQuery) (Page[TaskWorkInput], error)
	AddWorkInput(context.Context, Scope, ID, WorkInput, Mutation) (TaskWorkInput, error)
	Delegations(context.Context, Scope, ID, PageQuery) (Page[WorkDelegation], error)
	DelegateWork(context.Context, Scope, ID, DelegationInput, Mutation) (WorkDelegation, error)
	WorkReports(context.Context, Scope, ID, PageQuery) (Page[WorkReport], error)
	HandbackWork(context.Context, Scope, ID, HandbackInput, Mutation) (WorkReport, error)
	Submissions(context.Context, Scope, ID, PageQuery) (Page[Submission], error)
	Submit(context.Context, Scope, ID, SubmissionInput, Mutation) (Submission, error)
	Verifications(context.Context, Scope, ID, PageQuery) (Page[Verification], error)
	Verify(context.Context, Scope, ID, VerificationInput, Mutation) (Verification, error)
	VerificationCandidates(context.Context, Scope, ID, ID, PageQuery) (VerificationCandidatePage, error)
	RequestVerification(context.Context, Scope, ID, VerificationRequestInput, Mutation) (Verification, error)
	Reviews(context.Context, Scope, ID, PageQuery) (Page[Review], error)
	Review(context.Context, Scope, ID, ReviewInput, Mutation) (Review, error)
	Artifacts(context.Context, Scope, PageQuery) (Page[Artifact], error)
	PublishArtifact(context.Context, Scope, PublishInput, Mutation) (ArtifactVersion, error)
	UploadArtifact(context.Context, Scope, string, io.Reader, string) (ArtifactVersion, error)
	ArtifactVersions(context.Context, Scope, ID, PageQuery) (Page[ArtifactVersion], error)
	ArtifactContent(context.Context, Scope, ArtifactRef) (ArtifactContent, error)
	GrantedArtifactContent(context.Context, Scope, ArtifactRef, ID) (ArtifactContent, error)
	ArtifactDiff(context.Context, Scope, ArtifactRef, ID) (ArtifactDiff, error)
	Experiences(context.Context, Scope, string, PageQuery) (Page[ProjectExperience], error)
	SaveExperience(context.Context, ID, ExperienceInput, Mutation) (ProjectExperience, error)
	RetireExperience(context.Context, ID, ID, RetireExperienceInput, Mutation) (ProjectExperience, error)
	ShareExperience(context.Context, ID, ID, ShareExperienceInput, Mutation) (MessageResult, error)
	Inbox(context.Context) ([]InboxChannel, error)
	InboxMessages(context.Context, Scope, bool, PageQuery) (Page[InboxMessage], error)
	MarkInboxRead(context.Context, InboxReadInput, Mutation) (int, error)
	PendingDecisions(context.Context, Scope, PageQuery) (Page[Decision], error)
	SubmissionReceipts(context.Context, Scope, []ID) ([]SubmissionReceipt, error)
	DecisionReceipts(context.Context, Scope, PageQuery) (Page[Decision], error)
	AnswerDecision(context.Context, ID, AnswerInput, Mutation) (Decision, error)
	Skills(context.Context, Scope, string, PageQuery) (Page[SkillSnapshot], error)
	Skill(context.Context, Scope, ID) (SkillSnapshot, error)
	SaveSkill(context.Context, SkillInput, Mutation) (SkillSnapshot, error)
	Providers(context.Context) ([]ProviderStatus, error)
	ReprobeProviders(context.Context) ([]ProviderStatus, error)
	ProviderInstallations(context.Context) ([]ProviderInstallations, error)
	SelectProviderBinary(context.Context, string, ProviderBinary, Mutation) (ProviderBinary, error)
	SelectPiModel(context.Context, PiModel, Mutation) (PiModel, error)
	UnknownAttempts(context.Context, Scope, PageQuery) (Page[UnknownAttempt], error)
	AgentRuns(context.Context, Scope, ID, PageQuery) (Page[AgentRun], error)
	Usage(context.Context, UsageQuery) (UsageReport, error)
	AgentRun(context.Context, ID) (AgentRun, error)
	AgentRunActivity(context.Context, ID, PageQuery) (RunActivity, error)
	AgentRunTrace(context.Context, ID) (RunTrace, error)
	AuthenticateMember(context.Context, string) (ExecutionIdentity, error)
	CallMemberTool(context.Context, ExecutionIdentity, MemberCall) (any, error)
	AuthenticateVerifier(context.Context, string) (ExecutionIdentity, error)
	CallVerifierTool(context.Context, ExecutionIdentity, MemberCall) (any, error)
	ObserveMCP(context.Context, ExecutionIdentity)
}
