package domain

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type RunState string

const (
	RunStarting          RunState = "starting"
	RunRunning           RunState = "running"
	RunCancelRequested   RunState = "cancel_requested"
	RunUnknown           RunState = "unknown"
	RunNotStarted        RunState = "not_started"
	RunSucceeded         RunState = "succeeded"
	RunFailed            RunState = "failed"
	RunAborted           RunState = "aborted"
	RunTruncated         RunState = "truncated"
	RunFailedReconciled  RunState = "failed_reconciled"
	RunAbortedAfterCrash RunState = "aborted_after_crash"
)

type CompactionState string

const (
	CompactionIdle      CompactionState = "idle"
	CompactionRequested CompactionState = "requested"
	CompactionCompleted CompactionState = "completed"
	CompactionFailed    CompactionState = "failed"
	CompactionReplaced  CompactionState = "replaced"
)

type Session struct {
	ID ID `json:"id"`
	Scope
	TaskID                    ID              `json:"task_id,omitempty"`
	Generation                int64           `json:"generation"`
	MemberID                  ID              `json:"member_id"`
	ProviderID                string          `json:"provider_id"`
	NativeSessionID           string          `json:"native_session_id,omitempty"`
	ResumedFromID             ID              `json:"resumed_from_session_id,omitempty"`
	DeliveredThroughSequence  int64           `json:"delivered_through_sequence"`
	ContextRevision           string          `json:"context_revision"`
	CompactionState           CompactionState `json:"compaction_state"`
	CompactedThroughSequence  int64           `json:"compacted_through_sequence,omitempty"`
	CompactedThroughMessageID ID              `json:"compacted_through_message_id,omitempty"`
	CompactionSummaryJSON     string          `json:"-"`
	CompactionRequestedAt     *time.Time      `json:"compaction_requested_at,omitempty"`
	CompactionCompletedAt     *time.Time      `json:"compaction_completed_at,omitempty"`
	CompactionError           string          `json:"compaction_error,omitempty"`
	ArchivedAt                *time.Time      `json:"archived_at,omitempty"`
	CreatedAt                 time.Time       `json:"created_at"`
	UpdatedAt                 time.Time       `json:"updated_at"`
}

type WorktreeState string

const (
	WorktreeActive   WorktreeState = "active"
	WorktreeReleased WorktreeState = "released"
)

type Worktree struct {
	Path       string        `json:"path"`
	BaseCommit string        `json:"base_commit"`
	State      WorktreeState `json:"state"`
}

type AttemptInput struct{}

type WorktreeReview struct {
	Branch          string             `json:"branch"`
	Revision        string             `json:"revision"`
	Files           []WorktreeDiffFile `json:"files"`
	NextFile        int                `json:"next_file,omitempty"`
	ApplyAllowed    bool               `json:"apply_allowed"`
	ApplyReason     string             `json:"apply_reason,omitempty"`
	Applied         bool               `json:"applied"`
	ReconcileNeeded bool               `json:"reconcile_needed,omitempty"`
	CurrentBlocked  string             `json:"current_blocked,omitempty"`
	SuggestedBranch string             `json:"suggested_branch,omitempty"`
	CommitMessage   string             `json:"commit_message,omitempty"`
	CommitAuthor    WorktreeAuthor     `json:"commit_author,omitzero"`
}

type WorktreeDiscardTarget struct {
	Identity  string `json:"identity"`
	SHA256    string `json:"sha256"`
	RootKey   string `json:"root_key,omitempty"`
	SourceKey string `json:"source_key,omitempty"`
	AdminPath string `json:"admin_path,omitempty"`
	AdminKey  string `json:"admin_key,omitempty"`
}

type WorktreeDiscardPreview struct {
	Revision     string   `json:"revision"`
	TaskTitle    string   `json:"task_title"`
	Confirmation string   `json:"confirmation"`
	FileCount    int      `json:"file_count"`
	Paths        []string `json:"paths"`
	Pending      bool     `json:"pending,omitempty"`
}

type WorktreeDiscardInput struct {
	Revision     string `json:"revision"`
	Confirmation string `json:"confirmation"`
}

type WorktreeDiscardRecord struct {
	WorktreeDiscardPreview
	Target WorktreeDiscardTarget `json:"target"`
	NodeID string                `json:"node_id"`
	Ready  bool                  `json:"ready,omitempty"`
}

type WorktreeReviewQuery struct {
	Start    int
	Revision string
}

type WorktreeDiffFile struct {
	Key     string `json:"key"`
	Type    string `json:"type"`
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
}

type WorktreeDiffPage struct {
	Patch      string `json:"patch"`
	Partial    bool   `json:"partial,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type WorktreeMergeState string

const (
	WorktreeMergeReady     WorktreeMergeState = "ready"
	WorktreeMergeConflict  WorktreeMergeState = "conflict"
	WorktreeMergeDirty     WorktreeMergeState = "dirty"
	WorktreeMergeUnchanged WorktreeMergeState = "unchanged"
)

type WorktreeMergePath struct {
	Key  string `json:"key"`
	Path string `json:"path"`
	Type string `json:"type"`
}

type WorktreeMergePlan struct {
	Version      string              `json:"version"`
	Branch       string              `json:"branch"`
	BaseCommit   string              `json:"base_commit"`
	TargetCommit string              `json:"target_commit"`
	State        WorktreeMergeState  `json:"state"`
	Paths        []WorktreeMergePath `json:"paths"`
	Message      string              `json:"message,omitempty"`
}

type WorktreeMergeBinding struct {
	Repository string `json:"repository"`
	Version    string `json:"version"`
	Parent     string `json:"parent"`
	Tree       string `json:"tree"`
}

type WorktreeApplyMode string

const (
	WorktreeApplyCurrent   WorktreeApplyMode = "current"
	WorktreeApplyNewBranch WorktreeApplyMode = "new_branch"
	WorktreeApplyThreeWay  WorktreeApplyMode = "three_way"
)

type WorktreeAuthor struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type WorktreeCommitInfo struct {
	Message   string         `json:"message"`
	Author    WorktreeAuthor `json:"author"`
	Committer WorktreeAuthor `json:"committer"`
	Date      time.Time      `json:"date"`
}

type WorktreeApplyInput struct {
	Revision     string            `json:"revision"`
	Mode         WorktreeApplyMode `json:"mode,omitempty"`
	NewBranch    string            `json:"new_branch,omitempty"`
	MergeVersion string            `json:"merge_version,omitempty"`
	Message      string            `json:"message,omitempty"`
	Author       WorktreeAuthor    `json:"author,omitzero"`
}

type WorktreeApplyResult struct {
	Branch  string `json:"branch"`
	Applied bool   `json:"applied"`
}

type WorktreeApplication struct {
	Merge              *WorktreeMergeBinding    `json:"merge,omitempty"`
	Mode               WorktreeApplyMode        `json:"mode,omitempty"`
	CommitInfo         *WorktreeCommitInfo      `json:"commit_info,omitempty"`
	BranchWriteStarted bool                     `json:"branch_write_started,omitempty"`
	Branch             string                   `json:"branch"`
	BaseCommit         string                   `json:"base_commit"`
	Tree               string                   `json:"tree"`
	Commit             string                   `json:"commit,omitempty"`
	Revision           string                   `json:"revision"`
	ResourceKey        string                   `json:"resource_key"`
	State              WorktreeApplicationState `json:"state"`
}

func (a WorktreeApplication) ApplyBase() string {
	if a.Merge != nil {
		return a.Merge.Parent
	}
	return a.BaseCommit
}

func (a WorktreeApplication) ApplyTree() string {
	if a.Merge != nil {
		return a.Merge.Tree
	}
	return a.Tree
}

type WorktreeApplicationState string

const (
	WorktreeApplicationConfirmed WorktreeApplicationState = "confirmed"
	WorktreeApplicationApplied   WorktreeApplicationState = "applied"
	WorktreeApplicationUnapplied WorktreeApplicationState = "unapplied"
)

type WorktreeSeal struct {
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"`
	Tree       string `json:"tree"`
	Revision   string `json:"revision"`
}

type Attempt struct {
	ID                ID         `json:"id"`
	ProjectID         ID         `json:"project_id"`
	ChannelID         ID         `json:"channel_id"`
	TaskID            ID         `json:"task_id"`
	TaskRevision      int64      `json:"task_revision"`
	AssignmentID      ID         `json:"assignment_id,omitempty"`
	ActorID           ID         `json:"actor_id"`
	TurnID            ID         `json:"turn_id,omitempty"`
	State             RunState   `json:"state"`
	Worktree          *Worktree  `json:"worktree,omitempty"`
	CancelRequestedAt *time.Time `json:"cancel_requested_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type ProcessIdentity struct {
	PID       int    `json:"pid"`
	PGID      int    `json:"pgid"`
	StartedAt string `json:"started_at"`
	BootID    string `json:"boot_id"`
}

type ProcessState string

const (
	ProcessAbsent   ProcessState = "absent"
	ProcessMatching ProcessState = "matching"
	ProcessMismatch ProcessState = "mismatch"
)

type Usage struct {
	InputTokens     int64 `json:"input_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
}

type ExecutionReceipt struct {
	UsageCalls                  []UsageCall                  `json:"usage_calls,omitempty"`
	Tools                       []LiveToolActivity           `json:"tools,omitempty"`
	ToolsCropped                bool                         `json:"tools_cropped,omitempty"`
	Phases                      []ObservedPhase              `json:"phases,omitempty"`
	PhasesCropped               bool                         `json:"phases_cropped,omitempty"`
	State                       RunState                     `json:"state"`
	Process                     ProcessIdentity              `json:"process"`
	NativeSessionID             string                       `json:"native_session_id,omitempty"`
	Text                        string                       `json:"text,omitempty"`
	Reason                      string                       `json:"reason,omitempty"`
	Usage                       *Usage                       `json:"usage,omitempty"`
	FirstCallUsage              *Usage                       `json:"first_call_usage,omitempty"`
	ContextWindow               *ContextWindowObservation    `json:"context_window,omitempty"`
	Accounting                  *InferenceAccounting         `json:"accounting,omitempty"`
	AcceptedAt                  *time.Time                   `json:"accepted_at,omitempty"`
	FinishedAt                  *time.Time                   `json:"finished_at,omitempty"`
	Provider                    *ProviderRunEvidence         `json:"provider,omitempty"`
	NativeWorker                *NativeWorkerReceipt         `json:"native_worker,omitempty"`
	DarwinVerification          *DarwinVerificationReceipt   `json:"darwin_verification,omitempty"`
	WorktreeVolumeLease         *WorktreeVolumeLease         `json:"worktree_volume_lease,omitempty"`
	WorktreeVolumeLaunchStopped *WorktreeVolumeLaunchStopped `json:"worktree_volume_launch_stopped,omitempty"`
}

type Turn struct {
	ID ID `json:"id"`
	Scope
	TaskID            ID                `json:"task_id,omitempty"`
	ContextThrough    int64             `json:"context_through"`
	SessionID         ID                `json:"session_id"`
	MemberID          ID                `json:"member_id"`
	DeliveryID        ID                `json:"delivery_id"`
	WakeupID          ID                `json:"wakeup_id"`
	ClaimToken        string            `json:"-"`
	State             RunState          `json:"state"`
	Process           ProcessIdentity   `json:"process"`
	Receipt           *ExecutionReceipt `json:"receipt,omitempty"`
	Reason            string            `json:"reason,omitempty"`
	ReplyMessageID    ID                `json:"reply_message_id,omitempty"`
	AcceptedAt        *time.Time        `json:"accepted_at,omitempty"`
	CancelRequestedAt *time.Time        `json:"cancel_requested_at,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

type TrustLevel string

const (
	TrustedLocal    TrustLevel = "trusted_local"
	ProviderSandbox TrustLevel = "provider_sandbox"
	OSKernelSandbox TrustLevel = "os_kernel_sandbox"
)

func (trust TrustLevel) Sandboxed() bool {
	return trust == ProviderSandbox || trust == OSKernelSandbox
}

type RunRequest struct {
	ProviderID         string
	Model              string
	ThinkingLevel      string
	SessionID          ID
	NativeSessionID    string
	ContextGeneration  string
	SingleUse          bool
	PromptCacheKey     string
	SystemPrompt       string
	Prompt             string
	CWD                string
	MCPURL             string
	MCPToken           string
	ClaimToken         string
	Trust              TrustLevel
	NetworkMode        NetworkMode
	OrdinaryKernel     bool
	NativeScope        *NativeExecutionScope
	DarwinVerification *NativeVerificationTarget
	WorktreeVolume     *WorktreeVolumeExecution
	BindCompaction     func(ProviderEvent) error
}

type ProviderEvent struct {
	NativeWorker        *NativeWorkerLease
	DarwinVerification  *DarwinVerificationLease
	WorktreeVolumeLease *WorktreeVolumeLease
	VerificationCommand *NativeVerificationCommand
	Activity            *ProviderActivity
	Process             *ProcessIdentity
	AcceptedAt          *time.Time
	NativeSessionID     string
	Selection           ProviderSelection
}

type CompactionReceipt struct {
	State           CompactionState
	Process         ProcessIdentity
	NativeSessionID string
	Reason          string
	Provider        *ProviderRunEvidence
	Accounting      *InferenceAccounting
}

type InstallState string
type AccountState string
type ConnectivityState string
type ModelOutcome string

const (
	InstallUnchecked        InstallState      = "unchecked"
	InstallMissing          InstallState      = "missing"
	InstallPresent          InstallState      = "installed"
	InstallIncompatible     InstallState      = "incompatible"
	AccountUnknown          AccountState      = "unknown"
	AccountLoggedIn         AccountState      = "logged_in"
	AccountLoggedOut        AccountState      = "logged_out"
	AccountNotRequired      AccountState      = "not_required"
	ConnectivityUnchecked   ConnectivityState = "unchecked"
	ConnectivityAvailable   ConnectivityState = "available"
	ConnectivityUnavailable ConnectivityState = "unavailable"
	ConnectivityLimited     ConnectivityState = "limited"
	ModelResponse           ModelOutcome      = "model_response"
	ModelNetworkFailure     ModelOutcome      = "model_network_failure"
	ModelRateLimited        ModelOutcome      = "model_rate_limited"
)

type AdapterCapabilities struct {
	Resume         bool `json:"resume"`
	AppendInput    bool `json:"append_input"`
	MCP            bool `json:"mcp"`
	Compact        bool `json:"compact"`
	Usage          bool `json:"usage"`
	ContextWindow  bool `json:"context_window,omitempty"`
	Sandbox        bool `json:"sandbox"`
	PromptCacheKey bool `json:"prompt_cache_key"`
}

type ProviderSelection struct {
	ID                 string `json:"id"`
	Path               string `json:"path"`
	Version            string `json:"version"`
	Transport          string `json:"transport"`
	ExecutableIdentity string `json:"executable_identity,omitempty"`
}

func (s ProviderSelection) Bound() bool {
	return s.ID != "" && filepath.IsAbs(s.Path) && s.Version != "" && s.Transport != "" && s.ExecutableIdentity != ""
}

type ProviderRunEvidence struct {
	Selection             ProviderSelection `json:"selection"`
	PiModel               PiModel           `json:"pi_model,omitzero"`
	PiConfigRevision      string            `json:"pi_config_revision,omitempty"`
	PiAccountProvider     string            `json:"pi_account_provider,omitempty"`
	Outcome               ModelOutcome      `json:"outcome,omitempty"`
	Trust                 TrustLevel        `json:"trust,omitempty"`
	ObservedAt            time.Time         `json:"observed_at"`
	PromptCacheKeyApplied *bool             `json:"prompt_cache_key_applied,omitempty"`
}

type ProviderConnectivityEvidence struct {
	Outcome    ModelOutcome `json:"outcome"`
	ObservedAt time.Time    `json:"observed_at"`
}

type NativeExecutionReadiness struct {
	Ready   bool   `json:"ready"`
	Pending bool   `json:"pending,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type NativeCapabilityPreparer interface {
	PrepareNativeCapability(context.Context, ProviderSelection) (*NativeExecutionReadiness, error)
}

type PiRouteObservation struct {
	ObservedAt time.Time `json:"observed_at"`
	Reason     string    `json:"reason,omitempty"`
}

type ProviderStatus struct {
	PiRoute              *PiRouteObservation           `json:"pi_route,omitempty"`
	ID                   string                        `json:"id"`
	Name                 string                        `json:"name"`
	Path                 string                        `json:"path,omitempty"`
	Version              string                        `json:"version,omitempty"`
	Transport            string                        `json:"transport,omitempty"`
	ExecutableIdentity   string                        `json:"executable_identity,omitempty"`
	PiModel              PiModel                       `json:"pi_model,omitzero"`
	PiDefaultModel       PiModel                       `json:"pi_default_model,omitzero"`
	PiModels             []PiModelCandidate            `json:"pi_models,omitempty"`
	PiConfigRevision     string                        `json:"pi_config_revision,omitempty"`
	PiLastRun            *ProviderRunEvidence          `json:"pi_last_run,omitempty"`
	PiResolvedModel      PiModel                       `json:"pi_resolved_model,omitzero"`
	PiAccountProvider    string                        `json:"pi_account_provider,omitempty"`
	Install              InstallState                  `json:"install"`
	Account              AccountState                  `json:"account"`
	Connectivity         ConnectivityState             `json:"connectivity"`
	Capabilities         AdapterCapabilities           `json:"capabilities"`
	NativeExecution      *NativeExecutionReadiness     `json:"native_execution,omitempty"`
	MCPToolRoute         bool                          `json:"verifier_tools"`
	PTYAgent             bool                          `json:"pty_agent,omitempty"`
	Evidence             string                        `json:"evidence,omitempty"`
	CheckedAt            time.Time                     `json:"checked_at"`
	Trust                TrustLevel                    `json:"trust"`
	ConnectivityEvidence *ProviderConnectivityEvidence `json:"connectivity_evidence,omitempty"`
	CapabilityObservedAt *time.Time                    `json:"capability_observed_at,omitempty"`
	TrustObservedAt      *time.Time                    `json:"trust_observed_at,omitempty"`

	DiscoveredExecutableIdentity string `json:"-"`
}

func (s ProviderStatus) Selection() ProviderSelection {
	return ProviderSelection{ID: s.ID, Path: s.Path, Version: s.Version, Transport: s.Transport, ExecutableIdentity: s.ExecutableIdentity}
}

type PiModelCandidate struct {
	PiModel
	LocalHTTP bool `json:"local_http,omitempty"`
}

type PiModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func (m PiModel) MatchesReference(ref string, candidates []PiModelCandidate) bool {
	if ref == m.Provider+"/"+m.Model {
		return true
	}
	if ref != m.Model {
		return false
	}
	for _, candidate := range candidates {
		if ref == candidate.Provider+"/"+candidate.Model {
			return false
		}
	}
	return true
}

func (m PiModel) Valid() bool {
	if strings.Contains(m.Provider, "/") {
		return false
	}
	for _, value := range []string{m.Provider, m.Model} {
		if value == "" || value == "unknown" || len(value) > 256 || strings.HasPrefix(value, "-") ||
			strings.TrimSpace(value) != value || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

type ProviderBinary struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}

type ProviderChoice struct {
	ProviderBinary
	ContentSHA256 string `json:"-"`
}

type ProviderCandidate struct {
	ProviderBinary
	Install InstallState `json:"install"`
}

type ProviderInstallations struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	DiscoveryOnly  bool                `json:"discovery_only,omitempty"`
	ConfiguredPath string              `json:"configured_path,omitempty"`
	Choice         *ProviderBinary     `json:"choice,omitempty"`
	Candidates     []ProviderCandidate `json:"candidates"`
}

type ReconcileMode string

const (
	ReconcileNoWriteOps     ReconcileMode = "one_click_no_write_ops"
	ReconcileConfirmedWrite ReconcileMode = "secondary_write_hash_confirmed"
)

type ReconcileInput struct {
	Process        ProcessIdentity `json:"process"`
	Mode           ReconcileMode   `json:"mode"`
	Confirmations  []ReconcileHash `json:"confirmations,omitempty"`
	NativeRevision string          `json:"native_revision,omitempty"`
}

type ReconcileHash struct {
	OperationID     ID     `json:"operation_id"`
	ObservedHash    string `json:"observed_hash"`
	ObservedExists  bool   `json:"observed_exists"`
	PreimageHash    string `json:"preimage_hash"`
	PreimageExists  bool   `json:"preimage_exists"`
	EffectsRevision string `json:"effects_revision,omitempty"`
}

type ReconcileDetail struct {
	OperationID        ID                         `json:"operation_id"`
	Path               string                     `json:"path"`
	PreimageHash       string                     `json:"preimage_hash"`
	PreimageExists     bool                       `json:"preimage_exists"`
	ObservedHash       string                     `json:"observed_hash"`
	ObservedExists     bool                       `json:"observed_exists"`
	PreimageUnverified bool                       `json:"preimage_unverified,omitempty"`
	Effects            []WorkspaceOperationEffect `json:"effects,omitempty"`
	EffectsRevision    string                     `json:"effects_revision,omitempty"`
	EffectsIncomplete  bool                       `json:"effects_incomplete,omitempty"`
}

type NativeReconcileReview struct {
	Revision string   `json:"revision"`
	Count    int      `json:"count"`
	Paths    []string `json:"paths"`
}

type ReconcileResult struct {
	Attempt Attempt       `json:"attempt"`
	Mode    ReconcileMode `json:"mode"`
	AuditID ID            `json:"audit_id"`
}

type UnknownAttempt struct {
	Attempt
	TriggerMessageID ID              `json:"trigger_message_id,omitempty"`
	Process          ProcessIdentity `json:"process"`
}

type OperationOutcome string

const (
	OperationPending   OperationOutcome = "pending"
	OperationUnchanged OperationOutcome = "unchanged"
	OperationDone      OperationOutcome = "done"
	OperationUnknown   OperationOutcome = "unknown"
	OperationSyncError OperationOutcome = "applied_sync_error"
)

type WorkspaceOperation struct {
	ID             ID                         `json:"id"`
	Sequence       int64                      `json:"sequence"`
	ProjectID      ID                         `json:"project_id"`
	ChannelID      ID                         `json:"channel_id"`
	TaskID         ID                         `json:"task_id"`
	TaskRevision   int64                      `json:"task_revision"`
	AssignmentID   ID                         `json:"assignment_id"`
	AttemptID      ID                         `json:"attempt_id"`
	TurnID         ID                         `json:"turn_id"`
	MemberID       ID                         `json:"member_id"`
	ResourceKey    string                     `json:"resource_key"`
	IdempotencyKey string                     `json:"-"`
	Path           string                     `json:"path"`
	Kind           string                     `json:"kind"`
	ExpectedHash   string                     `json:"expected_hash,omitempty"`
	AfterHash      string                     `json:"after_hash"`
	AfterSize      int64                      `json:"after_size"`
	PreimageExists bool                       `json:"preimage_exists"`
	PreimageHash   string                     `json:"preimage_hash,omitempty"`
	PreimageSize   int64                      `json:"preimage_size"`
	Outcome        OperationOutcome           `json:"outcome"`
	ObservedHash   string                     `json:"observed_hash,omitempty"`
	ObservedSize   int64                      `json:"observed_size"`
	ErrorCode      string                     `json:"error_code,omitempty"`
	CreatedAt      time.Time                  `json:"created_at"`
	FinishedAt     *time.Time                 `json:"finished_at,omitempty"`
	Effects        []WorkspaceOperationEffect `json:"effects,omitempty"`
	FileMovePlan   json.RawMessage            `json:"-"`
}

type WorkspacePathState struct {
	Kind    string   `json:"kind"`
	SHA256  string   `json:"sha256,omitempty"`
	Size    int64    `json:"size,omitempty"`
	Device  uint64   `json:"device,omitempty"`
	Inode   uint64   `json:"inode,omitempty"`
	Mode    uint32   `json:"mode,omitempty"`
	Entries []string `json:"entries,omitempty"`
}

type WorkspaceOperationEffect struct {
	Path     string              `json:"path"`
	Before   WorkspacePathState  `json:"before"`
	After    WorkspacePathState  `json:"after"`
	Observed *WorkspacePathState `json:"observed,omitempty"`
}

type WorkspaceRead struct {
	ID          ID        `json:"id"`
	Path        string    `json:"path"`
	ResourceKey string    `json:"resource_key"`
	GrantID     ID        `json:"grant_id"`
	SHA256      string    `json:"sha256"`
	Size        int64     `json:"size"`
	Offset      int64     `json:"offset,omitempty"`
	FileSize    int64     `json:"file_size,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

const VerificationRecordedEvent = "verification_recorded"

type VerdictPosition string

const (
	BeforeVerdict VerdictPosition = "before"
	AfterVerdict  VerdictPosition = "after"
)

type ArtifactRead struct {
	ArtifactRef
	ID              ID              `json:"id"`
	CreatedAt       time.Time       `json:"created_at"`
	SupportsVerdict bool            `json:"supports_verdict,omitempty"`
	VerdictPosition VerdictPosition `json:"verdict_position,omitempty"`
}

type RunActivity struct {
	Messages      []Message       `json:"messages,omitempty"`
	ArtifactReads []ArtifactRead  `json:"artifact_reads,omitempty"`
	Reads         []WorkspaceRead `json:"reads,omitempty"`
	Verification  *Verification   `json:"verification,omitempty"`
	NextCursor    string          `json:"activity_next_cursor,omitempty"`
}

type RunReconciliation struct {
	AuditID   ID              `json:"audit_id"`
	Mode      ReconcileMode   `json:"mode"`
	Process   ProcessIdentity `json:"process"`
	CreatedAt time.Time       `json:"created_at"`
}

type RunSubmission struct {
	SubmissionID  ID                    `json:"submission_id"`
	Verifications []VerificationOutcome `json:"verifications,omitempty"`
	Review        ReviewOutcome         `json:"review,omitempty"`
}

type AgentRun struct {
	Turn
	RunActivity
	MemberName          string               `json:"member_name,omitempty"`
	Attempt             *Attempt             `json:"attempt,omitempty"`
	ActiveTools         []LiveToolActivity   `json:"active_tools,omitempty"`
	ActiveToolsCropped  bool                 `json:"active_tools_cropped,omitempty"`
	ActivePhases        []ObservedPhase      `json:"active_phases,omitempty"`
	ActivePhasesCropped bool                 `json:"active_phases_cropped,omitempty"`
	Submission          *RunSubmission       `json:"submission,omitempty"`
	Trigger             *Message             `json:"trigger,omitempty"`
	Reply               *Message             `json:"reply,omitempty"`
	PublicExplanation   string               `json:"public_explanation,omitempty"`
	PublicExplanationAt *time.Time           `json:"public_explanation_at,omitempty"`
	Skills              []SkillSnapshot      `json:"skills"`
	Operations          []WorkspaceOperation `json:"operations"`
	Trust               TrustLevel           `json:"trust"`
	Reconciliation      *RunReconciliation   `json:"reconciliation,omitempty"`
	WorkspaceAccess     string               `json:"workspace_access,omitempty"`
}
