export type ID = string;
export type Timestamp = string;

export interface Scope {
  project_id: ID;
  channel_id?: ID;
}

export interface SourceChannel {
  source_project_id?: ID;
  source_channel_id?: ID;
}

export interface Page<T> {
  items: T[];
  next_cursor: string;
}

export interface PageQuery {
  before?: string;
  limit?: number;
}

export type PolicyOperation = "text_work" | "read_only_investigation" | "workspace_write";
export type PolicyTier = "chat_only" | "read_only_collab" | "authorized_write";
export type GrantScope = "read_only" | "read_write";
export type MemberLifecycle = "permanent" | "temporary";
export type SourceKind = "local_user_chat" | "local_user_policy" | "member" | "platform" | "unknown";
export type RunState =
  | "starting" | "running" | "cancel_requested" | "unknown"
  | "not_started" | "succeeded" | "failed" | "aborted" | "truncated"
  | "failed_reconciled" | "aborted_after_crash";

export interface Workspace {
  id: ID;
  name: string;
}

export interface ProjectInput {
  name: string;
  description?: string;
  root_path?: string;
  default_policy_tier?: PolicyTier;
  create_default_channel?: boolean;
}

export interface Project extends ProjectInput {
  id: ID;
  workspace_id: ID;
  node_id: string;
  created_at: Timestamp;
  default_channel_id?: ID;
  archived_at?: Timestamp;
}

export interface ChannelInput {
  name: string;
  description?: string;
}

export interface Channel extends ChannelInput {
  default_chat_member_id?: ID;
  id: ID;
  project_id: ID;
  created_at: Timestamp;
  archived_at?: Timestamp;
}

export interface ScopeUpdate {
  name?: string;
  description?: string;
  archived?: boolean;
  default_chat_member_id?: ID;
}

export interface ScopeDeleteInput {
  confirm_name: string;
}

export interface ScopeDeleteReceipt {
  scope: Scope;
  audit_id: ID;
}

export interface ProfileInput {
  name: string;
  role: string;
  provider_id: string;
  model?: string;
  thinking_level?: string;
  skills?: string[];
  tools?: MemberToolName[];
  permission_requirements?: GrantScope[];
}

export interface AgentProfile extends ProfileInput {
  id: ID;
  workspace_id: ID;
  created_at: Timestamp;
  updated_at: Timestamp;
  archived_at?: Timestamp;
}

export interface MemberInput {
  use_runner_model?: boolean;
  name?: string;
  role?: string;
  profile_id?: ID;
  provider_id?: string;
  model?: string;
  thinking_level?: string;
  lifecycle?: MemberLifecycle;
  workspace?: string;
  skills?: string[];
  tools?: MemberToolName[];
  task_id?: ID;
}

export interface Member extends MemberInput, Scope {
  id: ID;
  channel_id: ID;
  status: "active" | "left";
  join_kind: "manual" | "preset" | "create";
  creator_id?: ID;
  owner_id?: ID;
  origin_message_id?: ID;
  created_at: Timestamp;
}

export type MemberWorkItem = {
  id: ID;
  title: string;
  created_at: Timestamp;
} & (
  | { kind: "turn"; section: "turns" | "history"; state: RunState; task_id?: ID }
  | { kind: "task"; section: "tasks" | "history"; state: TaskStatus; task_id: ID }
  | { kind: "delegation"; section: "tasks" | "history"; state: "active" | "reported" | "suppressed"; task_id: ID }
);

export interface PolicyInput {
  tier: PolicyTier;
  enabled: boolean;
  allow_preparation: boolean;
  allow_auto_text: boolean;
  allow_workspace_changes: boolean;
  allow_zero_member_preset: boolean;
  allow_zero_member_create: boolean;
  preferred_profile_id?: ID;
  default_provider_id?: string;
  default_model?: string;
  coordinator_member_id?: ID;
  allowed_worker_ids?: ID[];
  max_admissions: number;
  max_invite_hops: number;
  max_members: number;
  discussion_budget: number;
  investigation?: {
    keywords: string[];
    member_id: ID;
    read_grant_ids?: ID[];
  };
}

export interface Policy extends PolicyInput, Scope {
  id: ID;
  revision: number;
  created_at: Timestamp;
}

export interface GrantInput {
  member_id: ID;
  root: string;
  scope: GrantScope;
}

export interface WorkspaceGrant extends GrantInput, Scope {
  task_only?: boolean;
  id: ID;
  resolved_root: string;
  resource_key: string;
  node_id: string;
  status: "active" | "revoked";
  created_at: Timestamp;
  revoked_at?: Timestamp;
}

export interface ArtifactRef {
  artifact_id: ID;
  version_id: ID;
}

export interface ArtifactReadGrantInput extends ArtifactRef, SourceChannel {
  recipient_member_id: ID;
}

export interface ArtifactReadGrant extends ArtifactReadGrantInput {
  id: ID;
  project_id: ID;
  channel_id: ID;
  status: "active" | "revoked";
  created_at: Timestamp;
  revoked_at?: Timestamp;
}

export interface Attachment extends Scope {
  id: ID;
  name: string;
  media_type: string;
  size: number;
  author_id: ID;
  source_message_id?: ID;
  created_at: Timestamp;
}

export interface FileContent {
  content: string;
  encoding: "utf-8" | "base64";
}

export interface AttachmentContent extends FileContent {
  attachment: Attachment;
  offset?: number;
  next_offset?: number;
}

export interface MessageInput {
  attachment_ids?: ID[];
  content: string;
  reply_to_message_id?: ID;
  recipient_member_ids?: ID[];
  task_id?: ID;
  steer_turn_id?: ID;
}

export interface MessageRoute {
  status: "pending" | "resolved" | "clarification" | "unavailable";
  detail?: string;
  recipient_member_ids?: ID[];
  queue_state?: "queued" | "processing" | "awaiting_reconciliation" | "settled";
  steer_state?: MessageSteerState;
}

export type MessageSteerState = "pending" | "sending" | "accepted" | "rejected" | "unknown";

export interface RerouteMessageInput {
  recipient_member_ids?: ID[];
}

export interface ReplySteps {
  state: RunState;
  turn_id: ID;
  count: number;
  failed?: number;
  uncertain?: number;
  cropped?: boolean;
}

export interface Message extends Scope {
  reply_steps?: ReplySteps;
  id: ID;
  sequence: number;
  sender_id: ID;
  source_kind: SourceKind;
  content: string;
  reply_to_message_id?: ID;
  quote_excerpt?: string;
  quoted_source_kind?: SourceKind;
  task_id?: ID;
  recipient_member_ids?: ID[];
  route?: MessageRoute;
  created_at: Timestamp;
}

export interface Delivery extends Scope {
  id: ID;
  message_id: ID;
  recipient_member_id: ID;
  state: "queued" | "accepted" | "failed";
  error?: string;
  created_at: Timestamp;
  acked_at?: Timestamp;
}

export interface InboxChannel extends Scope {
  channel_id: ID;
  project_name: string;
  channel_name: string;
  through_message_id: ID;
  unread: number;
  mentions: number;
}

export interface InboxMessage extends Message {
  sender_name: string;
}

export interface MessageResult {
  message: Message;
  deliveries: Delivery[];
  decision?: Decision;
  task?: Task;
}

export interface HistoryQuery extends PageQuery {
  q?: string;
  message_id?: ID;
  after_sequence?: number;
}

export type TaskStatus = "open" | "handover_pending" | "submitted" | "accepted" | "cancelled";
export type TaskKind = "general" | "coding";

interface DependencyPin extends ArtifactRef {
  submission_id: ID;
  task_revision: number;
}

export interface DependencyInput extends SourceChannel {
  dependency_task_id: ID;
  ready_when: "submitted" | "accepted";
  pin?: DependencyPin;
}

export interface Dependency extends DependencyInput {
  task_id: ID;
  rebound_from_version_id?: ID;
  rebound_at?: Timestamp;
  created_at: Timestamp;
}

export interface TaskInput {
  title: string;
  description?: string;
  acceptance?: string;
  assignee_member_id?: ID;
  kind?: TaskKind;
  workspace_write?: boolean;
  dependencies?: DependencyInput[];
}

export interface Task extends TaskInput {
  id: ID;
  project_id: ID;
  channel_id: ID;
  status: TaskStatus;
  revision: number;
  active_attempt_id?: ID;
  current_submission_id?: ID;
  cancelled_at?: Timestamp;
  cancel_reason?: string;
  created_at: Timestamp;
}

export interface Mandate extends Scope {
  id: ID;
  task_id: ID;
  task_revision: number;
  authority_generation: number;
  authority_kind: "local_user_explicit" | "project_policy_preauth" | "review_repair";
  policy_revision: number;
  origin_message_id?: ID;
  objective: string;
  description?: string;
  acceptance?: string;
  assignee_member_id?: ID;
  grant_ids?: ID[];
  status: "active" | "revoked" | "superseded";
  revoked_at?: Timestamp;
  revoke_reason?: string;
  created_at: Timestamp;
}

export interface Assignment {
  id: ID;
  project_id: ID;
  channel_id: ID;
  task_id: ID;
  mandate_id: ID;
  member_id: ID;
  status: "active" | "completed" | "cancelled";
  created_at: Timestamp;
  ended_at?: Timestamp;
}

export interface TaskLineage extends Scope {
  id: ID;
  kind: string;
  child_task_id: ID;
  parent_task_id: ID;
  parent_task_revision: number;
  parent_submission_id: ID;
  parent_review_id: ID;
  parent_mandate_id: ID;
  child_mandate_id: ID;
  policy_revision: number;
  artifact_versions: ArtifactRef[];
  created_at: Timestamp;
}

export interface ConstraintImpact {
  id: ID;
  input_id: ID;
  task_id: ID;
  task_revision: number;
  source_task_id: ID;
  kind: string;
  ref_id: ID;
  notice_message_id?: ID;
  affected_submission_id?: ID;
  created_at: Timestamp;
}

export interface TaskDetails extends Task {
  mandate?: Mandate;
  assignment?: Assignment;
  pins: Dependency[];
  lineage: TaskLineage[];
  impacts: ConstraintImpact[];
}

export interface WorkInput {
  content: string;
  constraint?: string;
  constraint_mode?: "append" | "replace";
  directory_limit?: "unchanged" | "read_only" | "no_access";
}

export interface TaskWorkInput extends WorkInput {
  id: ID;
  project_id: ID;
  channel_id?: ID;
  task_id: ID;
  task_revision: number;
  assignment_id: ID;
  mandate_id: ID;
  worker_member_id: ID;
  source_message_id?: ID;
  before_revision?: number;
  before_constraint?: string;
  after_revision?: number;
  status: string;
  created_at: Timestamp;
}

export interface SubmissionInput {
  attempt_id: ID;
  summary: string;
  artifacts?: ArtifactRef[];
}

export interface Submission extends SubmissionInput {
  id: ID;
  task_id: ID;
  task_revision: number;
  submitted_by: ID;
  created_at: Timestamp;
}

export interface ReviewInput {
  submission_id: ID;
  outcome: "accepted" | "rejected";
  reason?: string;
  repair?: boolean;
}

export interface Review extends ReviewInput {
  id: ID;
  task_id: ID;
  task_revision: number;
  reviewed_by: ID;
  repair_task_id?: ID;
  created_at: Timestamp;
}

export interface PublishInput {
  artifact_id?: ID;
  name: string;
  content: string;
  expected_version_id?: ID;
  task_id?: ID;
}

export interface Artifact {
  id: ID;
  project_id: ID;
  channel_id: ID;
  name: string;
  current_version_id: ID;
  versions?: ArtifactVersion[];
  created_at: Timestamp;
}

export interface ArtifactVersion {
  id: ID;
  artifact_id: ID;
  task_id?: ID;
  source_operation_id?: ID;
  author_id: ID;
  blob_hash: string;
  size: number;
  expected_version_id?: ID;
  observed_version_id?: ID;
  applied: boolean;
  created_at: Timestamp;
}

export interface ArtifactContent extends FileContent {
  version: ArtifactVersion;
}

export interface ArtifactDiff {
  base_version_id: ID;
  version_id: ID;
  diff: string;
}

export type DecisionKind = "decision" | "authorization" | "unblock" | "clarification" | "handover";

export interface DecisionOption {
  label: string;
  effect?: string;
  member_id?: ID;
}

export interface QuestionOption {
  id: ID;
  label: string;
  impact?: string;
  recommended_reason?: string;
}

export interface QuestionItem {
  id: ID;
  text: string;
  kind: "yes_no" | "single" | "multiple";
  options: QuestionOption[];
}

export interface DecisionQuestion {
  items?: QuestionItem[];
  text: string;
  facts?: string;
  options?: DecisionOption[];
  recommended?: number;
  action?: "native_reply" | "continue_work" | "authorize_work" | "rebind_dependency" | "review_submission" | "handover_task" | "confirm_experience";
  policy_revision?: number;
  policy_operation?: PolicyOperation;
  requested_task?: TaskInput;
  submission_id?: ID;
  dependency_task_id?: ID;
  pin?: DependencyPin;
  experience?: { candidate: ExperienceInput };
}

export interface Decision extends Scope {
  author_name?: string;
  worktree?: { attempt_id: ID; revision: string };
  id: ID;
  project_name?: string;
  channel_name?: string;
  task_id?: ID;
  task_revision?: number;
  assignment_id?: ID;
  mandate_id?: ID;
  authority_generation?: number;
  owner_member_id?: ID;
  kind: DecisionKind;
  relay: "task_owner" | "origin_channel";
  status: "open" | "answered" | "withdrawn";
  source_message_id: ID;
  author_member_id: ID;
  author_turn_id?: ID;
  version: number;
  question: DecisionQuestion;
  unavailable_option_indices?: number[];
  answer_id?: ID;
  answer_progress?: "saved" | "received" | "resumed";
  answer_text?: string;
  answer_option_index?: number;
  answer_review?: Omit<ReviewInput, "submission_id">;
  answer_message_id?: ID;
  created_at: Timestamp;
  expires_at?: Timestamp;
  answered_at?: Timestamp;
  withdrawn_at?: Timestamp;
}

export interface SubmissionReceipt {
  task_id: ID;
  task_revision: number;
  submission_id: ID;
  source_message_id: ID;
  answer_message_id?: ID;
  answer_review?: Decision["answer_review"];
  pending: boolean;
}

export interface AnswerInput {
  chat_source?: Scope & { message_id: ID };
  version: number;
  text?: string;
  option_index?: number;
  member_id?: ID;
  permanent?: boolean;
  review?: ReviewInput;
}

export type CompactionState = "idle" | "requested" | "completed" | "failed" | "replaced";

export interface Session extends Scope {
  task_id?: ID;
  generation: number;
  id: ID;
  member_id: ID;
  provider_id: string;
  native_session_id?: string;
  resumed_from_session_id?: ID;
  delivered_through_sequence: number;
  context_revision: string;
  compaction_state: CompactionState;
  compacted_through_sequence?: number;
  compacted_through_message_id?: ID;
  compaction_requested_at?: Timestamp;
  compaction_completed_at?: Timestamp;
  compaction_error?: string;
  archived_at?: Timestamp;
  created_at: Timestamp;
  updated_at: Timestamp;
}

export interface SessionWindow {
  model: string;
  basis: "sampled" | "estimated";
  window_tokens: number;
  latest_tokens?: number;
  peak_tokens?: number;
  observed_at: Timestamp;
}

export interface CompactionRecord {
  request_id: ID;
  trigger?: "manual" | "automatic";
  mode?: "native" | "structured";
  state: CompactionState;
  requested_at: Timestamp;
  native_failed_at?: Timestamp;
  finished_at?: Timestamp;
  unknown?: boolean;
  before?: SessionWindow;
  first_after?: SessionWindow;
}

export interface SessionContext extends Page<CompactionRecord> {
  session_id: ID;
  window?: SessionWindow;
}

export interface Worktree {
  state: "active" | "released";
}

export interface WorktreePreview {
  branch: string;
  revision: string;
  files: WorktreeDiffFile[] | null;
  next_file?: number;
  apply_allowed: boolean;
  apply_reason?: string;
  applied: boolean;
  reconcile_needed?: boolean;
  current_blocked?: string;
  suggested_branch?: string;
  commit_message?: string;
  commit_author?: { name: string; email: string };
}

export interface WorktreeThreeWayPath {
  path: string;
  key: string;
  type: string;
}

export interface WorktreeThreeWayPlan {
  version: string;
  base_commit: string;
  target_commit: string;
  branch: string;
  state: "ready" | "conflict" | "dirty" | "unchanged";
  paths: WorktreeThreeWayPath[] | null;
  message?: string;
}

export type WorktreeApplyInput = {
  revision: string;
  mode?: "current" | "new_branch" | "three_way";
  merge_version?: string;
  new_branch?: string;
  message?: string;
  author?: { name: string; email: string };
};

export interface WorktreeDiscardPreview {
  revision: string;
  task_title: string;
  confirmation: string;
  file_count: number;
  paths?: string[] | null;
  pending?: boolean;
}

export interface WorktreeDiscardInput {
  revision: string;
  confirmation: string;
}

export interface WorktreeDiffFile {
  key: string;
  type: "add" | "delete" | "modify" | "rename" | "copy";
  path: string;
  old_path?: string;
}

export type ChangeAttribution = "observed" | "confirmed";

export interface FileChange extends WorktreeDiffFile {
  attribution?: ChangeAttribution;
  interleaved?: boolean;
  additions: number;
  deletions: number;
  binary?: boolean;
  preexisting?: boolean;
  partial?: boolean;
}

export interface RunChanges extends Scope {
  run_id: ID;
  run_state: RunState;
  attempt_id: ID;
  task_id: ID;
  member_id: ID;
  member_name: string;
  trigger_message_id: ID;
  reply_message_id?: ID;
  created_at: Timestamp;
  source: "worktree" | "workspace" | "native";
  attribution?: ChangeAttribution;
  base_commit?: string;
  revision?: string;
  worktree_state?: "active" | "released";
  application?: "confirmed" | "applied" | "unapplied";
  continuation?: { attempt_id: ID; application: "confirmed" | "applied"; branch: string };
  branch?: string;
  files: FileChange[];
  partial?: boolean;
}

export interface WorktreeDiffPage {
  patch: string;
  partial?: boolean;
  next_cursor?: string;
}

export interface WorktreeApplyResult {
  branch: string;
  applied: boolean;
}

export type AttemptInput = Record<string, never>;

export interface Attempt {
  id: ID;
  project_id: ID;
  channel_id: ID;
  task_id: ID;
  task_revision: number;
  assignment_id?: ID;
  actor_id: ID;
  turn_id?: ID;
  state: RunState;
  worktree?: Worktree;
  cancel_requested_at?: Timestamp;
  created_at: Timestamp;
  updated_at: Timestamp;
}

export interface ProcessIdentity {
  pid: number;
  pgid: number;
  started_at: string;
  boot_id: string;
}

export interface Usage {
  input_tokens: number;
  cache_read_tokens: number;
  output_tokens: number;
}

export interface ObservedPhase {
  phase: NonNullable<import("./liveActivity").LiveRunActivity["phase"]>;
  sequence: number;
  started_at: Timestamp;
  finished_at?: Timestamp;
}

export interface ExecutionReceipt {
  tools?: import("./liveActivity").LiveTool[];
  tools_cropped?: boolean;
  phases?: ObservedPhase[];
  phases_cropped?: boolean;
  state: RunState;
  process: ProcessIdentity;
  native_session_id?: string;
  text?: string;
  reason?: string;
  usage?: Usage;
  first_call_usage?: Usage;
  accounting?: {
    usage?: Usage;
    cache_write_tokens?: number;
    complete: boolean;
    cost?: { amount: string; currency: string; basis: "provider_reported" | "cli_estimate" | "rate_estimate" | "subscription_equivalent" };
  };
  accepted_at?: Timestamp;
  finished_at?: Timestamp;
  provider?: ProviderRunEvidence;
}

export interface Turn extends Scope {
  task_id?: ID;
  id: ID;
  session_id: ID;
  member_id: ID;
  delivery_id: ID;
  wakeup_id: ID;
  state: RunState;
  process: ProcessIdentity;
  receipt?: ExecutionReceipt;
  reason?: string;
  reply_message_id?: ID;
  accepted_at?: Timestamp;
  cancel_requested_at?: Timestamp;
  created_at: Timestamp;
  updated_at: Timestamp;
}

type ProviderModelOutcome = "model_response" | "model_network_failure" | "model_rate_limited";
type ProviderTrust = "trusted_local" | "provider_sandbox" | "os_kernel_sandbox";

interface ProviderRunEvidence {
  selection: { id: string; path: string; version: string; transport: string; executable_identity?: string };
  pi_model?: PiModel;
  outcome?: ProviderModelOutcome;
  trust?: ProviderTrust;
  observed_at: Timestamp;
}

export interface PiModel {
  provider: string;
  model: string;
}

export interface ProviderStatus {
  id: string;
  name: string;
  path?: string;
  version?: string;
  transport?: string;
  executable_identity?: string;
  pi_model?: PiModel;
  pi_resolved_model?: PiModel;
  pi_models?: (PiModel & { local_http?: boolean })[];
  pi_default_model?: PiModel;
  pi_last_run?: ProviderRunEvidence;
  pi_route?: { observed_at: Timestamp; reason?: string };
  pi_account_provider?: string;
  install: "unchecked" | "missing" | "installed" | "incompatible";
  account: "unknown" | "logged_in" | "logged_out" | "not_required";
  connectivity: "unchecked" | "available" | "unavailable" | "limited";
  mcp_tool_route: boolean;
  pty_agent?: boolean;
  native_execution?: { ready: boolean; reason?: string };
  capabilities: {
    resume: boolean;
    append_input: boolean;
    mcp: boolean;
    compact: boolean;
    usage: boolean;
    sandbox: boolean;
    prompt_cache_key?: boolean;
  };
  evidence?: string;
  checked_at: Timestamp;
  trust: ProviderTrust;
  connectivity_evidence?: { outcome: ProviderModelOutcome; observed_at: Timestamp };
  capability_observed_at?: Timestamp;
  trust_observed_at?: Timestamp;
}

export type TerminalState = "starting" | "running" | "cancel_requested" | "unknown" | "exited" | "failed" | "cancelled";

export interface TerminalRun extends Scope {
  id: ID;
  provider_id: string;
  state: TerminalState;
  exit_code?: number;
  reason?: string;
  created_at: Timestamp;
  updated_at: Timestamp;
}

export interface TerminalFrame {
  run: TerminalRun;
  offset: number;
  next: number;
  gap?: boolean;
  data?: string;
  input_sequence: number;
}

export interface ProviderBinary {
  path: string;
  version?: string;
}

interface ProviderCandidate extends ProviderBinary {
  install: Exclude<ProviderStatus["install"], "unchecked">;
}

export interface ProviderInstallations {
  id: string;
  name: string;
  discovery_only?: boolean;
  configured_path?: string;
  choice?: ProviderBinary;
  candidates: ProviderCandidate[];
}

export type ReconcileMode = "one_click_no_write_ops" | "secondary_write_hash_confirmed";

export interface ReconcileHash {
  operation_id: ID;
  observed_hash: string;
  observed_exists: boolean;
  preimage_hash: string;
  preimage_exists: boolean;
  effects_revision?: string;
}

export interface WorkspacePathState {
  kind: "absent" | "directory" | "file";
  sha256?: string;
  entries?: string[];
}

export interface WorkspaceOperationEffect {
  path: string;
  before: WorkspacePathState;
  after: WorkspacePathState;
  observed?: WorkspacePathState;
}

export interface ReconcileDetail extends ReconcileHash {
  path: string;
  preimage_unverified?: boolean;
  effects?: WorkspaceOperationEffect[];
  effects_incomplete?: boolean;
}

export interface NativeReconcileReview {
  revision: string;
  count: number;
  paths: string[];
}

export interface ReconcileInput {
  process: ProcessIdentity;
  mode: ReconcileMode;
  confirmations?: ReconcileHash[];
  native_revision?: string;
}

export interface ReconcileResult {
  attempt: Attempt;
  mode: ReconcileMode;
  audit_id: ID;
}

export interface UnknownAttempt extends Attempt {
  trigger_message_id?: ID;
  process: ProcessIdentity;
}

export interface WorkspaceOperation {
  id: ID;
  sequence: number;
  project_id: ID;
  channel_id: ID;
  task_id: ID;
  task_revision: number;
  assignment_id: ID;
  attempt_id: ID;
  turn_id: ID;
  member_id: ID;
  resource_key: string;
  path: string;
  kind: string;
  expected_hash?: string;
  after_hash: string;
  after_size: number;
  preimage_exists: boolean;
  preimage_hash?: string;
  preimage_size: number;
  outcome: "pending" | "unchanged" | "done" | "unknown" | "applied_sync_error";
  observed_hash?: string;
  observed_size: number;
  error_code?: string;
  created_at: Timestamp;
  finished_at?: Timestamp;
  effects?: WorkspaceOperationEffect[];
}

export interface WorkspaceRead {
  id: ID;
  path: string;
  resource_key: string;
  grant_id: ID;
  sha256: string;
  size: number;
  created_at: Timestamp;
}

interface ArtifactRead extends ArtifactRef {
  id: ID;
  created_at: Timestamp;
}

export interface RunActivity {
  messages?: Message[];
  artifact_reads?: ArtifactRead[];
  reads?: WorkspaceRead[];
  activity_next_cursor?: string;
}

interface RunReconciliation {
  audit_id: ID;
  mode: ReconcileMode;
  process: ProcessIdentity;
  created_at: Timestamp;
}

export interface AgentRun extends Turn, RunActivity {
  member_name?: string;
  attempt?: Attempt;
  active_tools?: import("./liveActivity").LiveTool[];
  active_tools_cropped?: boolean;
  active_phases?: ObservedPhase[];
  active_phases_cropped?: boolean;
  submission?: { submission_id: ID; review?: Review["outcome"] };
  trigger?: Message;
  reply?: Message;
  public_explanation?: string;
  public_explanation_at?: Timestamp;
  skills: SkillSnapshot[];
  operations: WorkspaceOperation[];
  trust: ProviderTrust;
  reconciliation?: RunReconciliation;
  workspace_access?: string;
}

export interface SkillInput {
  name: string;
  content: string;
  project_id?: ID;
  channel_id?: ID;
  promote_from?: ID;
}

export interface SkillSnapshot {
  id: ID;
  project_id?: ID;
  channel_id?: ID;
  name: string;
  description: string;
  source: "builtin" | "user" | "native" | "project_draft";
  source_uri: string;
  content_sha256: string;
  compatibility?: string;
  tools?: string[];
  resources?: string[];
  content?: string;
  conflict?: boolean;
  source_missing?: boolean;
  created_at: Timestamp;
}

export interface ExperienceInput {
  channel_id: ID;
  problem: string;
  decision: string;
  component: string;
  applicable_version: string;
  conditions?: string;
  original_message_id: ID;
  confirmation_message_id?: ID;
  task_id?: ID;
  report_id?: ID;
}

export interface RetireExperienceInput {
  retirement_message_id: ID;
  replacement_version?: string;
  task_id?: ID;
  report_id?: ID;
}

export interface ShareExperienceInput {
  channel_id?: ID;
  recipient_member_id: ID;
}

export interface ProjectExperience extends ExperienceInput {
  id: ID;
  project_id: ID;
  confirmed_at: Timestamp;
  selected_at: Timestamp;
  retired_at?: Timestamp;
  retirement?: RetireExperienceInput;
}

export type EventType =
  | "project" | "channel" | "message" | "delivery" | "member" | "policy" | "grant"
  | "session" | "turn" | "task" | "decision" | "inbox" | "artifact" | "workspace_operation"
  | "skill" | "experience" | "agent_profile" | "provider" | "terminal" | "reset";

export interface WorkspaceEvent extends Partial<Scope> {
  id: string;
  type: EventType;
  entity_id?: ID;
  at: Timestamp;
}

export type ErrorCode =
  | "invalid" | "unauthorized" | "forbidden" | "not_found" | "conflict"
  | "unavailable" | "precondition_failed" | "precondition_required" | "internal";

export interface ErrorResponse {
  error: {
    code: ErrorCode;
    message: string;
    writes?: ReconcileDetail[];
    native_review?: NativeReconcileReview;
  };
}

export interface Health {
  status: "ok";
  sqlite_sync: "full" | "normal";
  user_version: 100;
}

type Response<R> = { response: R };
type Command<B, R> = { body: B; response: R };
type Query<Q, R> = { query?: Q; response: R };
type Paged<R> = Query<PageQuery, Page<R>>;

type ProjectPath = "/api/v1/projects/{project}";
type ChannelPath = `${ProjectPath}/channels/{channel}`;
type TaskPath = `${ChannelPath}/tasks/{task}`;
type VersionPath = `${ChannelPath}/artifacts/{artifact}/versions/{version}`;
type AttemptPath = `${ProjectPath}/attempts/{attempt}`;

export type REST = {
  "GET /healthz": Response<Health>;
  "GET /api/v1/workspace": Response<Workspace>;
  "GET /api/v1/providers": Response<ProviderStatus[]>;
  "GET /api/v1/providers/candidates": Response<ProviderInstallations[]>;
  "POST /api/v1/providers/reprobe": Command<null, ProviderStatus[]>;
  "POST /api/v1/providers/{provider}/selection": Command<ProviderBinary, ProviderBinary>;
  "POST /api/v1/providers/pi/connection": Command<PiModel | Record<string, never>, PiModel>;
  "GET /api/v1/skills": Query<PageQuery & Partial<Scope> & { q?: string }, Page<SkillSnapshot>>;
  "GET /api/v1/skills/{skill}": Query<Partial<Scope>, SkillSnapshot>;
  "POST /api/v1/skills": Command<SkillInput, SkillSnapshot>;
  "GET /api/v1/agent-profiles": Paged<AgentProfile>;
  "POST /api/v1/agent-profiles": Command<ProfileInput, AgentProfile>;
  "PUT /api/v1/agent-profiles/{profile}": Command<ProfileInput, AgentProfile>;
  "DELETE /api/v1/agent-profiles/{profile}": Command<null, AgentProfile>;
  "GET /api/v1/projects": Paged<Project>;
  "POST /api/v1/projects": Command<ProjectInput, Project>;
  "GET /api/v1/me/pending-decisions": Query<PageQuery & Partial<Scope> & { status?: "open" | "answered" }, Page<Decision>>;
  "POST /api/v1/me/decisions/{decision}/answer": Command<AnswerInput, Decision>;
  "GET /api/v1/me/usage": Query<import("./usage").UsageQuery, import("./usage").UsageReport>;
  "GET /api/v1/me/unknown-attempts": Query<PageQuery & Partial<Scope>, Page<UnknownAttempt>>;
  "GET /api/v1/me/agent-runs": Query<PageQuery & Partial<Scope> & { member_id?: ID }, Page<AgentRun>>;
  "GET /api/v1/me/agent-runs/{run}": Response<AgentRun>;
  "GET /api/v1/me/agent-runs/{run}/activity": Query<PageQuery, RunActivity>;
} & Record<`GET ${ProjectPath}`, Response<Project>>
  & Record<`PATCH ${ProjectPath}`, Command<ScopeUpdate, Project>>
  & Record<`PATCH ${ChannelPath}`, Command<ScopeUpdate, Channel>>
  & Record<`DELETE ${ProjectPath}` | `DELETE ${ChannelPath}`, Command<ScopeDeleteInput, ScopeDeleteReceipt>>
  & Record<`GET ${ProjectPath}/changes`, Query<PageQuery & { channel_id?: ID; task_id?: ID; run_id?: ID; message_ids?: string }, Page<RunChanges>>>
  & Record<`GET ${ProjectPath}/changes/{run}/file`, Query<{ key: string }, WorktreeDiffPage>>
  & Record<`GET ${ProjectPath}/channels`, Paged<Channel>>
  & Record<`POST ${ProjectPath}/channels`, Command<ChannelInput, Channel>>
  & Record<`GET ${ChannelPath}` | `GET ${ProjectPath}/channels/by-name/{name}`, Response<Channel>>
  & Record<`GET ${ChannelPath}/members`, Paged<Member>>
  & Record<`POST ${ChannelPath}/members` | `PATCH ${ChannelPath}/members/{member}`, Command<MemberInput, Member>>
  & Record<`DELETE ${ChannelPath}/members/{member}`, Command<null, Member>>
  & Record<`GET ${ChannelPath}/messages` | `GET ${ChannelPath}/history`, Query<HistoryQuery, Page<Message>>>
  & Record<`GET ${ChannelPath}/submission-receipts`, Query<{ message_ids: string }, SubmissionReceipt[]>>
  & Record<`POST ${ChannelPath}/messages`, Command<MessageInput, MessageResult>>
  & Record<`POST ${ChannelPath}/messages/{message}/reroute`, Command<RerouteMessageInput, MessageResult>>
  & Record<`GET ${ChannelPath}/policy`, Response<Policy>>
  & Record<`PUT ${ChannelPath}/policy`, Command<PolicyInput, Policy>>
  & Record<`GET ${ChannelPath}/workspace-grants`, Paged<WorkspaceGrant>>
  & Record<`POST ${ChannelPath}/workspace-grants` | `PATCH ${ChannelPath}/workspace-grants/{grant}`, Command<GrantInput, WorkspaceGrant>>
  & Record<`DELETE ${ChannelPath}/workspace-grants/{grant}`, Command<null, WorkspaceGrant>>
  & Record<`GET ${ChannelPath}/artifact-read-grants`, Paged<ArtifactReadGrant>>
  & Record<`POST ${ChannelPath}/artifact-read-grants`, Command<ArtifactReadGrantInput, ArtifactReadGrant>>
  & Record<`DELETE ${ChannelPath}/artifact-read-grants/{grant}`, Command<null, ArtifactReadGrant>>
  & Record<`GET ${ChannelPath}/sessions`, Paged<Session>>
  & Record<`GET ${ChannelPath}/sessions/{session}/context`, Query<PageQuery, SessionContext>>
  & Record<`POST ${ChannelPath}/sessions/{session}/compact`, Command<null, Session>>
  & Record<`GET ${ChannelPath}/tasks`, Paged<Task>>
  & Record<`POST ${ChannelPath}/tasks`, Command<TaskInput, Task>>
  & Record<`GET ${TaskPath}`, Response<TaskDetails>>
  & Record<`POST ${TaskPath}/cancel`, Command<{ reason?: string }, Task>>
  & Record<`POST ${TaskPath}/dependencies/{dep}/rebind`, Command<DependencyPin, Dependency>>
  & Record<`GET ${TaskPath}/attempts`, Paged<Attempt>>
  & Record<`POST ${TaskPath}/attempts`, Command<AttemptInput, Attempt>>
  & Record<`GET ${TaskPath}/work-inputs`, Paged<TaskWorkInput>>
  & Record<`POST ${TaskPath}/work-inputs`, Command<WorkInput, TaskWorkInput>>
  & Record<`GET ${TaskPath}/delegations`, Paged<WorkDelegation>>
  & Record<`POST ${TaskPath}/delegations`, Command<DelegationInput, WorkDelegation>>
  & Record<`GET ${TaskPath}/reports`, Paged<WorkReport>>
  & Record<`GET ${TaskPath}/reports/{report}`, Response<WorkReport>>
  & Record<`POST ${TaskPath}/handbacks`, Command<HandbackInput, WorkReport>>
  & Record<`GET ${TaskPath}/submissions`, Paged<Submission>>
  & Record<`POST ${TaskPath}/submissions`, Command<SubmissionInput, Submission>>
  & Record<`GET ${TaskPath}/reviews`, Paged<Review>>
  & Record<`POST ${TaskPath}/reviews`, Command<ReviewInput, Review>>
  & Record<`GET ${ChannelPath}/artifacts`, Paged<Artifact>>
  & Record<`POST ${ChannelPath}/artifacts`, Command<PublishInput, ArtifactVersion>>
  & Record<`POST ${ChannelPath}/attachments`, Command<Blob, Attachment> & { query: { name: string } }>
  & Record<`GET ${ChannelPath}/attachments/{attachment}/content`, Response<AttachmentContent>>
  & Record<`GET ${ChannelPath}/artifacts/{artifact}/versions`, Paged<ArtifactVersion>>
  & Record<`GET ${VersionPath}/content`, Response<ArtifactContent>>
  & Record<`GET ${VersionPath}/diff`, Query<{ against: ID }, ArtifactDiff>>
  & Record<`POST ${AttemptPath}/cancel`, Command<null, Attempt>>
  & Record<`POST ${AttemptPath}/reconcile`, Command<ReconcileInput, ReconcileResult>>
  & Record<`GET ${ProjectPath}/project-experiences`, Query<PageQuery & { q?: string; channel_id?: ID }, Page<ProjectExperience>>>
  & Record<`POST ${ProjectPath}/project-experiences`, Command<ExperienceInput, ProjectExperience>>
  & Record<`POST ${ProjectPath}/project-experiences/{experience}/retire`, Command<RetireExperienceInput, ProjectExperience>>
  & Record<`POST ${ProjectPath}/project-experiences/{experience}/share`, Command<ShareExperienceInput, MessageResult>>;

export const eventsPath = "/api/v1/events";

export interface EventQuery {
  project_id?: ID;
  channel_id?: ID;
  after?: string;
}

export const memberMCP = {
  name: "aw_member",
  path: "/api/v1/member-tools/mcp",
  protocolVersion: "2025-06-18",
} as const;

type ToolWrite = { idempotency_key: string };

export interface DelegationDirectoryInput {
  grant_id: ID;
  path: string;
}

export interface DelegationInput {
  delegate_member_id: ID;
  question: string;
  artifacts?: ArtifactRef[];
  directory_read?: DelegationDirectoryInput;
  directory_write?: DelegationDirectoryInput;
}

export interface WorkDelegation extends Scope, DelegationInput {
  id: ID;
  task_id: ID;
  task_revision: number;
  assignment_id: ID;
  mandate_id: ID;
  authority_generation: number;
  owner_member_id: ID;
  parent_delegation_id?: ID;
  delegator_member_id?: ID;
  depth?: number;
  author_id: ID;
  author_turn_id: ID;
  author_attempt_id?: ID;
  notice_message_id?: ID;
  delivery_id?: ID;
  status: string;
  created_at: Timestamp;
  notice?: string;
}

export interface HandbackInput {
  report: string;
  artifacts?: ArtifactRef[];
}

export interface WorkReport extends Scope, HandbackInput {
  id: ID;
  task_id: ID;
  task_revision: number;
  delegation_id?: ID;
  assignment_id: ID;
  mandate_id: ID;
  authority_generation: number;
  member_id: ID;
  author_id: ID;
  author_turn_id: ID;
  author_attempt_id?: ID;
  coordinator_member_id?: ID;
  kind: "progress" | "question" | "blocked" | "delivered" | "handback";
  notice_message_id?: ID;
  delivery_id?: ID;
  created_at: Timestamp;
}

interface WorkspaceFileWrite extends ToolWrite {
  write_grant_id: ID;
  path: string;
}

interface WorkspaceFileReceipt {
  operation_id: ID;
  path: string;
  sha256: string;
  size: number;
}

export interface MemberTools {
  list_members: Command<PageQuery, Page<Member>>;
  create_member: Command<ToolWrite & Pick<MemberInput, "name" | "role" | "profile_id" | "task_id">, Member>;
  send_message: Command<ToolWrite & Omit<MessageInput, "task_id" | "steer_turn_id" | "attachment_ids">, MessageResult>;
  read_channel: Command<PageQuery, Page<Message>>;
  search_history: Command<PageQuery & { query: string }, Page<Message>>;
  read_attachment: Command<{ attachment_id: ID; offset?: number; length?: number }, AttachmentContent>;
  read_history: Command<PageQuery & { message_id?: ID }, Page<Message>>;
  publish_run_explanation: Command<ToolWrite & { text: string }, { turn_id: ID; text: string; created_at: Timestamp }>;
  create_task: Command<ToolWrite & Pick<TaskInput, "title" | "description" | "acceptance"> & {
    source_message_id?: ID;
    objective_message_id?: ID;
    acceptance_message_id?: ID;
    acceptance_quote?: string;
    workspace_need?: PolicyOperation;
    grant_id?: ID;
  }, MessageResult>;
  confirm_work_input: Command<ToolWrite & { work_input_id: ID }, TaskWorkInput>;
  read_task_progress: Command<{ task_id: ID }, Pick<Task, "title" | "status" | "assignee_member_id" | "current_submission_id"> & {
    task_id: ID;
    latest_report?: string;
  }>;
  propose_task_decision: Command<ToolWrite & { task_id?: ID; question: string; facts?: string; options?: DecisionOption[]; recommended?: number }, Decision>;
  delegate_work: Command<ToolWrite & DelegationInput & { task_id: ID }, WorkDelegation>;
  handback_work: Command<ToolWrite & HandbackInput & { task_id: ID; delegation_id?: ID }, WorkReport>;
  submit_result: Command<ToolWrite & Omit<SubmissionInput, "attempt_id">, Submission>;
  publish_artifact: Command<ToolWrite & PublishInput, ArtifactVersion>;
  read_artifact: Command<ArtifactRef & { read_grant_id?: ID }, ArtifactContent>;
  list_workspace_directory: Command<{ read_grant_id: ID; path?: string; limit?: number; after?: string; revision?: string }, {
    path: string; items: { name: string; kind: string; size: number }[]; revision: string; next_after?: string;
  }>;
  read_workspace_file: Command<{ read_grant_id: ID; path: string; offset?: number; length?: number; encoding?: "base64"; revision?: string }, {
    path: string; file_size: number; chunk_sha256: string; revision: string; next_offset?: number;
  } & ({ chunk_encoding: "utf-8"; text: string } | { chunk_encoding: "base64"; base64: string })>;
  write_workspace_file: Command<WorkspaceFileWrite & { expected_hash?: string; revision?: string; content: string }, WorkspaceFileReceipt>;
  edit_workspace_file: Command<WorkspaceFileWrite & {
    expected_hash?: string; revision?: string; offset?: number; delete_bytes?: number; base64: string;
  }, WorkspaceFileReceipt>;
  delete_workspace_file: Command<WorkspaceFileWrite & { revision: string }, WorkspaceFileReceipt>;
  rename_workspace_file: Command<WorkspaceFileWrite & { revision: string; destination: string }, WorkspaceFileReceipt & { destination: string }>;
  search_skills: Command<PageQuery & { query?: string }, Page<SkillSnapshot>>;
  load_skill: Command<{ snapshot_id: ID; resource?: string }, { skill: SkillSnapshot; resource?: string; content: string }>;
  search_project_experiences: Command<PageQuery & { query?: string }, Page<ProjectExperience>>;
  record_project_experience: Command<ToolWrite & Omit<ExperienceInput, "channel_id">, ProjectExperience>;
  create_skill_draft: Command<ToolWrite & Pick<SkillInput, "name" | "content">, SkillSnapshot>;
}

export type MemberToolName = keyof MemberTools;
export type MCPToolCall = {
  [Name in MemberToolName]: { name: Name; arguments: MemberTools[Name]["body"] }
}[MemberToolName];

export type RPCID = string | number;
export type MCPRequest =
  | { jsonrpc: "2.0"; id: RPCID; method: "initialize"; params: { protocolVersion: string; capabilities: object; clientInfo: { name: string; version: string } } }
  | { jsonrpc: "2.0"; method: "notifications/initialized" }
  | { jsonrpc: "2.0"; id: RPCID; method: "ping" | "tools/list"; params?: object }
  | { jsonrpc: "2.0"; id: RPCID; method: "tools/call"; params: MCPToolCall };

export interface MCPToolDefinition {
  name: MemberToolName;
  description: string;
  inputSchema: object;
}

export type MCPResponse =
  | { jsonrpc: "2.0"; id: RPCID | null; error: { code: number; message: string } }
  | { jsonrpc: "2.0"; id: RPCID; result: object };
