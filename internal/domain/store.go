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
	State         string
	DeliveryID    ID
	MemberID      ID
	RouteKind     string
	JoinNoticeID  ID
	CompletedAt   *time.Time
	CreatedAt     time.Time
	Investigation *InvestigationDispatch
}

const InvestigationUnclassified = -1

type InvestigationDispatch struct {
	TurnID    ID
	PolicyID  ID
	Condition int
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

type ResourceClaim struct {
	Key    string
	NodeID ExecutionNodeID
	Scope
	TurnID    ID
	AttemptID ID
	MemberID  ID
	CreatedAt time.Time
}

type ArtifactReadReference struct {
	ArtifactRef
	ReadGrantID ID `json:"read_grant_id"`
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

const SubmissionArtifactGrantsEvent = "submission_artifact_grants"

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
	SteerReader
	RootBudgetReader
	DefaultExecutionNode() (ExecutionNodeID, error)
	Workspace() (Workspace, error)
	Idempotency(IdempotencyRecord) (*IdempotencyRecord, error)
	ProviderSnapshot(ProviderSelection) (ProviderStatus, error)
	ProviderObservation(string) (ProviderStatus, error)
	ProviderChoices() (map[string]ProviderChoice, error)
	Projects(PageQuery) (Page[Project], error)
	Project(ID) (Project, error)
	Channels(ID, PageQuery) (Page[Channel], error)
	Channel(Scope) (Channel, error)
	ChannelByName(ID, string) (Channel, error)
	Profiles(PageQuery) (Page[AgentProfile], error)
	Profile(ID) (AgentProfile, error)
	Members(Scope, PageQuery) (Page[Member], error)
	MemberDirectory(Scope, PageQuery) (Page[Member], error)
	RetiringMemberCount(Scope) (int, error)
	PendingMemberDelegations(Scope, ID) ([]Wakeup, error)
	SettledTeamMembers(Scope, ID) ([]Member, error)
	Member(Scope, ID) (Member, error)
	Policy(Scope) (Policy, error)
	Grants(Scope, PageQuery) (Page[WorkspaceGrant], error)
	Grant(Scope, ID) (WorkspaceGrant, error)
	ArtifactGrants(Scope, PageQuery) (Page[ArtifactReadGrant], error)
	ArtifactGrantRecord(Scope, ID) (ArtifactReadGrant, error)
	ArtifactGrant(Scope, ID, ArtifactRef) (ArtifactReadGrant, error)
	ArtifactGrantState(Scope, ID) (string, error)
	ArtifactReadReferences(Scope, ID, []ArtifactRef) ([]ArtifactReadReference, error)
	ActiveSubmissionArtifactGrants(Scope, ID, []ArtifactRef) ([]ArtifactReadReference, error)
	SealedSubmissionArtifactGrants(scope Scope, submitter, submission ID, refs []ArtifactRef) ([]ArtifactReadReference, error)
	ContextFacts(Scope, ID) ([]ContextFact, error)
	DirectoryConstraintSources(Scope, ID) ([]ContextFact, error)
	Attachment(Scope, ID) (Attachment, error)
	AttachmentDelivered(Scope, ID, ID) (bool, error)
	Message(Scope, ID) (Message, error)
	LatestMessageDispatch(Scope, ID) (DispatchIntent, error)
	PendingChannelRoutes(int) ([]DispatchIntent, error)
	MessageRouteEvents(Scope, ID) ([]AuditEvent, error)
	MessageRouteGrantGeneration(Scope) ([2]int64, error)
	WorkInputDirectoryLimit(Scope, ID) (WorkDirectoryLimit, error)
	History(Scope, HistoryQuery) (Page[Message], error)
	TaskHistory(Scope, ID, HistoryQuery) (Page[Message], error)
	RecentChatResponders(Scope, int) ([]ID, error)
	PreparationNotices(Scope, []ID) ([]PreparationNotice, error)
	Delivery(Scope, ID) (Delivery, error)
	DispatchQueueTail() (int64, error)
	DispatchQueue(int, int64) ([]DispatchIntent, error)
	EarlierInvestigations(DispatchIntent) (bool, bool, error)
	InvestigationEvents(Scope, ID) ([]AuditEvent, error)
	CompactionProcessEvents(Scope, ID) ([]AuditEvent, error)
	InvestigationSourceBlocked(Scope, ID, Message) (bool, error)
	WakeupQueue(n int, after Wakeup, providers ...WakeupProvider) ([]Wakeup, error)
	Wakeup(ID) (Wakeup, error)
	PendingAttemptWakeup(Attempt) (Wakeup, error)
	PendingAuthorizedWorkWakeups(Attempt, ID) ([]Wakeup, error)
	HasCanceledUnclaimedAttempt(Wakeup) (bool, error)
	Sessions(Scope, PageQuery) (Page[Session], error)
	Session(Scope, ID) (Session, error)
	MemberSession(Scope, ID, ID) (Session, error)
	PendingChatWakeups(Scope, ID, int) ([]Wakeup, error)
	TurnWakeups(ID) ([]Wakeup, error)
	LastDeliveryTurn(Scope, ID) (Turn, error)
	Turn(ID) (Turn, error)
	ActiveTurns() ([]Turn, error)
	Terminal(Scope, ID) (TerminalRun, error)
	Terminals(Scope) ([]TerminalRun, error)
	ActiveTerminals() ([]TerminalRun, error)
	CountActiveTerminals() (int, error)
	AgentRuns(Scope, ID, PageQuery) (Page[AgentRun], error)
	AgentRun(ID) (AgentRun, error)
	AgentRunActivity(ID, PageQuery) (RunActivity, error)
	RunPublishedMessage(Turn, ID) (bool, error)
	ArtifactReadCompleted(ExecutionIdentity, ArtifactRef, string, int64) (bool, error)
	SubmissionArtifactReadSequence(Turn, ID) (int64, error)
	NativeVerificationTree(Scope, ID) (NativeVerificationTree, error)
	NativeVerificationTarget(Scope, ID) (NativeVerificationTarget, error)
	NativeVerificationSubmission(Scope, ID) (NativeVerificationTarget, error)
	DarwinVerificationRecord(Scope, ID) (DarwinVerificationRecord, error)
	SuccessfulNativeVerificationCommand(Scope, ID, ID) (bool, error)

	UnknownAttempts(Scope, PageQuery) (Page[UnknownAttempt], error)
	Claims(ID) ([]ResourceClaim, error)
	TurnExecutionRoots(ID) ([]TurnExecutionRoot, error)
	AllClaimedExecutionRoots() ([]TurnExecutionRoot, error)
	Operations(ID) ([]WorkspaceOperation, error)
	Tasks(Scope, PageQuery) (Page[Task], error)
	Task(Scope, ID) (TaskDetails, error)
	TaskTextOrigin(Scope, ID) (TaskTextOrigin, error)
	TaskTextSources(Scope, ID) (TaskTextSources, error)
	SplitParentAuthority(Scope, ID) (Mandate, bool, error)
	ActiveTasks(Scope) ([]Task, error)
	TaskMessageTail(Scope, ID) (int64, error)
	TaskMessages(Scope, ID, int64, int64) ([]TaskMessage, error)
	TasksByAssignee(Scope, ID) ([]Task, error)
	Attempts(Scope, ID, PageQuery) (Page[Attempt], error)
	Attempt(ID, ID) (Attempt, error)
	Changes(Scope, ChangesQuery) (Page[RunChanges], error)
	ChangeFile(ID, ID, string) (WorktreeDiffPage, error)
	WorktreeRevision(ID, ID) (string, error)
	SubmissionWorktreeRevision(ID, ID) (string, error)
	WorktreeApplication(ID, ID) (WorktreeApplication, error)
	WorktreeDiscard(ID, ID) (WorktreeDiscardRecord, error)
	WorktreeVolumeRecord(ID, ID) (WorktreeVolumeRecord, error)
	WorktreeVolumeSubmission(Scope, ID) (WorktreeVolumeSubmission, error)
	NativeWorkerRecord(Scope, ID) (NativeWorkerRecord, error)
	TurnAttempt(ID) (Attempt, error)
	WorkInputs(Scope, ID, PageQuery) (Page[TaskWorkInput], error)
	Submissions(Scope, ID, PageQuery) (Page[Submission], error)
	Submission(Scope, ID) (Submission, error)
	SubmissionSealSequence(Scope, ID) (int64, error)
	Verifications(Scope, ID, PageQuery) (Page[Verification], error)
	Verification(Scope, ID) (Verification, error)
	AutomaticVerificationQueue(after int64, limit int) ([]AutomaticVerification, error)
	HasVerificationRequest(AutomaticVerification) (bool, error)
	InProgressAutomaticVerification(Scope, ExecutionNodeID, ID, ID, VerificationRequestInput) (Verification, error)
	Reviews(Scope, ID, PageQuery) (Page[Review], error)
	Artifacts(Scope, PageQuery) (Page[Artifact], error)
	Artifact(Scope, ID) (Artifact, error)
	ArtifactVersions(Scope, ID, PageQuery) (Page[ArtifactVersion], error)
	ArtifactVersion(Scope, ArtifactRef) (ArtifactVersion, error)
	Inbox(ID) ([]InboxChannel, error)
	InboxMessages(ID, Scope, bool, PageQuery) (Page[InboxMessage], error)
	PendingDecisions(Scope, PageQuery) (Page[Decision], error)
	SubmissionReceipts(Scope, []ID) ([]SubmissionReceipt, error)
	DecisionReceipts(Scope, PageQuery) (Page[Decision], error)
	Decision(ID) (Decision, error)
	Skills(Scope, string, PageQuery) (Page[SkillSnapshot], error)
	Skill(Scope, ID) (SkillSnapshot, error)
	TurnSkills(ID) ([]SkillSnapshot, error)
	Experiences(Scope, string, PageQuery) (Page[ProjectExperience], error)
	Experience(ID, ID) (ProjectExperience, error)
	Delegation(Scope, ID) (WorkDelegation, error)
	Delegations(Scope, ID, PageQuery) (Page[WorkDelegation], error)
	DelegationCount(Scope, ID) (int, error)
	ChildDelegationReports(Scope, ID) ([]WorkReport, error)
	HasChildDelegationReportDelivery(Scope, ID, ID) (bool, error)
	WorkReports(Scope, ID, PageQuery) (Page[WorkReport], error)
	DeliveredWorkReportAuthors(Scope, ID, int64) ([]ID, error)
	Discussion(Scope, ID) (Discussion, error)
	DiscussionBranch(Scope, ID, ID) (DiscussionBranch, error)
	DiscussionHasFollowup(Scope, ID) (bool, error)
	DiscussionFingerprintSeen(Scope, ID, string) (bool, error)
}

type Transaction interface {
	SteerTransaction
	RootBudgetTransaction
	InsertExecutionNode(ExecutionNodeID) error
	Reader
	SaveProviderSnapshot(ProviderStatus) error
	SaveProviderObservation(ProviderStatus) error
	SaveProviderChoice(string, ProviderChoice) error
	InsertProject(Project) error
	InsertChannel(Channel) error
	SaveProjectMetadata(Project) error
	SaveChannelMetadata(Channel) error
	PurgeScope(AuditEvent, string) error
	ScopeBusy(Scope) (bool, error)
	SaveProfile(AgentProfile) error
	SaveMember(Member) error
	NextPolicyRevision(Scope) (int64, error)
	InsertPolicy(Policy) error
	WithdrawStalePolicyDecisions(Scope, time.Time) ([]DecisionRef, error)
	WithdrawStaleTaskDecisions(Scope, ID, time.Time) (bool, error)
	ReconcileMemberDecisions(Scope, ID, time.Time) ([]DecisionRef, error)
	MatchingPendingDecision(Decision) (Decision, error)
	CurrentDecisionReport(ID, ID) (DecisionReport, error)
	InsertDecisionReport(DecisionReport) error
	InsertGrant(WorkspaceGrant) error
	RevokeGrant(Scope, ID, time.Time) error
	InsertArtifactGrant(ArtifactReadGrant) error
	RevokeArtifactGrant(Scope, ID, time.Time) error
	TaskFactHead(Scope, ID) (TaskFactHead, error)
	InsertContextFact(ContextFact) error
	InsertAttachment(Attachment) error
	BindAttachment(Scope, ID, ID) error
	InsertMessage(Message) (Message, error)
	InsertDelivery(Delivery) error
	AcceptDelivery(ID, time.Time) error
	SaveWakeup(Wakeup) error
	SaveDispatch(DispatchIntent) error
	BindInvestigationCondition(DispatchIntent, int) error
	RouteInvestigation(DispatchIntent, ID, ID, time.Time) error
	SaveSession(Session) error
	MarkInterruptedCompactions(time.Time, string) error
	InsertTurn(Turn) error
	InsertRunChanges(RunChanges, ID) error
	InsertTurnWakeup(ID, ID) error
	UpdateTurn(Turn, string) error
	InsertTerminal(TerminalRun) error
	UpdateTerminal(TerminalRun, TerminalState, TerminalLease) error
	RequeueUnstartedAttempt(Attempt, time.Time) error
	InsertClaim(ResourceClaim) error
	InsertTurnExecutionRoot(TurnExecutionRoot) error
	MoveStartingClaim(ResourceClaim, string) error
	ReleaseClaims(ID) error
	SaveOperation(WorkspaceOperation) (WorkspaceOperation, error)
	SaveTask(Task) error
	LinkTaskMessage(TaskMessageLink) (TaskMessageLink, error)
	InsertMandate(Mandate) error
	EndMandate(Scope, ID, MandateStatus, string, time.Time) error
	SaveAssignment(Assignment) error
	SaveDependency(Scope, Dependency) error
	PinDependency(Scope, Dependency) error
	RebindDependency(Scope, ID, Dependency) error
	AffectedTaskPins(Scope, ID, int64) ([]AffectedTaskPin, error)
	InsertLineage(TaskLineage) error
	SaveAttempt(Attempt) error
	InsertWorkInput(TaskWorkInput) error
	ConsumeWorkInput(Scope, ID, ID, ID, time.Time) error
	InsertConstraintImpact(Scope, ConstraintImpact) error
	InsertSubmission(Scope, Submission) error
	InsertVerification(Scope, Verification) error
	EnqueueAutomaticVerification(AutomaticVerification) error
	FinishAutomaticVerification(AutomaticVerification) error
	InsertReview(Scope, Review) error
	SaveArtifact(Artifact) error
	InsertArtifactVersion(Scope, ArtifactVersion) error
	MarkInboxRead(ID, InboxBoundary) error
	SaveDecision(Decision) error
	InsertSkill(SkillSnapshot) error
	SkillSourceLatest(Scope, SkillSource, string) (ID, time.Time, error)
	TouchSkill(Scope, ID, time.Time) error
	ReconcileSkillSources(ID, SkillSource, string, []string, []string) ([]SkillSourceChange, error)
	BindSkill(ID, ID, time.Time) error
	InsertExplanation(Scope, ID, string, RunExplanation) error
	SaveExperience(ProjectExperience) error
	InsertDelegation(WorkDelegation) error
	InsertWorkReport(WorkReport) error
	InsertDiscussion(Discussion) error
	InsertDiscussionEvent(DiscussionEvent) error
	ReserveIdempotency(IdempotencyRecord) (*IdempotencyRecord, error)
	CompleteIdempotency(IdempotencyRecord) error
	InsertAudit(AuditEvent) error
}
