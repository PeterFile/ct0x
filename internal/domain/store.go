package domain

import (
	"context"
	"encoding/json"
	"time"
)

type WakeupState string

const (
	WakeupPending    WakeupState = "pending"
	WakeupClaimed    WakeupState = "claimed"
	WakeupSettled    WakeupState = "settled"
	WakeupSuppressed WakeupState = "suppressed"
)

const DelegationBatchIDPrefix = "delegation-batch-"
const DelegationInterimIDPrefix = "delegation-interim-"

type Wakeup struct {
	ID ID
	Scope
	DeliveryID    ID
	MemberID      ID
	TaskID        ID
	AssignmentID  ID
	AttemptID     ID
	UseWorktree   bool
	BaseCommit    string
	Reason        string
	RetryOfTurnID ID
	RetryCount    int
	NotBefore     *time.Time
	State         WakeupState
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type WakeupProvider struct {
	ID            string
	RequiresModel bool
}

type DispatchIntent struct {
	Input     *MessageInput
	Snapshot  json.RawMessage
	Proposal  json.RawMessage
	Detail    string
	Attempts  int
	Sequence  int64
	SourceID  ID
	MessageID ID
	Scope
	State        string
	DeliveryID   ID
	MemberID     ID
	RouteKind    string
	JoinNoticeID ID
	CompletedAt  *time.Time
	CreatedAt    time.Time
}

type TaskFactHead struct {
	TaskRevision       int64
	Revision           int64
	ConstraintRevision int64
	Constraint         string
}

type Discussion struct {
	Scope
	OriginMessageID    ID
	TriggerMessageID   ID
	RootInviterID      ID
	TaskTurnID         ID
	MaxInviteHops      int
	MaxTargetedWakes   int
	Step               int
	InviteHops         int
	TargetedWakes      int
	PendingWakes       int
	LatestInvitationID ID
	Versioned          bool
	Closed             bool
	CreatedAt          time.Time
}

type DiscussionEventKind string

const (
	DiscussionInvite  DiscussionEventKind = "invite"
	DiscussionReply   DiscussionEventKind = "reply"
	DiscussionResolve DiscussionEventKind = "resolve"
)

type DiscussionEvent struct {
	Scope
	OriginMessageID     ID
	MessageID           ID
	SourceMessageID     ID
	TriggerMessageID    ID
	ActorID             ID
	RecipientID         ID
	DeliveryID          ID
	RelatedInvitationID ID
	Kind                DiscussionEventKind
	ExpectedReply       string
	Route               *DiscussionRoute
	CreatedAt           time.Time
}

type DiscussionRoute struct {
	ParentDeliveryID ID     `json:"parent_delivery_id,omitempty"`
	TaskTurnID       ID     `json:"task_turn_id,omitempty"`
	Depth            int    `json:"depth"`
	PolicyID         ID     `json:"policy_id"`
	PolicyRevision   int64  `json:"policy_revision"`
	BodyFingerprint  string `json:"body_fingerprint,omitempty"`
	Outcome          string `json:"outcome"`
}

type DiscussionBranch struct {
	Discussion
	MessageID      ID
	ActorID        ID
	Depth          int
	PolicyID       ID
	PolicyRevision int64
}

type PrivateDiscussionBarrier struct {
	WaitingInvitees  int
	ReplyScheduled   bool
	RepliesCount     int
	ExplicitlyClosed bool
}

type ResourceClaim struct {
	Key    string
	NodeID ExecutionNodeID
	Scope
	TurnID    ID
	AttemptID ID
	MemberID  ID
	CreatedAt time.Time
}

type IdempotencyRecord struct {
	Operation     string
	ActorID       ID
	ScopeID       ID
	Key           string
	PayloadSHA256 string
	RecordID      ID
	Result        json.RawMessage
	CreatedAt     time.Time
}

type AuditEvent struct {
	ID ID
	Scope
	ActorID    ID
	Type       string
	EntityType string
	EntityID   ID
	Payload    json.RawMessage
	CreatedAt  time.Time
}

type Store interface {
	View(context.Context, func(Reader) error) error
	Update(context.Context, func(Transaction) error) error
}

type Reader interface {
	ArtifactFeedbackTarget(projectID, artifactID ID, predecessor string) (ArtifactVersion, error)
	ArtifactFeedbackTransfer(Turn, string) (ID, error)
	ArtifactNotes(ID, ArtifactNoteQuery) (Page[ArtifactNote], error)
	ArtifactFeedbackProgress(Scope, ID) (ArtifactFeedbackProgress, error)
	ArtifactPacket(turnID, packetID ID, offset int64, length int) ([]byte, int64, error)
	Conversations() (Conversations, error)
	PrimaryChatID(ID) (ID, error)
	BotCheckinPending(BotCheckinKey) (bool, error)
	DirectChatReader
	ScheduleReader
	DocumentReader
	MemoryReader
	RoutingReader
	SteerReader
	RootBudgetReader
	BudgetReader
	InspectionReader
	DefaultExecutionNode() (ExecutionNodeID, error)
	Workspace() (Workspace, error)
	QuotaSettings() (QuotaSettings, error)
	AccountQuota(string, ID, int64) (AccountQuota, error)
	Idempotency(IdempotencyRecord) (*IdempotencyRecord, error)
	ProviderSnapshot(ProviderSelection) (ProviderStatus, error)
	ProviderObservation(string) (ProviderStatus, error)
	ProviderAccounts() ([]ProviderAccount, error)
	AccountAssignments() ([]AccountAssignment, error)
	ProviderAccount(ID) (ProviderAccount, error)
	ProviderChoices() (map[string]ProviderChoice, error)
	Projects(PageQuery) (Page[Project], error)
	Project(ID) (Project, error)
	TaskRepositories(Scope, ID) ([]ProjectRepository, error)
	WorktreeOwner(ID, ID) (Attempt, error)
	ProjectRepositories(ID) ([]ProjectRepository, error)
	ProjectRepository(ID, ID) (ProjectRepository, error)
	RepositoryBindings(ExecutionNodeID) ([]ProjectRepository, error)
	Channels(ID, PageQuery) (Page[Channel], error)
	Channel(Scope) (Channel, error)
	NextChannelDiscussion() (ChannelDiscussion, error)
	ChannelNamingClaimed(ID) (bool, error)
	ChannelByName(ID, string) (Channel, error)
	Bots(PageQuery) (Page[Bot], error)
	Bot(ID) (Bot, error)
	PrimaryBot() (Bot, error)
	BotRoster(ID, string) ([]BotRosterEntry, error)
	BotRosterByID(ID, []ID) ([]BotRosterEntry, error)
	ChannelBotPeers(Scope, ID) ([]ChannelBotPeer, error)
	BotWorkLog(ID, BotWorkQuery) (Page[BotWorkEntry], error)
	ActiveBotMembers(Scope, ID) ([]Member, error)
	Profiles(PageQuery) (Page[AgentProfile], error)
	Profile(ID) (AgentProfile, error)
	Members(Scope, PageQuery) (Page[Member], error)
	ChatRecruits(Message) ([]Member, error)
	MemberDirectory(Scope, PageQuery) (Page[Member], error)
	MemberWork(Scope, ID, PageQuery) (Page[MemberWorkItem], error)
	RetiringMemberCount(Scope) (int, error)
	PendingMemberDelegations(Scope, ID) ([]Wakeup, error)
	SettledTeamMembers(Scope, ID) ([]Member, error)
	Member(Scope, ID) (Member, error)
	Policy(Scope) (Policy, error)
	ContextFacts(Scope, ID) ([]ContextFact, error)
	Attachment(Scope, ID) (Attachment, error)
	AttachmentDelivered(Scope, ID, ID) (bool, error)
	Message(Scope, ID) (Message, error)
	MessagesByID(Scope, []ID) (map[ID]Message, error)
	PrivateDiscussionReplies(Scope, ID) ([]Message, error)
	LatestMessageDispatch(Scope, ID) (DispatchIntent, error)
	DeadLetters(Scope, DeadLetterQuery, []ID) (Page[DeadLetterRecord], error)
	DeadLetterHistory(Scope, ID) ([]DeadLetterEvent, error)
	UnsentDelivery(Wakeup) (bool, error)
	InterruptedAdministrator(Scope) (ID, error)
	PendingChannelRoutes(int) ([]DispatchIntent, error)
	AssignmentRequests(Scope, ID) ([]AuditEvent, error)
	MessageRouteEvents(Scope, ID) ([]AuditEvent, error)
	ChannelHistory(Scope, ToolReadHistoryInput) (Page[HistoryRecord], error)
	History(Scope, HistoryQuery) (Page[Message], error)
	TaskHistory(Scope, ID, HistoryQuery) (Page[Message], error)
	RecentChatResponders(Scope, int) ([]ID, error)
	RecentChatContributions(Scope, int64) ([]HistoryRecord, error)
	Delivery(Scope, ID) (Delivery, error)
	CompactionProcessEvents(Scope, ID) ([]AuditEvent, error)
	WakeupQueue(n int, after Wakeup, providers ...WakeupProvider) ([]Wakeup, error)
	Wakeup(ID) (Wakeup, error)
	DelegationHandoverPending(ID) (bool, error)
	PendingAttemptWakeup(Attempt) (Wakeup, error)
	PendingAuthorizedWorkWakeups(Attempt, ID) ([]Wakeup, error)
	HasCanceledUnclaimedAttempt(Wakeup) (bool, error)
	Sessions(Scope, PageQuery) (Page[Session], error)
	LatestContextWindow(Session) (*ContextWindowObservation, error)
	SessionCompactions(Scope, ID, PageQuery) (Page[CompactionRecord], error)
	Session(Scope, ID) (Session, error)
	MemberSession(Scope, ID, ID) (Session, error)
	PendingChatWakeups(Scope, ID, int) ([]Wakeup, error)
	TurnWakeups(ID) ([]Wakeup, error)
	TurnHasAdditionalInput(ID) (bool, error)
	LastDeliveryTurn(Scope, ID) (Turn, error)
	Turn(ID) (Turn, error)
	ExecutorSwitchOwner(TaskDetails, ID) (bool, error)
	ExecutorInputOutstanding(ID) (bool, error)
	ExecutorRetrySource(TaskDetails, TaskExecutorSwitch) (Turn, error)
	PendingExecutorInputs(Wakeup) ([]Wakeup, error)
	ExecutorSwitchRetry(Attempt, Wakeup) (bool, error)
	ExecutorSwitchMatches(TaskExecutorSwitch, Wakeup) (bool, error)
	CurrentExecutorSwitch(assignment ID) (TaskExecutorSwitch, error)
	PreviousExecutorTurns(TaskExecutorSwitch) ([]Turn, error)
	ExecutorSwitchInputPending(TaskExecutorSwitch) (bool, error)
	TurnRoute(ID) (ExecutionRoute, error)
	ActiveTurns() ([]Turn, error)
	HasRetiredExecution(Scope, ID) (bool, error)
	Terminal(Scope, ID) (TerminalRun, error)
	Terminals(Scope) ([]TerminalRun, error)
	ActiveTerminals() ([]TerminalRun, error)
	CountActiveTerminals() (int, error)
	SessionLogs(SessionLogQuery) (Page[SessionLog], error)
	AgentRuns(Scope, ID, PageQuery) (Page[AgentRun], error)
	UsageReceipts(UsageQuery, func(UsageReceipt)) error
	UsageSummarySources(UsageQuery) (UsageSummarySources, error)
	AgentRun(ID) (AgentRun, error)
	AgentRunActivity(ID, PageQuery) (RunActivity, error)
	AgentRunTrace(ID) (RunTrace, error)
	RunPublishedMessage(Turn, ID) (bool, error)
	TurnPassedToPeer(Turn) (bool, error)
	NativeVerificationTree(Scope, ID) (NativeVerificationTree, error)

	UnknownAttempts(Scope, PageQuery) (Page[UnknownAttempt], error)
	Claims(ID) ([]ResourceClaim, error)
	TurnExecutionRoots(ID) ([]TurnExecutionRoot, error)
	AllClaimedExecutionRoots() ([]TurnExecutionRoot, error)
	ChannelTodos(Scope, PageQuery) (Page[ChannelTodo], error)
	ChannelTodo(Scope, ID) (ChannelTodo, error)
	Tasks(Scope, PageQuery) (Page[Task], error)
	SubareaPreviews(Scope, []ID) (map[ID]*SubareaPreview, error)
	Task(Scope, ID) (TaskDetails, error)
	TaskActivity(Scope, ID) ([]TaskEvent, error)
	TaskView(Scope, ID) (TaskDetails, error)
	TaskGraph(Scope) (TaskGraph, error)
	TaskDependencyResults(Scope, ID) ([]TaskDependencyResult, error)
	TaskDependencyState(Scope, ID) (unclaimed bool, waiting bool, err error)
	StartedDependents(Scope, ID, ID) ([]ID, error)
	TaskTextOrigin(Scope, ID) (TaskTextOrigin, error)
	TaskTextSources(Scope, ID) (TaskTextSources, error)
	ActiveTasks(Scope) ([]Task, error)
	TaskMessageTail(Scope, ID) (int64, error)
	TaskMessages(Scope, ID, int64, int64) ([]TaskMessage, error)
	TasksByAssignee(Scope, ID) ([]Task, error)
	Attempts(Scope, ID, PageQuery) (Page[Attempt], error)
	Attempt(ID, ID) (Attempt, error)
	ProjectVersionWriters(Turn) (map[string]ProjectFileVersion, error)
	RelatedProjectJournals(Turn) ([]TurnExecutionRoot, error)
	ArtifactVersions(Scope, ArtifactQuery) (Page[ArtifactVersion], error)
	ArtifactVersion(projectID, versionID ID) (ArtifactVersion, error)
	ArtifactFile(projectID, versionID ID, resource string) (ArtifactResource, error)
	ArtifactEntrypoints(projectID ID, rootKey string, changed []string) ([]string, error)
	Changes(Scope, ChangesQuery) (Page[RunChanges], error)
	ChangeFile(ID, ID, string) (WorktreeDiffPage, error)
	LatestProjectTurn(ID) (Turn, error)
	RunChangePatches(ID, ID) (map[string]WorktreeDiffPage, error)
	WorktreeSeal(ID, ID) (WorktreeSeal, error)
	WorktreeSync(ID, ID) (WorktreeSyncRecord, error)
	InterruptedWorktreeSource(Attempt) (ID, error)
	WorktreeContinuationMatches(Wakeup, Attempt) (bool, error)
	WorktreeApplication(ID, ID) (WorktreeApplication, error)
	PublicationRequest(Scope, ID) (PublicationRequest, error)
	ActivePublicationRequest(Scope, ID) (PublicationRequest, error)
	ReadyPublicationRequests(ID) ([]PublicationRequest, error)
	PublicationTreeChanged(ID, ID, string) (bool, error)
	PublicationWorkInput(PublicationRequest) (WorkInput, error)
	WorktreePublication(Scope, ID, string) (WorktreePublication, error)
	ContinuationPublications(Scope, ID) ([]WorktreePublication, error)
	WorktreeDiscard(ID, ID) (WorktreeDiscardRecord, error)
	RepositorySetupEvents(Scope, ID) ([]AuditEvent, error)
	WorktreeVolumeRecord(ID, ID) (WorktreeVolumeRecord, error)
	NativeWorkerRecord(Scope, ID) (NativeWorkerRecord, error)
	TurnAttempt(ID) (Attempt, error)
	OwnerOutcome(Attempt) (TaskStatus, error)
	UnfinishedDelegationSummaries() ([]Attempt, error)
	TaskWorkPending(Attempt) (bool, error)
	InterruptedByPause(Attempt) (bool, error)
	TaskForDiscussionWake(Wakeup) (ID, error)
	WorkInputs(Scope, ID, PageQuery) (Page[TaskWorkInput], error)
	Inbox(ID) ([]InboxChannel, error)
	InboxMessages(ID, Scope, ID, bool, PageQuery) (Page[InboxMessage], error)
	CurrentDecisionReport(ID, ID) (DecisionReport, error)
	PendingDecisions(Scope, PageQuery) (Page[Decision], error)
	DecisionReceipts(Scope, PageQuery) (Page[Decision], error)
	Decision(ID) (Decision, error)
	Skills(Scope, string, PageQuery) (Page[SkillSnapshot], error)
	InstalledSkills(string, PageQuery) (Page[SkillSnapshot], error)
	AvailableSkills(Scope, string, PageQuery) (Page[SkillSnapshot], error)
	Skill(Scope, ID) (SkillSnapshot, error)
	SkillSourceLatest(Scope, SkillSource, string) (SkillSourceHead, error)
	ImportedSkill(ID, ID) (SkillSnapshot, SkillImportSource, error)
	LocalSkillWatch(string) (LocalSkillWatch, error)
	WatchedSkills(string, int) ([]WatchedSkill, error)
	SkillImportConflict(ID, string, string) (bool, error)
	SkillVersions(ID, string, PageQuery) (Page[SkillSnapshot], error)
	TurnSkills(ID) ([]SkillSnapshot, error)
	Experiences(Scope, string, PageQuery) (Page[ProjectExperience], error)
	PromptExperiences(Scope, ID) ([]ProjectExperience, error)
	Experience(ID, ID) (ProjectExperience, error)
	Delegation(Scope, ID) (WorkDelegation, error)
	Delegations(Scope, ID, PageQuery) (Page[WorkDelegation], error)
	DelegationCount(Scope, ID) (int, error)
	ChildDelegationReports(Scope, ID) ([]WorkReport, error)
	HasChildDelegationReportDelivery(Scope, ID, ID) (bool, error)
	WorkReport(Scope, ID, ID) (WorkReport, error)
	WorkReports(Scope, ID, PageQuery) (Page[WorkReport], error)
	Discussion(Scope, ID) (Discussion, error)
	DiscussionBranch(Scope, ID, ID) (DiscussionBranch, error)
	DiscussionHasFollowup(Scope, ID) (bool, error)
	DiscussionFingerprintSeen(Scope, ID, string) (bool, error)
	DiscussionParticipants(Scope, ID) ([]ID, error)
	PrivateDiscussionBarrier(Scope, ID, ID) (PrivateDiscussionBarrier, error)
}

type Transaction interface {
	InsertArtifactGroup(ArtifactFeedbackGroup) error
	SaveArtifactNote(ArtifactNote) error
	DeleteArtifactNote(ArtifactNoteRef) error
	SaveArtifactPacket(turnID, packetID ID, body []byte) error
	DropArtifactPacket(turnID ID) error
	SetConversationPin(ConversationPin) (bool, error)
	DirectChatTransaction
	ScheduleTransaction
	DocumentTransaction
	MemoryTransaction
	RoutingTransaction
	SteerTransaction
	RootBudgetTransaction
	BudgetTransaction
	InspectionTransaction
	InsertExecutionNode(ExecutionNodeID) error
	Reader
	SaveProviderSnapshot(ProviderStatus) error
	SaveProviderObservation(ProviderStatus) error
	SaveQuotaSettings(QuotaSettings) error
	SaveAccountQuota(AccountQuota) error
	SaveProviderAccount(ProviderAccount) error
	SaveAccountPolicy(string, ID, AccountPolicy) error
	DeleteProviderAccount(ID) error
	SaveProviderChoice(string, ProviderChoice) error
	InsertProject(Project) error
	InsertTaskRepositories(Task, []ProjectRepository) error
	InsertRepositoryWorktree(Attempt, RepositoryWorktree) error
	ReleaseRepositoryWorktree(Attempt, ID) error
	SaveProjectRepository(ProjectRepository) error
	RemoveProjectRepository(ID, ID) error
	InsertChannel(Channel) error
	QuickChannelName(ID) (string, error)
	StartChannelNaming(ID) error
	RegisterBotGroup(Scope) error
	ClaimChannelNaming(ID) error
	FailChannelNaming(ID) error
	ClearChannelNaming(ID) error
	SaveProjectMetadata(Project) error
	SaveChannelMetadata(Channel) error
	PurgeScope(AuditEvent, string) error
	ScopeBusy(Scope) (bool, error)
	SaveBot(Bot) error
	SetPrimaryBot(ID) error
	DismissBotCheckin(BotCheckinKey) error
	SaveProfile(AgentProfile) error
	SaveMember(Member) error
	NextPolicyRevision(Scope) (int64, error)
	InsertPolicy(Policy) error
	WithdrawStalePolicyDecisions(Scope, time.Time) ([]DecisionRef, error)
	WithdrawStaleTaskDecisions(Scope, ID, time.Time) (bool, error)
	ReconcileMemberDecisions(Scope, ID, time.Time) ([]DecisionRef, error)
	MatchingPendingDecision(Decision) (Decision, error)
	InsertDecisionReport(DecisionReport) error
	TaskFactHead(Scope, ID) (TaskFactHead, error)
	InsertContextFact(ContextFact) error
	InsertAttachment(Attachment) error
	BindAttachment(Scope, ID, ID) error
	InsertMessage(Message) (Message, error)
	InsertDelivery(Delivery) error
	AcceptDelivery(ID, time.Time) error
	SaveWakeup(Wakeup) error
	SaveDispatch(DispatchIntent) error
	RecordDeadLetterAction(DeadLetter, DeadLetterState, []ID, time.Time) error
	RequeueDeadLetter(Wakeup, time.Time) error
	SaveSession(Session) error
	RecordSessionBotRoster(ID, string) error
	MarkInterruptedCompactions(time.Time, string) error
	InsertTurn(Turn) error
	RetryExecutorSwitch(TaskExecutorSwitch, ID, Attempt) error
	SaveExecutorSwitch(TaskExecutorSwitch, ExecutorSwitchStatus) error
	SaveTurnRoute(ID, ExecutionRoute) error
	LinkArtifactRoots(t Turn, root, prior string) error
	InsertArtifactVersions(Turn, []ArtifactVersion) error
	InsertRunChanges(RunChanges) error
	SavePublicationRequest(PublicationRequest) error
	SaveWorktreePublication(WorktreePublication) error
	InsertWorktreeSync(WorktreeSyncRecord) error
	BindWorktreeSync(ID, ID, string) error
	ActivateWorktreeSync(WorktreeSyncRecord, string) error
	ReleaseWorktreeSync(ID, ID) error
	ReserveReviewComment(WorktreePublication, string, string, ID) (bool, error)
	InsertTurnWakeup(ID, ID) error
	UpdateTurn(Turn, string) error
	InsertTerminal(TerminalRun) error
	UpdateTerminal(TerminalRun, TerminalState, TerminalLease) error
	RequeueUnstartedAttempt(Attempt, time.Time) error
	InsertClaim(ResourceClaim) error
	InsertTurnExecutionRoot(TurnExecutionRoot) error
	MoveStartingClaim(ResourceClaim, string) error
	ReleaseClaims(ID) error
	SaveChannelTodo(Scope, ChannelTodo) error
	SaveTask(Task) error
	ReopenTask(Task, Attempt, ID) error
	ReplaceTaskDependencies(Task, []ID) error
	ConsumeTaskDependencies(Scope, ID) error
	RestoreCancelledTask(Task) (Mandate, error)
	RestorePendingTaskInputs(Mandate, Assignment) ([]ID, error)
	LinkTaskMessage(TaskMessageLink) (TaskMessageLink, error)
	InsertMandate(Mandate) error
	EndMandate(Scope, ID, MandateStatus, string, time.Time) error
	SaveAssignment(Assignment) error
	SaveAttempt(Attempt) error
	InsertWorkInput(TaskWorkInput) error
	ConsumeWorkInput(Scope, ID, ID, ID, time.Time) error
	InsertConstraintImpact(Scope, ConstraintImpact) error
	MarkInboxRead(ID, InboxBoundary) error
	SaveDecision(Decision) error
	WithdrawNativeQuestions(time.Time) error
	InsertSkill(SkillSnapshot) error
	SaveSkillImportSource(ID, string, SkillImportSource) error
	SaveLocalSkillWatch(string, LocalSkillWatch) error
	SelectSkillCommit(SkillSnapshot) error
	TouchSkill(Scope, ID, time.Time) error
	MarkUndeclaredNativeSkillsMissing([]string) ([]ID, error)
	ReconcileSkillSources(ID, SkillSource, string, []string, []string) ([]SkillSourceChange, error)
	SaveSkillAccess(SkillSnapshot, SkillAccess) error
	BindSkill(ID, ID, time.Time) error
	InsertExplanation(Scope, ID, string, RunExplanation) error
	SaveExperience(ProjectExperience) error
	InsertDelegation(WorkDelegation) error
	RebindRetriedDelegations(Wakeup, Turn) error
	InsertWorkReport(WorkReport) error
	InsertDiscussion(Discussion) error
	InsertDiscussionEvent(DiscussionEvent) error
	ReserveIdempotency(IdempotencyRecord) (*IdempotencyRecord, error)
	CompleteIdempotency(IdempotencyRecord) error
	InsertAudit(AuditEvent) error
}
