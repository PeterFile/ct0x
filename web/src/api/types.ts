export type ID = string;
export type Timestamp = string;

export interface Scope {
  project_id: ID;
  channel_id?: ID;
}

export interface Page<T> {
  items: T[];
  next_cursor: string;
}

export interface PageQuery {
  before?: string;
  limit?: number;
}

export type MemberLifecycle = "permanent" | "temporary";
export type SourceKind = "local_user_chat" | "local_user_policy" | "member" | "platform" | "unknown";
export type RunState =
  | "starting" | "running" | "cancel_requested" | "unknown"
  | "not_started" | "succeeded" | "failed" | "aborted" | "truncated"
  | "failed_reconciled" | "aborted_after_crash";

export interface Workspace {
  team_host_id?: ID;
  id: ID;
  name: string;
}

export interface ProjectInput {
  name: string;
  description?: string;
  root_path?: string;
  create_default_channel?: boolean;
}

export interface Project extends ProjectInput {
  id: ID;
  workspace_id: ID;
  node_id: string;
  created_at: Timestamp;
  default_channel_id?: ID;
  unassigned?: boolean;
  archived_at?: Timestamp;
}

export interface ProjectRepositoryInput {
  name: string;
  root_path: string;
  setup_path?: string;
}

export interface ProjectRepository extends ProjectRepositoryInput {
  id: ID;
  project_id: ID;
  node_id: string;
  primary: boolean;
  setup_path: string;
  revision: number;
  has_trust: boolean;
}

export interface ProjectRepositoryUpdate {
  revision: number;
  name?: string;
  setup_path?: string;
}

export interface RepositorySetupPreview {
  path: string;
  commit: string;
  content?: string;
  sha256?: string;
  trusted: boolean;
  preview_id?: string;
  expires_at?: number;
}

export interface RepositorySetupConfirmation {
  confirm: true;
  preview_id: string;
  expires_at: number;
}

export const minBotGroupMembers = 2;
export const maxBotGroupMembers = 6;

export type QuickChannelInput =
  | { bot_group: true; group_name?: string; bot_ids: ID[]; project_id?: never; root_path?: never }
  | { bot_group?: false; bot_ids?: ID[]; project_id?: ID; root_path?: never }
  | { bot_group?: false; bot_ids?: ID[]; root_path: string; project_id?: never };

export interface ChannelInput {
  name: string;
  description?: string;
}

export interface Channel extends ChannelInput {
  bot_group?: boolean;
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

export interface AccountPolicy {
  account_id: ID;
  auth_revision?: number;
}

export interface ProfileInput {
  account_policy?: AccountPolicy;
  name: string;
  role: string;
  provider_id: string;
  model?: string;
  thinking_level?: string;
  skills?: string[];
  tools?: MemberToolName[];
}

export interface AgentProfile extends ProfileInput {
  id: ID;
  workspace_id: ID;
  created_at: Timestamp;
  updated_at: Timestamp;
  archived_at?: Timestamp;
}

export interface BotAvatar {
  shape: string;
  tint: string;
}

export interface BotInput extends Omit<ProfileInput, "account_policy"> {
  avatar: BotAvatar;
  public_role?: string;
}

export interface BotCreation extends BotInput {
  template_profile_id?: ID;
  greeting_locale?: "zh-CN" | "en-US";
}

export interface Bot extends BotInput {
  primary?: boolean;
  primary_chat_id?: ID;
  id: ID;
  workspace_id: ID;
  template_profile_id?: ID;
  created_at: Timestamp;
  updated_at: Timestamp;
}

export type ConversationItem = {
  pinned: boolean;
  last_message_at?: Timestamp;
} & (
  | { channel: Channel; last_user_message_at?: Timestamp; direct_chat_id?: never }
  | { direct_chat_id: ID; channel?: never }
);

export interface BotConversation {
  public_role?: string;
  role?: string;
  provider_id?: string;
  model?: string;
  primary?: boolean;
  team_host_id?: ID;
  id: ID;
  name: string;
  avatar: BotAvatar;
  primary_chat_id?: ID;
  primary_unavailable?: boolean;
  last_message?: string;
}

export interface ConversationIndex {
  team_host_id?: ID;
  items: ConversationItem[];
  bots: BotConversation[];
}

export interface DirectChatInput {
  bot_id: ID;
  title: string;
  project_id?: ID;
}

export type BranchSource = { message_id: ID } & (
  | { project_id: ID; channel_id: ID; subarea_id?: ID; direct_chat_id?: never }
  | { direct_chat_id: ID; project_id?: never; channel_id?: never; subarea_id?: never }
);

export interface BotWorkEntry {
  id: ID;
  created_at: Timestamp;
  state: RunState | "queued";
  title: string;
  project_name?: string;
  task_title?: string;
  source: BranchSource;
}

export interface BranchWorktreeInput {
  repository_id: ID;
  base_commit: string;
  source_revision: string;
}

export interface BranchWorktree extends BranchWorktreeInput {
  repository_name: string;
}

export interface BranchInput {
  team_host_id?: ID;
  source: BranchSource;
  bot_id: ID;
  title?: string;
  model?: BotModel;
  worktree?: BranchWorktreeInput;
}

export interface ChatBranch {
  source: BranchSource;
  source_title: string;
  message_count: number;
  anchor_message_id: ID;
  model?: BotModel;
  worktree?: BranchWorktree;
}

export interface DirectChat extends DirectChatInput {
  handoff?: boolean;
  team_host_id?: ID;
  id: ID;
  branch?: ChatBranch;
  bot_name: string;
  bot_avatar: BotAvatar;
  project_name?: string;
  read_only?: boolean;
  created_at: Timestamp;
  updated_at: Timestamp;
  unread: number;
  through_message_id?: ID;
  first_unread_message_id?: ID;
  last_message_id?: ID;
}

export interface BotMessagingSettings {
  enabled: boolean;
  version: number;
}

export interface HandoffPreview {
  id: ID;
  recipient_id: ID;
  recipient_name: string;
  content: string;
  blocked?: boolean;
  recipient_changed?: boolean;
}

export interface HandoffReceipt {
  id: ID;
  state: "sent" | "dismissed";
}

export interface DirectActivity {
  handoffs?: HandoffPreview[];
  turn_id?: ID;
  message_id?: ID;
  state?: "queued" | "starting" | "running" | "succeeded" | "failed" | "aborted" | "unknown";
  phase?: import("./liveActivity").LiveRunActivity["phase"];
  tool?: import("./liveActivity").LiveTool;
  text?: string;
  reason?: string;
}

export interface DirectReconciliation {
  direct_chat_id: ID;
  turn_id: ID;
  state: "failed";
}

export type BotModel = Pick<BotInput, "provider_id" | "model" | "thinking_level">;

export interface BotOverrides {
  role?: string;
  model?: BotModel;
}

export interface BotMemberInput {
  bot_id: ID;
  bot_overrides?: BotOverrides;
  account_policy?: AccountPolicy;
}

export interface MemberInput {
  account_policy?: AccountPolicy;
  use_runner_model?: boolean;
  use_runner_thinking_level?: boolean;
  name?: string;
  role?: string;
  profile_id?: ID;
  provider_id?: string;
  model?: string;
  thinking_level?: string;
  lifecycle?: MemberLifecycle;
  skills?: string[];
  tools?: MemberToolName[];
  task_id?: ID;
}

export interface Member extends MemberInput, Scope {
  id: ID;
  bot_id?: ID;
  bot_overrides?: BotOverrides;
  avatar?: BotAvatar;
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
  | { kind: "delegation"; section: "tasks" | "history"; state: "active" | "waiting_dependencies" | "reported" | "suppressed"; task_id: ID }
);

export interface Policy extends Scope {
  enabled: boolean;
  allow_preparation: boolean;
  coordinator_member_id?: ID;
  allowed_worker_ids?: ID[];
  discussion_budget: number;
  id: ID;
  revision: number;
  created_at: Timestamp;
}

export interface Attachment extends Scope {
  direct_chat_id?: ID;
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

export type MessageReference =
  | { kind: "task"; task_id: ID; title: string; revision?: number; excerpt?: string }
  | { kind: "file"; path: string; copy_id: ID; copy_name: string };

export interface SubareaInput extends TaskInput {
  initial_budget_usd?: number;
  references?: MessageReference[];
}

export type ExecutorSwitchInput = { turn_id: ID } & (
  | { action: "wait" | "force"; target: BotModel; switch_id?: never }
  | { action: "force" | "cancel"; switch_id: ID; target?: never }
);

export interface ExecutorSwitchReceipt {
  id: ID;
  turn_id: ID;
  status: "waiting" | "stopping" | "cancelled";
  target: BotModel;
}

export interface RunTarget {
  task_id: ID;
  turn_id: ID;
  member_id: ID;
  state: RunState;
  steerable: boolean;
  delegated: boolean;
  current_model?: BotModel;
  pending_switch?: ExecutorSwitchReceipt & { status: "waiting" | "stopping" };
}

export type MessageInput = {
  team_host_id?: ID;
  subarea_id?: ID;
  references?: MessageReference[];
  attachment_ids?: ID[];
  content: string;
  reply_to_message_id?: ID;
  recipient_member_ids?: ID[];
  task_id?: ID;
} & (
  | { queue_turn_id?: ID; steer_turn_id?: never }
  | { steer_turn_id: ID; queue_turn_id?: never }
);

export interface RecipientDeliveryOutcome {
  recipient_member_id: ID;
  status: "delivered" | "queued" | "steered" | "suppressed" | "awaiting_decision" | "duplicate_in_turn" | "branch_closed"
    | "recipient_unavailable" | "budget_exhausted" | "circuit_open" | "hop_limit" | "repeated" | "policy_changed"
    | "collecting" | "task_state_disallowed" | "driver_unsupported" | "failed";
  delivery_id?: ID;
  reason?: string;
}

export interface MessageRoute {
  failure_id?: ID;
  archived?: boolean;
  work_input_state?: "queued" | "received" | "processed";
  status: "pending" | "resolved" | "clarification" | "unavailable";
  detail?: string;
  recipient_member_ids?: ID[];
  queue_state?: "queued" | "processing" | "awaiting_reconciliation" | "settled" | "suppressed";
  delivery_outcomes?: RecipientDeliveryOutcome[];
  steer_state?: MessageSteerState;
}

export type MessageSteerState = "pending" | "sending" | "accepted" | "rejected" | "unknown";

export interface RerouteMessageInput {
  failure_id?: ID;
  recipient_member_ids?: ID[];
}

export interface DeadLetter {
  id: ID;
  message: Message;
  stage: "route" | "delivery" | "recovery";
  state: "open" | "replayed" | "archived";
  reason: string;
  failed_at: Timestamp;
  recipient_member_ids: ID[];
  delivery_id?: ID;
  turn_id?: ID;
  can_replay: boolean;
  can_reassign: boolean;
  advice?: string;
  history: { at: Timestamp; detail: string; recipient_member_ids?: ID[]; turn_id?: ID }[];
}

export interface DeadLetterQuery extends PageQuery {
  state?: DeadLetter["state"] | "all";
  stage?: DeadLetter["stage"];
  recipient_member_id?: ID;
  message_id?: ID;
  q?: string;
}

export interface DeadLetterInput {
  action: "replay" | "archive";
  items: { id: ID; recipient_member_ids?: ID[] }[];
}

export interface DeadLetterResult {
  items: { id: ID; status: "replayed" | "archived" | "unchanged" | "skipped"; detail: string }[];
}

export interface ReplySteps {
  elapsed_ms?: number;
  task_id?: ID;
  question_message_id?: ID;
  tools?: import("./liveActivity").LiveTool[];
  state: RunState;
  turn_id: ID;
  count: number;
  failed?: number;
  uncertain?: number;
  cropped?: boolean;
}

export interface Message extends Scope {
  has_bot_lookup?: boolean;
  has_team_plan?: boolean;
  handoff_request?: boolean;
  relay_request?: boolean;
  direct_bot_parts?: { start: number; length: number; bot_id: string }[];
  direct_chat_id?: ID;
  inherited_author?: string;
  has_routine?: boolean;
  routine_notice?: boolean;
  subarea_id?: ID;
  subarea_entry?: boolean;
  references?: MessageReference[];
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
  relay_id?: ID;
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
  subarea_name?: string;
  subarea_id?: ID;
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
  delivery_outcomes?: RecipientDeliveryOutcome[];
  delivery_notice?: string;
  message: Message;
  deliveries: Delivery[];
  decision?: Decision;
  task?: Task;
}

export interface HistoryQuery extends PageQuery {
  subarea_id?: ID;
  q?: string;
  message_id?: ID;
  after_sequence?: number;
}

export type TaskStatus = "queued" | "running" | "waiting_answer" | "waiting_dependencies" | "dependency_failed"
  | "partial" | "awaiting_review" | "blocked" | "completed" | "stopped" | "failed";
export type TaskKind = "general" | "coding";

export interface TaskInput {
  title: string;
  repository_ids?: ID[];
  depends_on?: ID[];
  description?: string;
  requirement?: string;
  assignee_member_id?: ID;
  kind?: TaskKind;
}

export interface Task extends TaskInput {
  initial_budget_usd?: number;
  preview?: { sender_id: ID; excerpt: string; created_at: Timestamp; recent_senders: ID[] };
  pause_state?: "requested" | "paused";
  id: ID;
  project_id: ID;
  channel_id: ID;
  status: TaskStatus;
  revision: number;
  origin_message_id?: ID;
  active_attempt_id?: ID;
  completed_attempt_id?: ID;
  completed_at?: Timestamp;
  cancelled_at?: Timestamp;
  cancel_reason?: string;
  created_at: Timestamp;
}

export interface Mandate extends Scope {
  id: ID;
  authority_kind?: string;
  task_id: ID;
  task_revision: number;
  authority_generation: number;
  origin_message_id?: ID;
  objective: string;
  description?: string;
  requirement?: string;
  assignee_member_id?: ID;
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

export interface ConstraintImpact {
  id: ID;
  input_id: ID;
  task_id: ID;
  task_revision: number;
  kind: string;
  ref_id: ID;
  notice_message_id?: ID;
  created_at: Timestamp;
}

export interface TaskEvent {
  kind: string;
  actor?: ID;
  target?: ID;
  body?: string;
  message?: ID;
  run?: ID;
  at: Timestamp;
}

export type TaskDependencyWarning = { task_id: ID; title: string; attempt_id: ID };
export type TaskGraphNode = Pick<Task, "id" | "title" | "status" | "assignee_member_id" | "pause_state" | "active_attempt_id" | "cancelled_at"> & {
  depends_on: ID[];
  editable: boolean;
  warnings?: TaskDependencyWarning[];
};
export type TaskGraph = { nodes: TaskGraphNode[] };
export type TaskDependencyInput = { expected: ID[]; depends_on: ID[] };
export type TaskRestoreInput = { active_attempt_id: ID } | { cancelled_at: Timestamp };

export interface TaskDetails extends Task {
  warnings?: TaskDependencyWarning[];
  activity?: TaskEvent[];
  handover_pending?: boolean;
  startable: boolean;
  retry_executor_switch?: Omit<ExecutorSwitchReceipt, "status"> & { status: "ready" };
  mandate?: Mandate;
  assignment?: Assignment;
  impacts: ConstraintImpact[];
}

export interface WorkInput {
  content: string;
  constraint?: string;
  constraint_mode?: "append" | "replace";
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

export type DecisionKind = "decision" | "unblock" | "clarification" | "handover";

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

export interface QuestionAnswer {
  question_id: ID;
  option_ids?: ID[];
  text?: string;
}

export interface DecisionQuestion {
  permission?: boolean;
  items?: QuestionItem[];
  text: string;
  facts?: string;
  options?: DecisionOption[];
  recommended?: number;
  action?: "native_reply" | "continue_work" | "handover_task" | "choose_owner";
  requested_task?: TaskInput;
}

interface DecisionFields extends Scope {
  subarea_id?: ID;
  author_name?: string;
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
  answers?: QuestionAnswer[];
  answer_option_index?: number;
  answer_message_id?: ID;
  created_at: Timestamp;
  expires_at?: Timestamp;
  answered_at?: Timestamp;
  withdrawn_at?: Timestamp;
}

export type DirectDecision = DecisionFields & {
  relay: "direct_chat";
  direct_chat_id: ID;
  direct_chat_title: string;
  bot_id: ID;
  author_turn_id: ID;
  native_reply_state?: "sending" | "received" | "resumed";
};

export type Decision = DirectDecision | (DecisionFields & { relay: "task_owner" | "origin_channel" });

export interface AnswerInput {
  permission?: "allow_once" | "deny_once";
  answers?: QuestionAnswer[];
  chat_source?: Scope & { message_id: ID; subarea_id?: ID };
  direct_source?: { direct_chat_id: ID; message_id: ID };
  version: number;
  text?: string;
  option_index?: number;
  member_id?: ID;
  permanent?: boolean;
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
  base_commit?: string;
}

export interface RepositoryWorktree {
  id: ID;
  repository_id: ID;
  name: string;
  worktree: Worktree | null;
}

export type WorktreeSyncInput = { revision: string; merge_version: string };

export interface WorktreeSyncResult {
  attempt_id: ID;
  repository_id: ID;
  previous_tree_id: ID;
  tree_id: ID;
  target_commit: string;
  revision: string;
}

export interface WorktreeSync extends WorktreeSyncResult {
  worktree: Worktree;
  status: "current" | "superseded" | "pending";
}

export interface WorktreePreview {
  sync_preview?: boolean;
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
  sync_allowed?: boolean;
  sync_reason?: string;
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

export type ChangeAttribution = "observed" | "isolated" | "conflict";

export interface WorktreeChange {
  base_commit?: string;
  revision?: string;
  worktree_state?: Worktree["state"];
  application?: "confirmed" | "applied" | "unapplied";
  continuation?: { attempt_id: ID; application: "confirmed" | "applied"; branch: string };
  branch?: string;
}

export interface FileChange extends WorktreeDiffFile, WorktreeChange {
  tree_id?: ID;
  repository_id?: ID;
  repository_name?: string;
  attribution?: ChangeAttribution;
  additions: number;
  deletions: number;
  binary?: boolean;
  preexisting?: boolean;
  partial?: boolean;
}

export interface RunChanges extends Scope, WorktreeChange {
  run_id: ID;
  channel_name?: string;
  task_title?: string;
  run_state: RunState;
  attempt_id: ID;
  task_id: ID;
  member_id: ID;
  member_name: string;
  trigger_message_id: ID;
  reply_message_id?: ID;
  created_at: Timestamp;
  source: "worktree" | "native";
  attribution?: ChangeAttribution;
  files: FileChange[];
  partial?: boolean;
}

export interface WorktreeDiffPage {
  patch: string;
  partial?: boolean;
  next_cursor?: string;
}

export type LiveChangeAction =
  | "editing"
  | "edited"
  | "creating"
  | "created"
  | "deleting"
  | "deleted"
  | "reverted";

export interface DiffPreviewLine {
  kind: "context" | "add" | "del";
  old_line?: number;
  new_line?: number;
  text: string;
}

export interface DiffPreview {
  start_line?: number;
  lines?: DiffPreviewLine[];
  truncated?: boolean;
}

export interface WorkspaceFileChange {
  source?: RunChanges["source"];
  tree_id?: ID;
  repository_id?: ID;
  repository_name?: string;
  key: string;
  path: string;
  old_path?: string;
  action: LiveChangeAction;
  additions: number;
  deletions: number;
  binary?: boolean;
  partial?: boolean;
  run_id?: ID;
  preview?: DiffPreview;
}

export interface WorkspaceChanges {
  project_id: ID;
  is_git: boolean;
  branch?: string;
  live: boolean;
  turn_id?: ID;
  member_id?: ID;
  member_name?: string;
  sequence: number;
  files: WorkspaceFileChange[];
  partial?: boolean;
}

export interface ChangeFilePage extends WorktreeDiffPage {
  file?: WorkspaceFileChange;
  content?: string;
  truncated?: boolean;
}

export interface WorkspaceFileContent {
  path: string;
  content?: string;
  patch?: string;
  binary?: boolean;
  deleted?: boolean;
  truncated?: boolean;
  partial?: boolean;
}

export interface WorktreeApplyResult {
  branch: string;
  applied: boolean;
}

export type AttemptInput = Record<string, never> | { switch_id: ID; active_attempt_id: ID };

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
  repository_worktrees?: RepositoryWorktree[];
  worktree_syncs?: WorktreeSync[];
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
  summary?: string;
  started_at: Timestamp;
  finished_at?: Timestamp;
}

export interface ExecutionReceipt {
  interruption?: "idle_timeout" | "repeated_activity" | "tool_timeout" | "receipt_timeout" | "driver_disconnected";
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

type ProviderModelOutcome =
  | "model_response" | "model_network_failure" | "model_rate_limited"
  | "model_quota_exhausted" | "model_credits_exhausted" | "model_key_spend_limited"
  | "model_project_spend_limited" | "model_organization_spend_limited" | "model_gateway_spend_limited";
type ProviderTrust = "trusted_local" | "provider_sandbox" | "os_kernel_sandbox";

interface ProviderRunEvidence {
  selection: { id: string; path: string; version: string; transport: string; executable_identity?: string };
  connection?: ConnectionEvidence;
  outcome?: ProviderModelOutcome;
  resets_at?: Timestamp;
  trust?: ProviderTrust;
  observed_at: Timestamp;
}

export interface ConnectionModel {
  provider: string;
  model: string;
}

interface ConnectionEvidence {
  resolved_model?: ConnectionModel;
  config_revision?: string;
  account_provider?: string;
}

interface ConnectionStatus extends ConnectionEvidence {
  selected_model?: ConnectionModel;
  default_model?: ConnectionModel;
  candidates?: (ConnectionModel & { local_http?: boolean })[];
  last_run?: ProviderRunEvidence;
  route?: { observed_at: Timestamp; reason?: string };
}

export interface ProviderModel {
  id: string;
  name?: string;
  thinking_levels?: string[];
  default_thinking_level?: string;
  is_default?: boolean;
  is_hidden?: boolean;
}

export interface DriverCapabilities {
  resume: boolean;
  compact: boolean;
  steer: boolean;
  accounts: boolean;
  quota: boolean;
  subscription_models: boolean;
  mcp_tool_route: boolean;
  machine_model: boolean;
  terminal: boolean;
  connection_config: boolean;
  binary_selection: boolean;
  workspace: boolean;
  network: boolean;
  direct: boolean;
  gated_launch: boolean;
  ordinary_kernel: boolean;
}

export interface AccountSpec {
  home_env_var: string;
  credential_file: string;
  login_command_template: string;
  login_hint?: string;
  system_credentials?: boolean;
}

export interface DriverSpec {
  id: string;
  display_name: string;
  search_aliases?: string[];
  transport: string;
  capabilities: DriverCapabilities;
  account_spec?: AccountSpec;
  native_skill_dir?: string;
  protected_home_env_vars?: string[];
}

export interface ProviderStatus extends DriverSpec {
  boundary_enforcement?: "os_sandbox" | "unavailable";
  models?: ProviderModel[];
  path?: string;
  version?: string;
  executable_identity?: string;
  connection?: ConnectionStatus;
  install: "unchecked" | "missing" | "installed" | "incompatible";
  account: "unknown" | "logged_in" | "logged_out" | "not_required";
  connectivity: "unchecked" | "available" | "unavailable" | "limited";
  mcp_tool_route: boolean;
  pty_agent?: boolean;
  native_execution?: { ready: boolean; reason?: string };
  observed_capabilities: {
    resume: boolean;
    append_input: boolean;
    mcp: boolean;
    compact: boolean;
    usage: boolean;
    context_window?: boolean;
    sandbox: boolean;
    prompt_cache_key?: boolean;
  };
  evidence?: string;
  checked_at: Timestamp;
  trust: ProviderTrust;
  connectivity_evidence?: { outcome: ProviderModelOutcome; observed_at: Timestamp; resets_at?: Timestamp };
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

export interface TerminalControl {
  stream_id: string;
  generation: number;
  controlled: boolean;
  mine: boolean;
  can_control: boolean;
  expires_at?: Timestamp;
}

export interface TerminalProof {
  window_id: string;
  stream_id: string;
  generation: number;
}

export interface TerminalFrame {
  control?: TerminalControl;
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

export interface ProviderDirectoryEntry {
  id: string;
  name: string;
  kind: "vendor" | "relay" | "local";
  website?: string;
  keys_url?: string;
  note?: string;
  no_key?: boolean;
}

export interface DiscoveredAgent {
  id: string;
  name: string;
  website?: string;
  description?: string;
  installed: boolean;
  path?: string;
}

export interface NativeReconcileReview {
  revision: string;
  count: number;
  paths: string[];
}

export type ReconcileInput =
  | { process: ProcessIdentity; mode: "one_click_no_write_ops" }
  | { process: ProcessIdentity; mode: "secondary_write_hash_confirmed"; native_revision: string };

export type ReconcileMode = ReconcileInput["mode"];

export interface ReconcileResult {
  attempt: Attempt;
  mode: ReconcileMode;
  audit_id: ID;
}

export interface UnknownAttempt extends Attempt {
  trigger_message_id?: ID;
  process: ProcessIdentity;
}

export interface RunActivity {
  messages?: Message[];
  activity_next_cursor?: string;
}

interface RunReconciliation {
  audit_id: ID;
  mode: ReconcileMode;
  process: ProcessIdentity;
  created_at: Timestamp;
}

export interface AgentRun extends Turn, RunActivity {
  elapsed_ms?: number;
  member_name?: string;
  attempt?: Attempt;
  active_tools?: import("./liveActivity").LiveTool[];
  active_tools_cropped?: boolean;
  active_phases?: ObservedPhase[];
  active_phases_cropped?: boolean;
  trigger?: Message;
  reply?: Message;
  public_explanation?: string;
  public_explanation_at?: Timestamp;
  skills: SkillSnapshot[];
  trust: ProviderTrust;
  reconciliation?: RunReconciliation;
  workspace_access?: string;
  has_changes?: boolean;
}

export type SkillDraftRequest = { bot_id: ID; bot_version: Timestamp; description: string; title: string };
export type SkillDraftJob = { bot_id: ID; chat_id: ID; turn_id: ID };

export type SkillAccessInput = { version: number } & (
  | { action: "limit"; bot_ids: ID[] }
  | { action: "all" | "enable" | "disable" | "remove" | "restore" }
);

export interface SkillInput {
  current_id?: ID;
  name: string;
  content: string;
  project_id?: ID;
  channel_id?: ID;
  promote_from?: ID;
}

export interface SkillSnapshot {
  access?: { version: number; bot_ids?: ID[]; disabled?: boolean; removed?: boolean };
  id: ID;
  project_id?: ID;
  channel_id?: ID;
  name: string;
  description: string;
  source: "builtin" | "user" | "native" | "project_draft";
  source_uri: string;
  commit?: string;
  content_sha256: string;
  compatibility?: string;
  tools?: string[];
  resources?: string[];
  content?: string;
  conflict?: boolean;
  source_missing?: boolean;
  local_watch?: "watching" | "update" | "unavailable";
  created_at: Timestamp;
}

export type SkillLocation = { location: string; subdir?: string } & (
  | { kind: "local" }
  | { kind: "git"; ref?: string }
);

export type SkillPreviewInput = { project_id?: ID } & (SkillLocation | { snapshot_id: ID });
type CurrentSkillVersion = { current_id: ID; current_commit?: string };
type SkillPreviewVersion = Partial<CurrentSkillVersion> & { directory_revision?: string };
export type SkillPreviewItem = { skill: SkillSnapshot } & SkillPreviewVersion;
export type SkillPreview = SkillLocation & { items: SkillPreviewItem[]; commit?: string };
export type SkillImportSelection = Pick<SkillSnapshot, "name" | "content_sha256"> &
  SkillPreviewVersion & { snapshot_id: ID };
export type SkillImportInput = SkillPreviewInput & { items: SkillImportSelection[]; commit?: string } &
  ({ kind: "local"; watch_local: true } | { watch_local?: never });
export type SkillImportResult = { items: SkillSnapshot[] };
export type SkillLocalWatchInput = { project_id?: ID; enabled: boolean };
export type SkillVersions = SkillLocation & Page<SkillSnapshot> & CurrentSkillVersion;
export type SkillRollbackInput = { project_id?: ID } & CurrentSkillVersion;

export interface HistoryRecord {
  next_offset?: number;
  id: ID;
  kind: "message" | "task" | "report" | "execution" | "experience";
  source_id: string;
  content: string;
  created_at: Timestamp;
  sender_id?: ID;
  task_id?: ID;
  subarea_id?: ID;
  turn_id?: ID;
  original_message_id?: ID;
  report_id?: ID;
  redacted?: boolean;
  incomplete?: boolean;
  truncated?: boolean;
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
  memory_source?: {
    bot_id: ID;
    source_memory_id: ID;
    source_revision: string;
    system_receipt: boolean;
  };
}

export type EventType =
  | "project" | "channel" | "direct_chat" | "message" | "delivery" | "member" | "policy"
  | "session" | "turn" | "task" | "decision" | "inbox"
  | "skill" | "experience" | "agent_profile" | "bot" | "provider" | "terminal" | "reset";

export interface WorkspaceEvent extends Partial<Scope> {
  id: string;
  type: EventType;
  entity_id?: ID;
  task_completed?: boolean;
  at: Timestamp;
}

export type ErrorCode =
  | "invalid" | "unauthorized" | "forbidden" | "not_found" | "conflict"
  | "unavailable" | "precondition_failed" | "precondition_required" | "internal";

export interface ErrorResponse {
  error: {
    code: ErrorCode;
    message: string;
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
type RepositoryPath = `${ProjectPath}/repositories/{repository}`;
type ChannelPath = `${ProjectPath}/channels/{channel}`;
type TaskPath = `${ChannelPath}/tasks/{task}`;
type AttemptPath = `${ProjectPath}/attempts/{attempt}`;

export type REST = {
  "GET /healthz": Response<Health>;
  "GET /api/v1/workspace": Response<Workspace>;
  "GET /api/v1/providers": Response<ProviderStatus[]>;
  "GET /api/v1/providers/candidates": Response<ProviderInstallations[]>;
  "GET /api/v1/providers/directory": Query<{ q?: string }, ProviderDirectoryEntry[]>;
  "GET /api/v1/providers/discovered": Response<DiscoveredAgent[]>;
  "POST /api/v1/providers/reprobe": Command<null, ProviderStatus[]>;
  "POST /api/v1/providers/{provider}/selection": Command<ProviderBinary, ProviderBinary>;
  "POST /api/v1/providers/{provider}/configuration": Command<ConnectionModel | Record<string, never>, ConnectionModel>;
  "GET /api/v1/installed-skills": Query<PageQuery & { q?: string }, Page<SkillSnapshot>>;
  "GET /api/v1/skills": Query<PageQuery & Partial<Scope> & { q?: string }, Page<SkillSnapshot>>;
  "GET /api/v1/skills/{skill}": Query<Partial<Scope>, SkillSnapshot>;
  "POST /api/v1/skill-drafts": Command<SkillDraftRequest, SkillDraftJob>;
  "POST /api/v1/skills": Command<SkillInput, SkillSnapshot>;
  "POST /api/v1/skill-imports/preview": Command<SkillPreviewInput, SkillPreview>;
  "POST /api/v1/skill-imports": Command<SkillImportInput, SkillImportResult>;
  "PUT /api/v1/skills/{skill}/access": Command<SkillAccessInput, SkillSnapshot>;
  "PUT /api/v1/skills/{skill}/local-watch": Command<SkillLocalWatchInput, SkillSnapshot>;
  "GET /api/v1/skills/{skill}/versions": Query<PageQuery & { project_id?: ID }, SkillVersions>;
  "POST /api/v1/skills/{skill}/rollback": Command<SkillRollbackInput, SkillSnapshot>;
  "GET /api/v1/agent-profiles": Paged<AgentProfile>;
  "POST /api/v1/agent-profiles": Command<ProfileInput, AgentProfile>;
  "PUT /api/v1/agent-profiles/{profile}": Command<ProfileInput, AgentProfile>;
  "DELETE /api/v1/agent-profiles/{profile}": Command<null, AgentProfile>;
  "GET /api/v1/bots": Paged<Bot>;
  "GET /api/v1/bots/{bot}": Response<Bot>;
  "POST /api/v1/bots": Command<BotCreation | (Partial<BotCreation> & { template_profile_id: ID }), Bot>;
  "PUT /api/v1/bots/{bot}": Command<BotInput, Bot>;
  "GET /api/v1/schedules": Paged<import("./schedules").Schedule>;
  "GET /api/v1/bots/{bot}/schedules": Paged<import("./schedules").Schedule>;
  "POST /api/v1/schedules/preview": Command<import("./schedules").SchedulePreviewInput, import("./schedules").SchedulePreview>;
  "POST /api/v1/schedules": Command<import("./schedules").ScheduleInput, import("./schedules").Schedule>;
  "GET /api/v1/schedules/{schedule}": Response<import("./schedules").Schedule>;
  "PUT /api/v1/schedules/{schedule}": Command<import("./schedules").ScheduleEdit, import("./schedules").Schedule>;
  "POST /api/v1/schedules/{schedule}/actions": Command<{ action: keyof typeof import("./schedules").scheduleActions; version: number }, import("./schedules").Schedule>;
  "GET /api/v1/schedules/{schedule}/runs": Query<PageQuery, import("./schedules").ScheduleRunPage>;
  "POST /api/v1/schedules/{schedule}/runs": Command<{ version: number }, import("./schedules").ScheduleRun>;
  "GET /api/v1/schedule-failures": Query<PageQuery & { state?: "open" | "archived" }, Page<import("./schedules").ScheduleFailure>>;
  "POST /api/v1/schedule-failures/{run}/archive": Command<Record<string, never>, import("./schedules").ScheduleFailure>;
  "GET /api/v1/me/bot-messaging": Response<BotMessagingSettings>;
  "PUT /api/v1/me/bot-messaging": Command<BotMessagingSettings, BotMessagingSettings>;
  "POST /api/v1/direct-chats/{chat}/handoffs/{handoff}": Command<{ action: "confirm" | "dismiss" }, HandoffReceipt>;
  "GET /api/v1/direct-chats/{chat}/relays/{message}": Response<import("./botRelay").Relay>;
  "POST /api/v1/direct-chats/{chat}/relays/{message}": Command<{ action: import("./botRelay").RelayDecision }, import("./botRelay").RelayReceipt>;
  "POST /api/v1/direct-chats/{chat}/relays/{message}/receipt": Command<{ action: import("./botRelay").RelayDecision }, import("./botRelay").RelayReceipt>;
  "GET /api/v1/direct-chats/{chat}/relays/{message}/files/{step}": Response<Blob>;
  "GET /api/v1/direct-chats": Paged<DirectChat>;
  "POST /api/v1/direct-chats": Command<DirectChatInput, DirectChat>;
  "POST /api/v1/direct-chats/branches": Command<BranchInput, DirectChat>;
  "GET /api/v1/direct-chats/{chat}/messages": Query<PageQuery & Pick<HistoryQuery, "message_id" | "after_sequence">, Page<Message>>;
  "POST /api/v1/direct-chats/{chat}/messages": Command<Pick<MessageInput, "content" | "attachment_ids" | "reply_to_message_id"> & { timezone?: string }, MessageResult>;
  "GET /api/v1/direct-chats/{chat}/activity": Response<DirectActivity>;
  "GET /api/v1/direct-chats/{chat}/decisions": Paged<Decision>;
  "POST /api/v1/direct-chats/{chat}/reconcile": Command<{ turn_id: ID }, DirectReconciliation>;
  "POST /api/v1/direct-chats/{chat}/read": Command<{ through_message_id: ID }, DirectChat>;
  "POST /api/v1/direct-chats/{chat}/attachments": Command<Blob, Attachment> & { query: { name: string } };
  "GET /api/v1/direct-chats/{chat}/attachments/{attachment}/content": Response<AttachmentContent>;
  "GET /api/v1/projects": Paged<Project>;
  "POST /api/v1/projects": Command<ProjectInput, Project>;
  "GET /api/v1/me/pending-decisions": Query<PageQuery & Partial<Scope> & { status?: "open" | "answered" }, Page<Decision>>;
  "POST /api/v1/me/decisions/{decision}/answer": Command<AnswerInput, Decision>;
  "GET /api/v1/me/usage": Query<import("./usage").UsageQuery, import("./usage").UsageReport> |
    Query<import("./usage").UsageSummaryQuery, import("./usage").UsageSummaryReport>;
  "GET /api/v1/me/look-around/grants": Response<import("./suggestions").InspectionGrant[]>;
  "POST /api/v1/me/look-around/grants": Command<import("./suggestions").InspectionTarget, import("./suggestions").InspectionGrant>;
  "DELETE /api/v1/me/look-around/grants/{grant}": Command<null, import("./suggestions").InspectionGrant>;
  "POST /api/v1/me/look-around/grants/{grant}/inspect": Command<Record<string, never>, import("./suggestions").Inspection>;
  "GET /api/v1/me/look-around/inspections": Query<PageQuery & { project_id?: ID }, Page<import("./suggestions").Inspection>>;
  "GET /api/v1/me/look-around/inspections/{run}": Response<import("./suggestions").InspectionReport>;
  "GET /api/v1/me/suggestions": Query<PageQuery & { project_id?: ID; status?: import("./suggestions").Suggestion["status"] }, Page<import("./suggestions").Suggestion>>;
  "GET /api/v1/me/suggestions/{suggestion}/source": Response<import("./suggestions").SuggestionSource>;
  "GET /api/v1/me/suggestions/{suggestion}/discoveries": Paged<import("./suggestions").SuggestionDiscovery>;
  "POST /api/v1/me/suggestions/{suggestion}/actions": Command<import("./suggestions").SuggestionAction, import("./suggestions").Suggestion>;
  "GET /api/v1/me/unknown-attempts": Query<PageQuery & Partial<Scope>, Page<UnknownAttempt>>;
  "GET /api/v1/me/run-targets": Query<Required<Scope>, Page<RunTarget>>;
  "GET /api/v1/me/agent-runs": Query<PageQuery & Partial<Scope> & { member_id?: ID }, Page<AgentRun>>;
  "GET /api/v1/me/agent-runs/{run}": Response<AgentRun>;
  "GET /api/v1/me/agent-runs/{run}/activity": Query<PageQuery, RunActivity>;
} & Record<`GET ${ProjectPath}`, Response<Project>>
  & Record<`GET ${ProjectPath}/repositories`, Response<ProjectRepository[]>>
  & Record<`GET ${RepositoryPath}/branch-base`, Response<BranchWorktree>>
  & Record<`POST ${ProjectPath}/repositories`, Command<ProjectRepositoryInput, ProjectRepository>>
  & Record<`PATCH ${RepositoryPath}`, Command<ProjectRepositoryUpdate, ProjectRepository>>
  & Record<`DELETE ${RepositoryPath}` | `DELETE ${RepositoryPath}/setup/trust`, Command<null, ProjectRepository>>
  & Record<`GET ${RepositoryPath}/setup`, Response<RepositorySetupPreview>>
  & Record<`PUT ${RepositoryPath}/setup/trust`, Command<RepositorySetupConfirmation, ProjectRepository>>
  & Record<`PATCH ${ProjectPath}`, Command<ScopeUpdate, Project>>
  & Record<`PATCH ${ChannelPath}`, Command<ScopeUpdate, Channel>>
  & Record<`DELETE ${ProjectPath}` | `DELETE ${ChannelPath}`, Command<ScopeDeleteInput, ScopeDeleteReceipt>>
  & Record<`GET ${ProjectPath}/changes`, Query<PageQuery & { channel_id?: ID; task_id?: ID; run_id?: ID; message_ids?: string }, Page<RunChanges>>>
  & Record<`GET ${ProjectPath}/changes/{run}/file`, Query<{ key: string; content?: "1" }, ChangeFilePage>>
  & Record<`GET ${ProjectPath}/channels`, Paged<Channel>>
  & Record<`POST ${ProjectPath}/channels`, Command<ChannelInput, Channel>>
  & Record<`GET ${ChannelPath}` | `GET ${ProjectPath}/channels/by-name/{name}`, Response<Channel>>
  & Record<`GET ${ChannelPath}/members`, Paged<Member>>
  & Record<`POST ${ChannelPath}/members` | `PATCH ${ChannelPath}/members/{member}`, Command<MemberInput | BotMemberInput, Member>>
  & Record<`DELETE ${ChannelPath}/members/{member}`, Command<null, Member>>
  & Record<`GET ${ChannelPath}/messages` | `GET ${ChannelPath}/history`, Query<HistoryQuery, Page<Message>>>
  & Record<`GET ${ChannelPath}/references`, Query<{ task_id?: ID; q?: string }, { items: MessageReference[]; partial?: boolean }>>
  & Record<`POST ${ChannelPath}/messages`, Command<MessageInput, MessageResult>>
  & Record<`POST ${ChannelPath}/messages/{message}/sync`, Command<{ task_id: ID }, TaskWorkInput>>
  & Record<`POST ${ChannelPath}/messages/{message}/reroute`, Command<RerouteMessageInput, MessageResult>>
  & Record<`GET ${ChannelPath}/dead-letters`, Query<DeadLetterQuery, Page<DeadLetter>>>
  & Record<`POST ${ChannelPath}/dead-letters/actions`, Command<DeadLetterInput, DeadLetterResult>>
  & Record<`GET ${ChannelPath}/policy`, Response<Policy>>
  & Record<`GET ${ChannelPath}/sessions`, Paged<Session>>
  & Record<`GET ${ChannelPath}/sessions/{session}/context`, Query<PageQuery, SessionContext>>
  & Record<`POST ${ChannelPath}/sessions/{session}/compact`, Command<null, Session>>
  & Record<`GET ${ChannelPath}/todos`, Paged<ChannelTodo>>
  & Record<`GET ${ChannelPath}/tasks`, Paged<Task>>
  & Record<`POST ${ChannelPath}/tasks`, Command<TaskInput, Task>>
  & Record<`POST ${ChannelPath}/subareas`, Command<SubareaInput, Task>>
  & Record<`GET ${ChannelPath}/task-graph`, Response<TaskGraph>>
  & Record<`PUT ${TaskPath}/dependencies`, Command<TaskDependencyInput, Task>>
  & Record<`POST ${TaskPath}/restore`, Command<TaskRestoreInput, Task>>
  & Record<`GET ${TaskPath}`, Response<TaskDetails>>
  & Record<`POST ${TaskPath}/pause` | `POST ${TaskPath}/resume`, Command<Record<string, never>, Task>>
  & Record<`POST ${TaskPath}/executor-switch`, Command<ExecutorSwitchInput, ExecutorSwitchReceipt>>
  & Record<`POST ${TaskPath}/cancel`, Command<{ reason?: string }, Task>>
  & Record<`GET ${TaskPath}/attempts`, Paged<Attempt>>
  & Record<`POST ${TaskPath}/attempts`, Command<AttemptInput, Attempt>>
  & Record<`GET ${TaskPath}/work-inputs`, Paged<TaskWorkInput>>
  & Record<`POST ${TaskPath}/work-inputs`, Command<WorkInput, TaskWorkInput>>
  & Record<`GET ${TaskPath}/delegations`, Paged<WorkDelegation>>
  & Record<`POST ${TaskPath}/delegations`, Command<DelegationInput, WorkDelegation>>
  & Record<`GET ${TaskPath}/reports`, Paged<WorkReport>>
  & Record<`GET ${TaskPath}/reports/{report}`, Response<WorkReport>>
  & Record<`POST ${TaskPath}/handbacks`, Command<HandbackInput, WorkReport>>
  & Record<`POST ${ChannelPath}/attachments`, Command<Blob, Attachment> & { query: { name: string } }>
  & Record<`GET ${ChannelPath}/attachments/{attachment}/content`, Response<AttachmentContent>>
  & Record<`GET ${AttemptPath}/worktree`, Query<{ start?: number; revision?: string }, WorktreePreview>>
  & Record<`GET ${AttemptPath}/worktree/file`, Query<{ revision: string; key: string; cursor?: string }, WorktreeDiffPage>>
  & Record<`GET ${AttemptPath}/worktree/patch`, Query<{ revision: string }, Blob>>
  & Record<`GET ${AttemptPath}/worktree/three-way`, Query<{ revision: string }, WorktreeThreeWayPlan>>
  & Record<`GET ${AttemptPath}/worktree/three-way/diff`, Query<{ revision: string; version: string; file: string; cursor?: string }, WorktreeDiffPage>>
  & Record<`GET ${AttemptPath}/worktree/discard`, Response<WorktreeDiscardPreview>>
  & Record<`POST ${AttemptPath}/worktree/discard`, Command<WorktreeDiscardInput, Attempt>>
  & Record<`POST ${AttemptPath}/worktree/sync`, Command<WorktreeSyncInput, WorktreeSyncResult>>
  & Record<`POST ${AttemptPath}/release-worktree`, Command<null, Attempt>>
  & Record<`POST ${AttemptPath}/apply-worktree`, Command<WorktreeApplyInput, WorktreeApplyResult>>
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

export interface DelegationInput {
  depends_on?: ID[];
  delegate_member_id: ID;
  question: string;
}

export interface TaskArtifactFile {
  path: string;
  size_bytes: number;
  sha256?: string;
}

export interface WorkDelegation extends Scope, DelegationInput {
  prerequisite_report_ids?: ID[];
  dependency_failure?: string;
  state?: "queued" | "running" | "waiting_dependencies" | "waiting_for_children" | "reported" | "failed" | "missing_handback"
    | "awaiting_reconciliation" | "suppressed";
  execution_reason?: string;
  attention_reason?: string;
  turn_id?: ID;
  artifacts?: TaskArtifactFile[];
  execution_state?: RunState;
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
  ready_for_dependents?: boolean;
  outcome?: "partial" | "blocked" | "completed";
  report: string;
}

export interface WorkReport extends Scope, HandbackInput {
  artifacts?: TaskArtifactFile[];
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

export interface ChannelTodo {
  id: ID;
  title: string;
  done: boolean;
  created_at: Timestamp;
  task_id?: ID;
  status?: TaskStatus;
}

export interface MemberTools {
  coordinate_task: Command<ToolWrite & { task_id: ID; action: "append" | "pause" | "resume"; source_message_id?: ID; correction?: string }, Task>;
  channel_todos: Command<PageQuery & { action: "list" }, Page<ChannelTodo>>
    | Command<ToolWrite & ({ action: "add"; title: string } | { action: "update"; todo_id: ID; title?: string }) & {
      task_id?: ID; done?: boolean;
    }, ChannelTodo>;
  list_members: Command<PageQuery, Page<Member>>;
  create_member: Command<ToolWrite & Pick<MemberInput, "name" | "role" | "profile_id" | "task_id">, Member>;
  send_message: Command<ToolWrite & { as_reply?: boolean; forward_question?: boolean } & Omit<MessageInput, "references" | "subarea_id" | "task_id" | "steer_turn_id" | "queue_turn_id" | "attachment_ids">, MessageResult>;
  read_attachment: Command<{ attachment_id: ID; offset?: number; length?: number }, AttachmentContent>;
  read_history: Command<PageQuery & {
    message_id?: ID; source_id?: ID; query?: string; kind?: HistoryRecord["kind"]; around?: number; offset?: number;
  }, Page<HistoryRecord>>;
  publish_run_explanation: Command<ToolWrite & { text: string }, { turn_id: ID; text: string; created_at: Timestamp }>;
  create_task: Command<ToolWrite & Pick<TaskInput, "title"> & {
    depends_on?: ID[];
    handoff?: string;
    handoff_files?: string[];
    source_message_id?: ID;
    objective_message_id?: ID;
    requirement_message_id?: ID;
    requirement_quote?: string;
    assignee_member_id?: ID;
  }, MessageResult>;
  confirm_work_input: Command<ToolWrite & { work_input_id: ID }, TaskWorkInput>;
  read_task_progress: Command<{ task_id: ID; report_id?: ID }, Pick<Task, "title" | "status" | "assignee_member_id"> & {
    task_id: ID;
    report_id?: ID;
    report_member_id?: ID;
    report_turn_id?: ID;
    report_delegation_id?: ID;
    latest_report?: string;
    outcome?: TaskStatus;
    attempt_state?: RunState;
    attempt_reason?: string;
    needs_reconciliation?: boolean;
    delegations?: WorkDelegation[];
    artifact_read_dir?: string;
    artifacts?: TaskArtifactFile[];
  }>;
  propose_task_decision: Command<ToolWrite & { task_id?: ID; question: string; facts?: string; items?: QuestionItem[]; options?: DecisionOption[]; recommended?: number }, Decision>;
  propose_memory: Command<ToolWrite & { content: string; source: string }, { candidate_id: ID; status: "pending" }>;
  delegate_work: Command<ToolWrite & DelegationInput & { task_id: ID }, WorkDelegation>;
  handback_work: Command<ToolWrite & HandbackInput & { task_id: ID; delegation_id?: ID }, WorkReport>;
  search_skills: Command<PageQuery & { query?: string }, Page<SkillSnapshot>>;
  load_skill: Command<{ snapshot_id: ID; resource?: string }, { skill: SkillSnapshot; resource?: string; content: string }>;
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
