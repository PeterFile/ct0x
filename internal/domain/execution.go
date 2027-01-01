package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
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

type RunInterruption string

const (
	RunIdleTimeout        RunInterruption = "idle_timeout"
	RunRepeatedActivity   RunInterruption = "repeated_activity"
	RunToolTimeout        RunInterruption = "tool_timeout"
	RunReceiptTimeout     RunInterruption = "receipt_timeout"
	RunDriverDisconnected RunInterruption = "driver_disconnected"
)

func (i RunInterruption) Message() string {
	switch i {
	case RunIdleTimeout:
		return "执行长时间没有有效进展，已停止等待"
	case RunRepeatedActivity:
		return "执行重复相同活动且没有新进展，已停止等待"
	case RunToolTimeout:
		return "工具长时间没有新进展，已停止等待"
	case RunReceiptTimeout:
		return "长时间未收到外部执行回执，已停止等待"
	case RunDriverDisconnected:
		return "驱动连接已断开，执行结果未确认"
	}
	return ""
}

type CompactionState string

const (
	CompactionIdle      CompactionState = "idle"
	CompactionRequested CompactionState = "requested"
	CompactionCompleted CompactionState = "completed"
	CompactionFailed    CompactionState = "failed"
	CompactionReplaced  CompactionState = "replaced"
)

type Session struct {
	Route ExecutionRoute `json:"-"`
	ID    ID             `json:"id"`
	Scope
	TaskID                    ID              `json:"task_id,omitempty"`
	Generation                int64           `json:"generation"`
	MemberID                  ID              `json:"member_id"`
	ProviderID                string          `json:"provider_id"`
	NativeSessionID           string          `json:"native_session_id,omitempty"`
	ResumedFromID             ID              `json:"resumed_from_session_id,omitempty"`
	DeliveredThroughSequence  int64           `json:"delivered_through_sequence"`
	ContextRevision           string          `json:"context_revision"`
	BotRosterJSON             string          `json:"-"`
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

type AttemptInput struct {
	SwitchID        ID `json:"switch_id,omitempty"`
	ActiveAttemptID ID `json:"active_attempt_id,omitempty"`
}

type WorktreeReview struct {
	SyncPreview     bool               `json:"sync_preview"`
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
	SyncAllowed  bool                `json:"sync_allowed"`
	SyncReason   string              `json:"sync_reason,omitempty"`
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

type RepositoryWorktree struct {
	ID           ID        `json:"id"`
	RepositoryID ID        `json:"repository_id"`
	Name         string    `json:"name"`
	Worktree     *Worktree `json:"worktree"`
}

type Attempt struct {
	WorktreeSyncs       []WorktreeSync       `json:"worktree_syncs,omitempty"`
	RepositoryWorktrees []RepositoryWorktree `json:"repository_worktrees,omitempty"`
	ID                  ID                   `json:"id"`
	ProjectID           ID                   `json:"project_id"`
	ChannelID           ID                   `json:"channel_id"`
	TaskID              ID                   `json:"task_id"`
	TaskRevision        int64                `json:"task_revision"`
	AssignmentID        ID                   `json:"assignment_id,omitempty"`
	ActorID             ID                   `json:"actor_id"`
	TurnID              ID                   `json:"turn_id,omitempty"`
	State               RunState             `json:"state"`
	Worktree            *Worktree            `json:"worktree,omitempty"`
	CancelRequestedAt   *time.Time           `json:"cancel_requested_at,omitempty"`
	CreatedAt           time.Time            `json:"created_at"`
	UpdatedAt           time.Time            `json:"updated_at"`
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

type WriteEvidence string

const (
	WriteInputNotSent  WriteEvidence = "input_not_sent"
	WriteNoneConfirmed WriteEvidence = "no_writes"
)

type ExecutionReceipt struct {
	WriteEvidence               WriteEvidence                `json:"write_evidence,omitempty"`
	Interruption                RunInterruption              `json:"interruption,omitempty"`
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
	WorktreeVolumeLease         *WorktreeVolumeLease         `json:"worktree_volume_lease,omitempty"`
	WorktreeVolumeLaunchStopped *WorktreeVolumeLaunchStopped `json:"worktree_volume_launch_stopped,omitempty"`
	BoundaryEnforcement         BoundaryEnforcement          `json:"boundary_enforcement,omitempty"`
	BoundaryReason              string                       `json:"boundary_reason,omitempty"`
}

type Turn struct {
	ProcessExitedAt  *time.Time `json:"process_exited_at,omitempty"`
	AcceptedNativeID string     `json:"-"`
	ID               ID         `json:"id"`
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

type BoundaryEnforcement string

const (
	BoundaryEnforced    BoundaryEnforcement = "os_sandbox"
	BoundaryUnavailable BoundaryEnforcement = "unavailable"
)

type RelayWorkspace struct {
	Input  string `json:"input,omitempty"`
	Output string `json:"output"`
}

type RunBoundary struct {
	DataDir         string          `json:"data_dir,omitempty"`
	HostRepoRoot    string          `json:"host_repo_root,omitempty"`
	ProjectWorkDir  string          `json:"project_work_dir,omitempty"`
	ReadOnlyRoots   []string        `json:"read_only_roots,omitempty"`
	WritableRoots   []string        `json:"writable_roots,omitempty"`
	ProtectedHomes  []string        `json:"protected_homes,omitempty"`
	WorktreeMarkers []string        `json:"worktree_markers,omitempty"`
	Relay           *RelayWorkspace `json:"relay,omitempty"`
}

func (b *RunBoundary) Fingerprint() string {
	if b == nil {
		return ""
	}
	normalized := RunBoundary{
		DataDir:         b.DataDir,
		HostRepoRoot:    b.HostRepoRoot,
		ProjectWorkDir:  b.ProjectWorkDir,
		ReadOnlyRoots:   slices.Clone(b.ReadOnlyRoots),
		WritableRoots:   slices.Clone(b.WritableRoots),
		ProtectedHomes:  slices.Clone(b.ProtectedHomes),
		WorktreeMarkers: slices.Clone(b.WorktreeMarkers),
		Relay:           b.Relay,
	}
	slices.Sort(normalized.ReadOnlyRoots)
	normalized.ReadOnlyRoots = slices.Compact(normalized.ReadOnlyRoots)
	slices.Sort(normalized.WritableRoots)
	normalized.WritableRoots = slices.Compact(normalized.WritableRoots)
	slices.Sort(normalized.ProtectedHomes)
	normalized.ProtectedHomes = slices.Compact(normalized.ProtectedHomes)
	encoded, _ := json.Marshal(normalized)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

type RunRequest struct {
	AccountHome       string `json:"-"`
	AccountID         ID
	AccountRevision   int64
	OpenQuestion      OpenQuestion
	ProviderID        string
	Model             string
	ThinkingLevel     string
	SessionID         ID
	NativeSessionID   string
	ContextGeneration string
	SingleUse         bool
	PromptCacheKey    string
	SystemPrompt      string
	Prompt            string
	CWD               string
	MCPURL            string
	MCPToken          string
	ClaimToken        string
	Trust             TrustLevel
	NetworkMode       NetworkMode
	OrdinaryKernel    bool
	NativeScope       *NativeExecutionScope
	WorktreeVolume    *WorktreeVolumeExecution
	TaskArtifacts     *TaskArtifactSpace
	Boundary          *RunBoundary
	BindCompaction    func(ProviderEvent) error
}

type ProviderEvent struct {
	NativeWorker        *NativeWorkerLease
	WorktreeVolumeLease *WorktreeVolumeLease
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

	ModelResponse                 ModelOutcome = "model_response"
	ModelNetworkFailure           ModelOutcome = "model_network_failure"
	ModelRateLimited              ModelOutcome = "model_rate_limited"
	ModelQuotaExhausted           ModelOutcome = "model_quota_exhausted"
	ModelCreditsExhausted         ModelOutcome = "model_credits_exhausted"
	ModelKeySpendLimited          ModelOutcome = "model_key_spend_limited"
	ModelProjectSpendLimited      ModelOutcome = "model_project_spend_limited"
	ModelOrganizationSpendLimited ModelOutcome = "model_organization_spend_limited"
	ModelGatewaySpendLimited      ModelOutcome = "model_gateway_spend_limited"
)

func (o ModelOutcome) Exhausted() bool {
	switch o {
	case ModelQuotaExhausted, ModelCreditsExhausted, ModelKeySpendLimited, ModelProjectSpendLimited, ModelOrganizationSpendLimited, ModelGatewaySpendLimited:
		return true
	}
	return false
}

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
	Selection             ProviderSelection  `json:"selection"`
	Connection            ConnectionEvidence `json:"connection,omitzero"`
	Outcome               ModelOutcome       `json:"outcome,omitempty"`
	ResetsAt              *time.Time         `json:"resets_at,omitempty"`
	Trust                 TrustLevel         `json:"trust,omitempty"`
	ObservedAt            time.Time          `json:"observed_at"`
	PromptCacheKeyApplied *bool              `json:"prompt_cache_key_applied,omitempty"`
}

type ProviderConnectivityEvidence struct {
	Outcome    ModelOutcome `json:"outcome"`
	ResetsAt   *time.Time   `json:"resets_at,omitempty"`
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

type ConnectionEvidence struct {
	ResolvedModel   ConnectionModel `json:"resolved_model,omitzero"`
	ConfigRevision  string          `json:"config_revision,omitempty"`
	AccountProvider string          `json:"account_provider,omitempty"`
}

type ProviderConnection struct {
	ConnectionEvidence
	SelectedModel ConnectionModel      `json:"selected_model,omitzero"`
	DefaultModel  ConnectionModel      `json:"default_model,omitzero"`
	Candidates    []ModelCandidate     `json:"candidates,omitempty"`
	LastRun       *ProviderRunEvidence `json:"last_run,omitempty"`
	Route         *RouteObservation    `json:"route,omitempty"`
}

type RouteObservation struct {
	ObservedAt time.Time `json:"observed_at"`
	Reason     string    `json:"reason,omitempty"`
}

type ProviderModel struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name,omitempty"`
	ThinkingLevels       []string `json:"thinking_levels,omitempty"`
	DefaultThinkingLevel string   `json:"default_thinking_level,omitempty"`
	IsDefault            bool     `json:"is_default,omitempty"`
	IsHidden             bool     `json:"is_hidden,omitempty"`
}

type ProviderStatus struct {
	DriverSpec
	Models               []ProviderModel               `json:"models,omitempty"`
	Connection           ProviderConnection            `json:"connection,omitzero"`
	Path                 string                        `json:"path,omitempty"`
	Version              string                        `json:"version,omitempty"`
	ExecutableIdentity   string                        `json:"executable_identity,omitempty"`
	Install              InstallState                  `json:"install"`
	Account              AccountState                  `json:"account"`
	Connectivity         ConnectivityState             `json:"connectivity"`
	ObservedCapabilities AdapterCapabilities           `json:"observed_capabilities"`
	NativeExecution      *NativeExecutionReadiness     `json:"native_execution,omitempty"`
	MCPToolRoute         bool                          `json:"mcp_tool_route"`
	PTYAgent             bool                          `json:"pty_agent,omitempty"`
	Evidence             string                        `json:"evidence,omitempty"`
	CheckedAt            time.Time                     `json:"checked_at"`
	Trust                TrustLevel                    `json:"trust"`
	BoundaryEnforcement  BoundaryEnforcement           `json:"boundary_enforcement,omitempty"`
	BoundaryReason       string                        `json:"boundary_reason,omitempty"`
	ConnectivityEvidence *ProviderConnectivityEvidence `json:"connectivity_evidence,omitempty"`
	CapabilityObservedAt *time.Time                    `json:"capability_observed_at,omitempty"`
	TrustObservedAt      *time.Time                    `json:"trust_observed_at,omitempty"`

	DiscoveredExecutableIdentity string `json:"-"`
}

func (s ProviderStatus) Selection() ProviderSelection {
	return ProviderSelection{ID: s.ID, Path: s.Path, Version: s.Version, Transport: s.Transport, ExecutableIdentity: s.ExecutableIdentity}
}

type ModelCandidate struct {
	ConnectionModel
	LocalHTTP bool `json:"local_http,omitempty"`
}

type ConnectionModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func (m ConnectionModel) MatchesReference(ref string, candidates []ModelCandidate) bool {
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

func (m ConnectionModel) Valid() bool {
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
	NativeRevision string          `json:"native_revision,omitempty"`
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

type RunActivity struct {
	Messages []Message `json:"messages,omitempty"`

	NextCursor string `json:"activity_next_cursor,omitempty"`
}

type RunReconciliation struct {
	AuditID   ID              `json:"audit_id"`
	Mode      ReconcileMode   `json:"mode"`
	Process   ProcessIdentity `json:"process"`
	CreatedAt time.Time       `json:"created_at"`
}

type AgentRun struct {
	Turn
	RunActivity
	ElapsedMS           *int64             `json:"elapsed_ms,omitempty"`
	MemberName          string             `json:"member_name,omitempty"`
	Attempt             *Attempt           `json:"attempt,omitempty"`
	ActiveTools         []LiveToolActivity `json:"active_tools,omitempty"`
	ActiveToolsCropped  bool               `json:"active_tools_cropped,omitempty"`
	ActivePhases        []ObservedPhase    `json:"active_phases,omitempty"`
	ActivePhasesCropped bool               `json:"active_phases_cropped,omitempty"`
	Trigger             *Message           `json:"trigger,omitempty"`
	Reply               *Message           `json:"reply,omitempty"`
	PublicExplanation   string             `json:"public_explanation,omitempty"`
	PublicExplanationAt *time.Time         `json:"public_explanation_at,omitempty"`
	Skills              []SkillSnapshot    `json:"skills"`
	Trust               TrustLevel         `json:"trust"`
	Reconciliation      *RunReconciliation `json:"reconciliation,omitempty"`
	WorkspaceAccess     string             `json:"workspace_access,omitempty"`
	HasChanges          bool               `json:"has_changes,omitempty"`
}
