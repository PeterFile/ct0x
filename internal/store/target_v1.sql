-- Agent Workspace Converged Target Domain Model Schema (target_v1 / user_version=100)
-- Design basis:
--   * WAL + synchronous=FULL (CLI escape hatch --sqlite-sync=full|normal) +
--     foreign_keys=1 + busy_timeout=5000 + wal_autocheckpoint=1000 + _txlock=immediate.
--   * SQL enforces structural invariants only: PKs, composite project/channel-scoped FKs, UNIQUE/CHECK constraints,
--     partial unique concurrency/handover indexes, targeted covering indexes, and single-table immutability
--     and revocation triggers.
--   * Core PRD.md invariants enforced structurally:
--       - `projects.root_path` is NOT unique; `projects.default_policy_tier` defaults to `chat_only` (Decision 2C).
--       - `channels` enforces `UNIQUE(project_id, name)` and composite FK scoping across every child entity.
--       - `channel_policies` provides versioned channel/thread policy overrides, coordinator & worker allowlist bindings.
--       - `mandates` provides immutable versioned authorization records with non-restorable revocation (`PRD.md#L221-L235`).
--       - `workspace_grants` and `artifact_read_grants` separate resource grants from mandates and directory paths.
--       - `threads`, `task_thread_links` (M:N), and `thread_state_revisions` (with explicit head & coverage position)
--         preserve cross-month handover and 200-noise isolation (`PRD.md#L32, L304, L386-L397`).
--       - `messages` (with selective `reply_to_message_id` quote columns) is separated from `deliveries` and `wakeups`.
--       - `turns` enforces at most 1 active turn per `session_id` and per `(project_id, channel_id, thread_id, member_id)`
--         via partial UNIQUE indexes, and persists `external_pid`, `external_pgid`, `external_process_started_at`,
--         and `external_boot_id` to prevent PID reuse during crash reconciliation.
--       - `skill_snapshots`, `turn_skill_bindings`, and `run_explanations` pin in-flight skill versions and store
--         immutable public run explanations.
--       - `tasks` supports `handover_pending` (Decision 3C) and terminal `cancelled` (`PRD.md#L234`);
--         `assignments` enforces a partial UNIQUE index on `task_id WHERE status = 'active'` so handover preserves history.
--       - `task_dependencies` (with optional exact ArtifactVersion pinning and human-approved rebind), `task_lineage`
--         (rejection repair & successor chains), `task_work_inputs`, and `task_constraint_impacts` preserve full
--         dependency, constraint-change, and repair provenance.
--       - `submissions`, `verifications`, and `reviews` cleanly separate submission, verification, and local-user acceptance.
--       - `project_experiences` retains inline retirement provenance and replacement artifact version links.
--       - Unknown external executions stay frozen in `unknown` with `resource_claims` held until tiered formal reconciliation.

PRAGMA user_version = 100;

-- ============================================================================
-- 1. Metadata & Top-Level Scopes
-- ============================================================================

CREATE TABLE schema_meta (
    key TEXT PRIMARY KEY NOT NULL CHECK(key <> ''),
    value TEXT NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE provider_binary_choices (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    path TEXT NOT NULL CHECK(path <> ''),
    version TEXT NOT NULL,
    content_sha256 TEXT NOT NULL CHECK(length(content_sha256) = 64 AND content_sha256 NOT GLOB '*[^0-9a-f]*')
) STRICT, WITHOUT ROWID;

CREATE TABLE provider_observations (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    observation_json TEXT NOT NULL CHECK(json_valid(observation_json) AND json_type(observation_json) = 'object')
) STRICT, WITHOUT ROWID;

CREATE TABLE provider_status_snapshots (
    id TEXT NOT NULL CHECK(id <> ''),
    path TEXT NOT NULL CHECK(path <> ''),
    version TEXT NOT NULL CHECK(version <> ''),
    transport TEXT NOT NULL CHECK(transport <> ''),
    executable_identity TEXT NOT NULL CHECK(executable_identity <> ''),
    snapshot_json TEXT NOT NULL CHECK(json_valid(snapshot_json) AND json_type(snapshot_json) = 'object'),
    PRIMARY KEY (id, path, version, transport, executable_identity)
) STRICT, WITHOUT ROWID;

CREATE TABLE workspaces (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    name TEXT NOT NULL CHECK(trim(name) <> ''),
    is_default INTEGER NOT NULL DEFAULT 0 CHECK(is_default IN (0, 1))
) STRICT, WITHOUT ROWID;

CREATE TABLE execution_nodes (
    id TEXT PRIMARY KEY NOT NULL CHECK(trim(id) <> ''),
    is_default INTEGER NOT NULL CHECK(is_default IN (0, 1))
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX idx_execution_nodes_default
    ON execution_nodes(is_default) WHERE is_default = 1;

CREATE TABLE agent_profiles (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK(trim(name) <> ''),
    role TEXT NOT NULL CHECK(trim(role) <> ''),
    provider_id TEXT NOT NULL CHECK(provider_id <> ''),
    model TEXT NOT NULL DEFAULT '',
    thinking_level TEXT NOT NULL DEFAULT '',
    skills_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(skills_json) AND json_type(skills_json) = 'array'),
    tools_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tools_json) AND json_type(tools_json) = 'array'),
    permission_requirements_json TEXT NOT NULL DEFAULT '[]'
        CHECK(json_valid(permission_requirements_json) AND json_type(permission_requirements_json) = 'array'),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    updated_at TEXT NOT NULL CHECK(updated_at <> ''),
    archived_at TEXT
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX idx_agent_profiles_active_name
    ON agent_profiles(workspace_id, name) WHERE archived_at IS NULL;

CREATE TABLE projects (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK(trim(name) <> ''),
    description TEXT NOT NULL DEFAULT '',
    -- Deliberately NOT UNIQUE: multiple distinct projects may target the exact same directory.
    root_path TEXT NOT NULL DEFAULT '',
    node_id TEXT NOT NULL,
    -- Decision 2C: default policy template is `chat_only` ("opening a folder != granting permissions").
    default_policy_tier TEXT NOT NULL DEFAULT 'chat_only'
        CHECK(default_policy_tier IN ('chat_only', 'read_only_collab', 'authorized_write')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    archived_at TEXT,
    UNIQUE(id, node_id),
    FOREIGN KEY(node_id) REFERENCES execution_nodes(id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE channels (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK(trim(name) <> ''),
    description TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    archived_at TEXT,
    UNIQUE(project_id, name),
    UNIQUE(id, project_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE channel_members (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    name TEXT NOT NULL CHECK(trim(name) <> ''),
    role TEXT NOT NULL CHECK(trim(role) <> ''),
    provider_id TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    thinking_level TEXT NOT NULL DEFAULT '',
    lifecycle TEXT NOT NULL DEFAULT 'permanent' CHECK(lifecycle IN ('permanent', 'temporary')),
    creator_id TEXT NOT NULL DEFAULT '',
    owner_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'left')),
    workspace TEXT NOT NULL DEFAULT '',
    join_kind TEXT NOT NULL DEFAULT 'manual' CHECK(join_kind IN ('manual', 'preset', 'create')),
    preset_template_id TEXT REFERENCES agent_profiles(id) ON DELETE RESTRICT,
    skills_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(skills_json) AND json_type(skills_json) = 'array'),
    tools_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tools_json) AND json_type(tools_json) = 'array'),
    thread_id TEXT,
    task_id TEXT,
    origin_message_id TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    CHECK(join_kind <> 'preset' OR preset_template_id IS NOT NULL),
    CHECK(join_kind <> 'manual' OR preset_template_id IS NULL),
    CHECK(lifecycle = 'temporary' OR (thread_id IS NULL AND task_id IS NULL)),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(origin_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;

-- Versioned channel and thread overrides of the project default policy.
CREATE TABLE channel_policies (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    -- NULL denotes channel-wide policy; non-NULL denotes thread-scoped override.
    thread_id TEXT,
    revision INTEGER NOT NULL CHECK(revision > 0),
    is_current INTEGER NOT NULL DEFAULT 1 CHECK(is_current IN (0, 1)),
    tier TEXT NOT NULL DEFAULT 'chat_only'
        CHECK(tier IN ('chat_only', 'read_only_collab', 'authorized_write')),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0, 1)),
    allow_preparation INTEGER NOT NULL DEFAULT 0 CHECK(allow_preparation IN (0, 1)),
    allow_auto_text INTEGER NOT NULL DEFAULT 0 CHECK(allow_auto_text IN (0, 1)),
    allow_workspace_changes INTEGER NOT NULL DEFAULT 0 CHECK(allow_workspace_changes IN (0, 1)),
    scope_kind TEXT NOT NULL DEFAULT '' CHECK(scope_kind IN ('', 'topic_summary')),
    investigation_scope_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(investigation_scope_json)),
    max_admissions INTEGER NOT NULL DEFAULT 4 CHECK(max_admissions BETWEEN 1 AND 100),
    max_invite_hops INTEGER NOT NULL DEFAULT 2 CHECK(max_invite_hops BETWEEN 0 AND 2),
    max_members INTEGER NOT NULL DEFAULT 20 CHECK(max_members BETWEEN 1 AND 200),
    allow_zero_member_preset INTEGER NOT NULL DEFAULT 0 CHECK(allow_zero_member_preset IN (0, 1)),
    allow_zero_member_create INTEGER NOT NULL DEFAULT 0 CHECK(allow_zero_member_create IN (0, 1)),
    preferred_profile_id TEXT REFERENCES agent_profiles(id) ON DELETE RESTRICT,
    default_provider_id TEXT NOT NULL DEFAULT '',
    default_model TEXT NOT NULL DEFAULT '',
    discussion_budget INTEGER NOT NULL DEFAULT 0 CHECK(discussion_budget BETWEEN 0 AND 20),
    coordinator_member_id TEXT,
    allowed_worker_ids_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(allowed_worker_ids_json)),
    preauthorization_message_id TEXT,
    command_source_id TEXT NOT NULL DEFAULT '',
    authorized_by TEXT NOT NULL DEFAULT 'user' CHECK(authorized_by = 'user'),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(coordinator_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(preauthorization_message_id, project_id, channel_id)
        REFERENCES messages(id, project_id, channel_id) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- 2. Explicit Resource & Artifact Grants (2 tables)
-- ============================================================================

-- Independent directory grants (PRD.md#L223-L235): separate from mandates and member workspace paths.
CREATE TABLE workspace_grants (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    member_id TEXT NOT NULL,
    root TEXT NOT NULL CHECK(root <> ''),
    resolved_root TEXT NOT NULL CHECK(resolved_root <> ''),
    resource_key TEXT NOT NULL CHECK(resource_key LIKE 'workspace:%'),
    scope TEXT NOT NULL CHECK(scope IN ('read_only', 'read_write')),
    node_id TEXT NOT NULL,
    authorized_by TEXT NOT NULL DEFAULT 'user' CHECK(authorized_by = 'user'),
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'revoked')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    revoked_at TEXT,
    revoked_by TEXT,
    CHECK((status = 'revoked') = (revoked_at IS NOT NULL)),
    FOREIGN KEY(member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(project_id, node_id) REFERENCES projects(id, node_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Explicit artifact-version read grants (cross-thread/delivery artifact disclosure never implicit).
CREATE TABLE artifact_read_grants (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    delivery_id TEXT,
    message_id TEXT,
    recipient_member_id TEXT NOT NULL,
    source_project_id TEXT NOT NULL,
    source_channel_id TEXT NOT NULL,
    artifact_id TEXT NOT NULL,
    version_id TEXT NOT NULL,
    authorized_by TEXT NOT NULL DEFAULT 'user' CHECK(authorized_by = 'user'),
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'revoked')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    revoked_at TEXT,
    CHECK((status = 'revoked') = (revoked_at IS NOT NULL)),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(delivery_id, project_id, channel_id, thread_id, recipient_member_id)
        REFERENCES deliveries(id, project_id, channel_id, thread_id, recipient_member_id) ON DELETE RESTRICT,
    FOREIGN KEY(message_id, project_id, channel_id, thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(recipient_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(version_id, artifact_id, source_project_id, source_channel_id)
        REFERENCES artifact_versions(id, artifact_id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- 3. Threads, Messaging, Skills & Execution Pipeline (10 tables)
-- ============================================================================

CREATE TABLE threads (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    topic_key TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    issue_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'open' CHECK(status IN ('open', 'closed')),
    origin_message_id TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(project_id, channel_id, topic_key),
    UNIQUE(id, project_id, channel_id),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(origin_message_id, project_id, channel_id, id)
        REFERENCES messages(id, project_id, channel_id, thread_id) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;

-- Versioned thread/task confirmed state (PRD.md#L304, L386-L397: cross-month handover & 200-noise isolation).
-- Absorbs both `thread_state_revisions` and `thread_state_heads` (via `is_head` + partial UNIQUE index).
CREATE TABLE thread_state_revisions (
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    -- Empty task_id + task_revision=0 denotes thread-level state; non-empty denotes task-scoped state.
    task_id TEXT NOT NULL DEFAULT '',
    task_revision INTEGER NOT NULL DEFAULT 0 CHECK(task_revision >= 0),
    revision INTEGER NOT NULL CHECK(revision > 0),
    is_head INTEGER NOT NULL DEFAULT 0 CHECK(is_head IN (0, 1)),
    slot INTEGER NOT NULL CHECK(slot BETWEEN 0 AND 7),
    kind TEXT NOT NULL CHECK(kind IN ('goal', 'constraint', 'confirmed_decision', 'plan')),
    content TEXT NOT NULL CHECK(length(CAST(content AS BLOB)) BETWEEN 1 AND 1024),
    source_id TEXT NOT NULL CHECK(source_id <> ''),
    source_message_id TEXT,
    source_sequence INTEGER NOT NULL CHECK(source_sequence > 0),
    confirmed_at TEXT NOT NULL CHECK(confirmed_at <> ''),
    confirmed_at_correction_tip INTEGER NOT NULL DEFAULT 0 CHECK(confirmed_at_correction_tip >= 0),
    invalidates_revision INTEGER CHECK(invalidates_revision IS NULL OR (invalidates_revision > 0 AND invalidates_revision < revision)),
    covered_through_message_id TEXT CHECK(covered_through_message_id IS NULL OR covered_through_message_id <> ''),
    covered_through_sequence INTEGER CHECK(covered_through_sequence IS NULL OR covered_through_sequence > 0),
    PRIMARY KEY(project_id, channel_id, thread_id, task_id, task_revision, revision),
    CHECK((task_id = '' AND task_revision = 0) OR (task_id <> '' AND task_revision > 0)),
    CHECK((covered_through_message_id IS NULL) = (covered_through_sequence IS NULL)),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_sequence) REFERENCES messages(sequence) ON DELETE RESTRICT,
    FOREIGN KEY(covered_through_message_id, project_id, channel_id, thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(covered_through_sequence) REFERENCES messages(sequence) ON DELETE RESTRICT,
    FOREIGN KEY(project_id, channel_id, thread_id, task_id, task_revision, invalidates_revision)
        REFERENCES thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, revision) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Message persistence and visibility (independent from delivery acknowledgements and model wakeups).
-- Includes inline selective quote/reply columns (PRD.md#L160-L164) and command source provenance.
CREATE TABLE messages (
    sequence INTEGER NOT NULL UNIQUE CHECK(sequence > 0),
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    sender_id TEXT NOT NULL CHECK(sender_id <> ''),
    source_kind TEXT NOT NULL DEFAULT 'unknown'
        CHECK(source_kind IN ('local_user_chat', 'local_user_policy', 'member', 'platform', 'unknown')),
    command_source_id TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL,
    reply_to_message_id TEXT CHECK(reply_to_message_id IS NULL OR reply_to_message_id <> id),
    quote_excerpt TEXT NOT NULL DEFAULT '',
    quoted_source_kind TEXT NOT NULL DEFAULT ''
        CHECK(quoted_source_kind IN ('', 'local_user_chat', 'local_user_policy', 'member', 'platform', 'unknown')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    UNIQUE(id, project_id, channel_id, thread_id),
    CHECK(reply_to_message_id IS NOT NULL OR (quote_excerpt = '' AND quoted_source_kind = '')),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(reply_to_message_id, project_id, channel_id)
        REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT;

-- Delivery persistence & recipient acknowledgements (separate from message visibility and wakeups).
CREATE TABLE deliveries (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    recipient_member_id TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'queued' CHECK(state IN ('queued', 'accepted', 'failed')),
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    acked_at TEXT,
    UNIQUE(message_id, recipient_member_id),
    UNIQUE(id, project_id, channel_id, thread_id, recipient_member_id),
    FOREIGN KEY(message_id, project_id, channel_id, thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(recipient_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Model wakeups (separate from message visibility and delivery persistence).
CREATE TABLE wakeups (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    delivery_id TEXT NOT NULL UNIQUE,
    member_id TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT 'delivery',
    task_id TEXT,
    assignment_id TEXT,
    attempt_id TEXT,
    use_worktree INTEGER NOT NULL DEFAULT 0 CHECK(use_worktree IN (0, 1)),
    worktree_base_commit TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending', 'claimed', 'settled', 'suppressed')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    updated_at TEXT NOT NULL CHECK(updated_at <> ''),
    UNIQUE(id, project_id, channel_id, thread_id, member_id),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignment_id, project_id, channel_id) REFERENCES assignments(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(attempt_id, project_id, channel_id) REFERENCES attempts(id, project_id, channel_id) DEFERRABLE INITIALLY DEFERRED,
    FOREIGN KEY(delivery_id, project_id, channel_id, thread_id, member_id)
        REFERENCES deliveries(id, project_id, channel_id, thread_id, recipient_member_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Native provider sessions bound to project/channel/thread/member.
CREATE TABLE sessions (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    member_id TEXT NOT NULL,
    provider_id TEXT NOT NULL DEFAULT '',
    native_session_id TEXT NOT NULL DEFAULT '',
    purpose TEXT NOT NULL DEFAULT 'unknown' CHECK(purpose IN ('unknown', 'generic', 'chat_intake/v1', 'coordinator', 'worker')),
    profile_sha256 TEXT,
    binding_json TEXT CHECK(binding_json IS NULL OR json_valid(binding_json)),
    native_ref_json TEXT CHECK(native_ref_json IS NULL OR json_valid(native_ref_json)),
    resumed_from_session_id TEXT,
    delivered_through_sequence INTEGER NOT NULL DEFAULT 0 CHECK(delivered_through_sequence >= 0),
    context_revision TEXT NOT NULL DEFAULT '',
    compaction_state TEXT NOT NULL DEFAULT 'idle'
        CHECK(compaction_state IN ('idle', 'requested', 'completed', 'failed', 'replaced')),
    compacted_through_sequence INTEGER CHECK(compacted_through_sequence > 0),
    compacted_through_message_id TEXT,
    compaction_summary_json TEXT CHECK(compaction_summary_json IS NULL OR json_valid(compaction_summary_json)),
    compaction_requested_at TEXT,
    compaction_completed_at TEXT,
    compaction_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    updated_at TEXT NOT NULL CHECK(updated_at <> ''),
    UNIQUE(id, project_id, channel_id, thread_id, member_id),
    CHECK(resumed_from_session_id IS NULL OR resumed_from_session_id <> id),
    CHECK((compacted_through_sequence IS NULL) = (compacted_through_message_id IS NULL)),
    CHECK(compaction_summary_json IS NULL OR compacted_through_sequence IS NOT NULL),
    CHECK(compaction_state NOT IN ('completed', 'replaced') OR compaction_completed_at IS NOT NULL),
    FOREIGN KEY(resumed_from_session_id, project_id, channel_id, thread_id, member_id)
        REFERENCES sessions(id, project_id, channel_id, thread_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(compacted_through_message_id, project_id, channel_id)
        REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Content-addressed Skill snapshots (PRD.md#L321, L338: immutable version/hash pinned per in-flight turn).
CREATE TABLE skill_snapshots (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT REFERENCES projects(id) ON DELETE RESTRICT,
    channel_id TEXT,
    name TEXT NOT NULL CHECK(trim(name) <> ''),
    source_kind TEXT NOT NULL CHECK(source_kind IN ('builtin', 'user', 'native', 'project_draft')),
    source_uri TEXT NOT NULL DEFAULT '',
    content_sha256 TEXT NOT NULL CHECK(length(content_sha256) = 64 AND content_sha256 NOT GLOB '*[^0-9a-f]*'),
    metadata_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(metadata_json)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(source_kind, source_uri, content_sha256),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Execution turns (active states hold concurrency slots and resource claims; unknown freezes until formal reconciliation).
-- Includes process group & boot/start identity fields to defend against OS PID reuse.
CREATE TABLE turns (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    delivery_id TEXT NOT NULL,
    wakeup_id TEXT NOT NULL,
    session_id TEXT,
    member_id TEXT NOT NULL,
    claim_token TEXT NOT NULL CHECK(claim_token <> ''),
    state TEXT NOT NULL CHECK(state IN (
        'starting', 'running', 'cancel_requested', 'unknown',
        'not_started', 'succeeded', 'failed', 'aborted', 'truncated',
        'failed_reconciled', 'aborted_after_crash'
    )),
    native_session_id TEXT NOT NULL DEFAULT '',
    external_pid INTEGER NOT NULL DEFAULT 0 CHECK(external_pid >= 0),
    external_pgid INTEGER NOT NULL DEFAULT 0 CHECK(external_pgid >= 0),
    external_process_started_at TEXT NOT NULL DEFAULT '',
    external_boot_id TEXT NOT NULL DEFAULT '',
    accepted_at TEXT,
    cancel_requested_at TEXT,
    candidate_text TEXT NOT NULL DEFAULT '',
    candidate_terminal TEXT NOT NULL DEFAULT '' CHECK(candidate_terminal IN ('', 'succeeded', 'failed', 'aborted', 'truncated')),
    reply_message_id TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    -- usage and first_call_usage hold input_tokens, cache_read_tokens, and output_tokens when observed.
    receipt_json TEXT NOT NULL DEFAULT '' CHECK(receipt_json = '' OR (json_valid(receipt_json) AND json_type(receipt_json) = 'object')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    updated_at TEXT NOT NULL CHECK(updated_at <> ''),
    UNIQUE(id, project_id, channel_id),
    UNIQUE(id, project_id, channel_id, member_id),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(delivery_id, project_id, channel_id, thread_id, member_id)
        REFERENCES deliveries(id, project_id, channel_id, thread_id, recipient_member_id) ON DELETE RESTRICT,
    FOREIGN KEY(wakeup_id, project_id, channel_id, thread_id, member_id)
        REFERENCES wakeups(id, project_id, channel_id, thread_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(session_id, project_id, channel_id, thread_id, member_id)
        REFERENCES sessions(id, project_id, channel_id, thread_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Pins exact Skill snapshot versions loaded by an in-flight turn (PRD.md#L338).
CREATE TABLE turn_skill_bindings (
    turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE RESTRICT,
    skill_snapshot_id TEXT NOT NULL REFERENCES skill_snapshots(id) ON DELETE RESTRICT,
    loaded_at TEXT NOT NULL CHECK(loaded_at <> ''),
    PRIMARY KEY(turn_id, skill_snapshot_id)
) STRICT, WITHOUT ROWID;

-- Immutable public run explanation published via MCP `publish_run_explanation` (replaces `agent_run_explanations`).
CREATE TABLE run_explanations (
    turn_id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    member_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL CHECK(length(CAST(idempotency_key AS BLOB)) BETWEEN 1 AND 128),
    text TEXT NOT NULL CHECK(length(CAST(text AS BLOB)) BETWEEN 1 AND 1024 AND instr(text, char(0)) = 0),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(project_id, channel_id, member_id, idempotency_key),
    FOREIGN KEY(turn_id, project_id, channel_id, member_id)
        REFERENCES turns(id, project_id, channel_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(thread_id, project_id, channel_id)
        REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- 4. Tasks, Mandates, Dependencies, Lineage & Collaboration (12 tables)
-- ============================================================================

CREATE TABLE tasks (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    title TEXT NOT NULL CHECK(trim(title) <> ''),
    description TEXT NOT NULL DEFAULT '',
    acceptance TEXT NOT NULL CHECK(trim(acceptance) <> ''),
    kind TEXT NOT NULL DEFAULT 'general' CHECK(kind IN ('general', 'coding')),
    verification_required INTEGER NOT NULL DEFAULT 0 CHECK(verification_required IN (0, 1)),
    workspace_write INTEGER NOT NULL DEFAULT 0 CHECK(workspace_write IN (0, 1)),
    assignee_member_id TEXT,
    -- Includes `handover_pending` (Decision 3C) and terminal `cancelled` (PRD.md#L234 & Decision 3C).
    status TEXT NOT NULL DEFAULT 'open'
        CHECK(status IN ('open', 'handover_pending', 'submitted', 'accepted', 'cancelled')),
    revision INTEGER NOT NULL DEFAULT 1 CHECK(revision > 0),
    active_attempt_id TEXT,
    current_submission_id TEXT,
    cancelled_at TEXT,
    cancel_reason TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    CHECK((status = 'open' AND current_submission_id IS NULL AND cancelled_at IS NULL)
       OR (status = 'handover_pending' AND cancelled_at IS NULL)
       OR (status = 'submitted' AND active_attempt_id IS NOT NULL AND current_submission_id IS NOT NULL AND cancelled_at IS NULL)
       OR (status = 'accepted' AND active_attempt_id IS NULL AND current_submission_id IS NOT NULL AND cancelled_at IS NULL)
       OR (status = 'cancelled' AND cancelled_at IS NOT NULL)),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignee_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(active_attempt_id, id, project_id, channel_id, revision)
        REFERENCES attempts(id, task_id, project_id, channel_id, task_revision) DEFERRABLE INITIALLY DEFERRED,
    FOREIGN KEY(current_submission_id, id, project_id, channel_id, revision)
        REFERENCES submissions(id, task_id, project_id, channel_id, task_revision) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;

-- True many-to-many association between Threads and Tasks (PRD.md#L32).
CREATE TABLE task_thread_links (
    task_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    link_kind TEXT NOT NULL DEFAULT 'origin' CHECK(link_kind IN ('origin', 'followup', 'reference')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    PRIMARY KEY(task_id, thread_id),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Immutable versioned authorization record (PRD.md#L221-L235), absorbing `routing_decisions` & `task_coordination`.
-- Manual stop sets status='revoked'; single-table triggers forbid deleting or un-revoking a mandate.
CREATE TABLE mandates (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision_at_admission INTEGER NOT NULL CHECK(task_revision_at_admission > 0),
    authority_generation INTEGER NOT NULL DEFAULT 1 CHECK(authority_generation > 0),
    routing_decision_id TEXT NOT NULL DEFAULT '',
    routing_kind TEXT NOT NULL DEFAULT 'create_new' CHECK(routing_kind IN ('create_new', 'link_existing')),
    routing_reason TEXT NOT NULL DEFAULT '',
    origin_trigger_id TEXT NOT NULL DEFAULT '',
    origin_message_id TEXT,
    authority_kind TEXT NOT NULL DEFAULT 'local_user_explicit'
        CHECK(authority_kind IN ('local_user_explicit', 'project_policy_preauth', 'review_repair')),
    authorized_by TEXT NOT NULL DEFAULT 'user' CHECK(authorized_by = 'user'),
    strength TEXT NOT NULL DEFAULT 'explicit' CHECK(strength IN ('explicit', 'preauthorized')),
    policy_revision TEXT NOT NULL CHECK(policy_revision <> ''),
    objective TEXT NOT NULL CHECK(trim(objective) <> ''),
    description TEXT NOT NULL DEFAULT '',
    acceptance TEXT NOT NULL CHECK(trim(acceptance) <> ''),
    assignee_member_id TEXT,
    dependency_ids_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(dependency_ids_json)),
    grant_ids_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(grant_ids_json) AND json_type(grant_ids_json) = 'array'),
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'revoked', 'superseded')),
    revoked_at TEXT,
    revoked_by TEXT,
    revoke_reason TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    UNIQUE(id, task_id, project_id, channel_id),
    CHECK((status = 'revoked') = (revoked_at IS NOT NULL)),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(origin_message_id, project_id, channel_id, thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignee_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Task dependency DAG + exact ArtifactVersion pinning + human-approved downstream rebind (PRD.md#L230, L236).
CREATE TABLE task_dependencies (
    task_id TEXT NOT NULL,
    dependency_task_id TEXT NOT NULL CHECK(task_id <> dependency_task_id),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    source_project_id TEXT NOT NULL,
    source_channel_id TEXT NOT NULL,
    cross_scope_authorized_by TEXT,
    ready_when TEXT NOT NULL DEFAULT 'accepted' CHECK(ready_when IN ('submitted', 'verified', 'accepted')),
    pinned_dependency_revision INTEGER CHECK(pinned_dependency_revision IS NULL OR pinned_dependency_revision > 0),
    pinned_submission_id TEXT,
    pinned_artifact_id TEXT,
    pinned_version_id TEXT,
    rebound_from_version_id TEXT,
    rebound_by TEXT,
    rebound_at TEXT,
    rebind_decision_id TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    PRIMARY KEY(task_id, dependency_task_id),
    CHECK((pinned_submission_id IS NULL) = (pinned_dependency_revision IS NULL)),
    CHECK((pinned_artifact_id IS NULL) = (pinned_version_id IS NULL)),
    CHECK(pinned_artifact_id IS NULL OR pinned_submission_id IS NOT NULL),
    CHECK(CASE WHEN source_project_id = project_id AND source_channel_id = channel_id THEN cross_scope_authorized_by IS NULL
        ELSE cross_scope_authorized_by IS 'user' AND pinned_version_id IS NOT NULL END),
    CHECK((rebound_from_version_id IS NULL AND rebound_by IS NULL AND rebound_at IS NULL AND rebind_decision_id IS NULL)
       OR (pinned_submission_id IS NOT NULL AND rebound_by IS 'user' AND rebound_at IS NOT NULL)),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(dependency_task_id, source_project_id, source_channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(pinned_submission_id, dependency_task_id, source_project_id, source_channel_id, pinned_dependency_revision)
        REFERENCES submissions(id, task_id, project_id, channel_id, task_revision) ON DELETE RESTRICT,
    FOREIGN KEY(pinned_submission_id, pinned_artifact_id, pinned_version_id)
        REFERENCES submission_artifacts(submission_id, artifact_id, version_id) ON DELETE RESTRICT,
    FOREIGN KEY(rebound_from_version_id, source_project_id, source_channel_id)
        REFERENCES artifact_versions(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(rebind_decision_id, project_id, channel_id)
        REFERENCES decisions(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TRIGGER task_dependencies_rebind_requires_user BEFORE UPDATE ON task_dependencies
WHEN NEW.task_id <> OLD.task_id OR NEW.project_id <> OLD.project_id OR NEW.channel_id <> OLD.channel_id
  OR NEW.source_project_id <> OLD.source_project_id OR NEW.source_channel_id <> OLD.source_channel_id
  OR NEW.cross_scope_authorized_by IS NOT OLD.cross_scope_authorized_by
  OR NEW.ready_when <> OLD.ready_when OR NEW.created_at <> OLD.created_at
  OR (OLD.pinned_submission_id IS NULL AND NEW.dependency_task_id <> OLD.dependency_task_id)
  OR (OLD.pinned_submission_id IS NOT NULL AND (
      NEW.pinned_dependency_revision IS NOT OLD.pinned_dependency_revision
      OR NEW.pinned_submission_id IS NOT OLD.pinned_submission_id
      OR NEW.pinned_artifact_id IS NOT OLD.pinned_artifact_id
      OR NEW.pinned_version_id IS NOT OLD.pinned_version_id
      OR NEW.dependency_task_id <> OLD.dependency_task_id
  ) AND (NEW.rebound_by IS NOT 'user' OR NEW.rebound_at IS OLD.rebound_at
         OR NEW.rebound_from_version_id IS NOT OLD.pinned_version_id))
BEGIN SELECT RAISE(ABORT, 'task dependency pins require a local-user rebind'); END;

-- Repair and successor task provenance (absorbs `chat_repair_links`, `chat_repair_artifact_versions`, `task_successors`).
CREATE TABLE task_lineage (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('repair', 'successor')),
    child_task_id TEXT NOT NULL UNIQUE,
    parent_task_id TEXT NOT NULL CHECK(parent_task_id <> child_task_id),
    parent_task_revision INTEGER NOT NULL CHECK(parent_task_revision > 0),
    parent_submission_id TEXT NOT NULL,
    parent_review_id TEXT NOT NULL,
    parent_mandate_id TEXT NOT NULL,
    child_mandate_id TEXT NOT NULL,
    authorization_kind TEXT NOT NULL DEFAULT 'review_request'
        CHECK(authorization_kind IN ('review_request', 'original_agreement', 'chat_request', 'successor_continuation')),
    authorization_source_kind TEXT NOT NULL DEFAULT 'local_user_review'
        CHECK(authorization_source_kind IN ('local_user_review', 'local_user_chat', 'local_user_policy')),
    authorization_source_id TEXT NOT NULL DEFAULT '',
    authorization_message_id TEXT,
    policy_revision INTEGER NOT NULL DEFAULT 1 CHECK(policy_revision > 0),
    parent_artifact_versions_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(parent_artifact_versions_json)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(child_task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(parent_task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(parent_submission_id, project_id, channel_id) REFERENCES submissions(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(parent_review_id, project_id, channel_id) REFERENCES reviews(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(parent_mandate_id, parent_task_id, project_id, channel_id)
        REFERENCES mandates(id, task_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(child_mandate_id, child_task_id, project_id, channel_id)
        REFERENCES mandates(id, task_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(authorization_message_id, project_id, channel_id, thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Assignment history: partial UNIQUE index enforces at most 1 `active` assignment per task,
-- enabling historical preservation when a temporary member leaves and a successor takes over.
CREATE TABLE assignments (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    mandate_id TEXT,
    worker_member_id TEXT NOT NULL,
    request_id TEXT NOT NULL DEFAULT '',
    decision_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'completed', 'cancelled')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    ended_at TEXT,
    UNIQUE(id, project_id, channel_id),
    UNIQUE(id, task_id, project_id, channel_id, worker_member_id),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(mandate_id, task_id, project_id, channel_id)
        REFERENCES mandates(id, task_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(worker_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE attempts (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    assignment_id TEXT,
    actor_id TEXT NOT NULL CHECK(trim(actor_id) <> ''),
    turn_id TEXT,
    state TEXT NOT NULL CHECK(state IN (
        'starting', 'running', 'cancel_requested', 'unknown',
        'not_started', 'succeeded', 'failed', 'aborted', 'truncated',
        'failed_reconciled', 'aborted_after_crash'
    )),
    cancel_requested_at TEXT,
    worktree_path TEXT,
    worktree_base_commit TEXT,
    worktree_state TEXT CHECK(worktree_state IN ('active', 'released')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    updated_at TEXT NOT NULL CHECK(updated_at <> ''),
    CHECK(actor_id = 'user' OR turn_id IS NOT NULL),
    CHECK((worktree_path IS NULL) = (worktree_base_commit IS NULL) AND (worktree_path IS NULL) = (worktree_state IS NULL)),
    UNIQUE(id, project_id, channel_id),
    UNIQUE(id, task_id, project_id, channel_id, task_revision),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignment_id, project_id, channel_id) REFERENCES assignments(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(turn_id, project_id, channel_id) REFERENCES turns(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Converged task work inputs + consumption + return receipts
-- (absorbs `task_work_inputs`, `task_work_input_consumptions`, `task_work_input_returns`).
CREATE TABLE task_work_inputs (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    source_id TEXT NOT NULL UNIQUE CHECK(source_id <> ''),
    source_message_id TEXT,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    mandate_id TEXT NOT NULL,
    assignment_id TEXT NOT NULL,
    worker_member_id TEXT NOT NULL,
    before_revision INTEGER NOT NULL DEFAULT 0 CHECK(before_revision >= 0),
    before_constraint TEXT NOT NULL DEFAULT '' CHECK(length(CAST(before_constraint AS BLOB)) <= 2048),
    after_revision INTEGER NOT NULL DEFAULT 0 CHECK(after_revision >= 0),
    after_constraint TEXT NOT NULL DEFAULT '' CHECK(length(CAST(after_constraint AS BLOB)) <= 2048),
    content TEXT NOT NULL CHECK(length(CAST(content AS BLOB)) BETWEEN 1 AND 8192 AND instr(content, char(0)) = 0),
    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'consumed', 'returned')),
    consumed_turn_id TEXT,
    consumed_attempt_id TEXT,
    consumed_at TEXT,
    returned_turn_id TEXT,
    returned_attempt_id TEXT,
    returned_by_member_id TEXT,
    return_reason TEXT NOT NULL DEFAULT '' CHECK(length(CAST(return_reason AS BLOB)) <= 2048),
    return_question TEXT NOT NULL DEFAULT '' CHECK(length(CAST(return_question AS BLOB)) <= 2048),
    return_notice_message_id TEXT UNIQUE,
    return_disposition TEXT NOT NULL DEFAULT ''
        CHECK(return_disposition IN ('', 'separate_authorization_required', 'original_authorization_unavailable')),
    return_policy_revision INTEGER NOT NULL DEFAULT 0 CHECK(return_policy_revision >= 0),
    return_policy_source_id TEXT NOT NULL DEFAULT '',
    returned_at TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    CHECK((before_revision = 0) = (before_constraint = '') AND (after_revision = 0) = (after_constraint = '')),
    CHECK((after_revision = before_revision AND after_constraint = before_constraint) OR after_revision = before_revision + 1),
    CHECK((status = 'pending' AND consumed_at IS NULL AND returned_at IS NULL)
       OR (status = 'consumed' AND consumed_turn_id IS NOT NULL AND consumed_attempt_id IS NOT NULL AND consumed_at IS NOT NULL AND returned_at IS NULL)
       OR (status = 'returned' AND returned_turn_id IS NOT NULL AND returned_attempt_id IS NOT NULL AND returned_by_member_id IS NOT NULL AND return_reason <> '' AND return_notice_message_id IS NOT NULL AND return_disposition <> '' AND returned_at IS NOT NULL AND consumed_at IS NULL)),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(mandate_id, task_id, project_id, channel_id) REFERENCES mandates(id, task_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignment_id, task_id, project_id, channel_id, worker_member_id)
        REFERENCES assignments(id, task_id, project_id, channel_id, worker_member_id) ON DELETE RESTRICT,
    FOREIGN KEY(consumed_turn_id, project_id, channel_id) REFERENCES turns(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(consumed_attempt_id, project_id, channel_id) REFERENCES attempts(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(returned_turn_id, project_id, channel_id) REFERENCES turns(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(returned_attempt_id, project_id, channel_id) REFERENCES attempts(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(returned_by_member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(return_notice_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Tracks mid-flight constraint change impacts, stale submissions/pinned dependencies, and confirmation receipts.
CREATE TABLE task_constraint_impacts (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    input_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    source_task_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    kind TEXT NOT NULL CHECK(kind IN (
        'constraint_confirmed', 'work_input_returned', 'stale_delegation',
        'stale_work_report', 'stale_submission', 'stale_pinned_dependency', 'cancel_requested'
    )),
    ref_id TEXT NOT NULL,
    notice_message_id TEXT UNIQUE,
    pin_review_id TEXT,
    affected_submission_id TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(input_id, kind, task_id, ref_id),
    CHECK((kind = 'constraint_confirmed') = (notice_message_id IS NOT NULL)),
    CHECK(kind = 'stale_pinned_dependency' OR (pin_review_id IS NULL AND affected_submission_id IS NULL)),
    FOREIGN KEY(input_id, project_id, channel_id) REFERENCES task_work_inputs(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(notice_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(pin_review_id, project_id, channel_id) REFERENCES reviews(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(affected_submission_id, project_id, channel_id) REFERENCES submissions(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Task submission is distinct from verification and review acceptance.
CREATE TABLE submissions (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    attempt_id TEXT NOT NULL UNIQUE,
    summary TEXT NOT NULL CHECK(trim(summary) <> ''),
    submitted_by TEXT NOT NULL CHECK(trim(submitted_by) <> ''),
    notice_message_id TEXT UNIQUE,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    UNIQUE(id, task_id, project_id, channel_id, task_revision),
    FOREIGN KEY(attempt_id, task_id, project_id, channel_id, task_revision)
        REFERENCES attempts(id, task_id, project_id, channel_id, task_revision) ON DELETE RESTRICT,
    FOREIGN KEY(notice_message_id, project_id, channel_id)
        REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE verifications (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    submission_id TEXT NOT NULL,
    verifier_id TEXT NOT NULL CHECK(trim(verifier_id) <> ''),
    kind TEXT NOT NULL CHECK(trim(kind) <> ''),
    outcome TEXT NOT NULL CHECK(outcome IN ('pending', 'passed', 'failed', 'inconclusive')),
    evidence_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(evidence_json)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(submission_id, project_id, channel_id) REFERENCES submissions(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE reviews (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    submission_id TEXT NOT NULL UNIQUE,
    outcome TEXT NOT NULL CHECK(outcome IN ('accepted', 'rejected')),
    reviewed_by TEXT NOT NULL CHECK(trim(reviewed_by) <> ''),
    reason TEXT NOT NULL DEFAULT '',
    notice_message_id TEXT UNIQUE,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    FOREIGN KEY(submission_id, task_id, project_id, channel_id, task_revision)
        REFERENCES submissions(id, task_id, project_id, channel_id, task_revision) ON DELETE RESTRICT,
    FOREIGN KEY(notice_message_id, project_id, channel_id)
        REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- 5. Artifacts & Pending User Decisions (4 tables)
-- ============================================================================

CREATE TABLE artifacts (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    name TEXT NOT NULL CHECK(trim(name) <> ''),
    current_version_id TEXT NOT NULL CHECK(current_version_id <> ''),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(current_version_id, id, project_id, channel_id)
        REFERENCES artifact_versions(id, artifact_id, project_id, channel_id) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;

-- Includes optional `source_operation_id` and `publication_idempotency_key` absorbing `worker_artifact_publications`.
CREATE TABLE artifact_versions (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    artifact_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    source_task_id TEXT,
    source_operation_id TEXT,
    publication_idempotency_key TEXT NOT NULL DEFAULT '',
    author_id TEXT NOT NULL CHECK(trim(author_id) <> ''),
    blob_hash TEXT NOT NULL CHECK(length(blob_hash) = 64 AND blob_hash NOT GLOB '*[^0-9a-f]*'),
    size INTEGER NOT NULL CHECK(size >= 0),
    expected_version_id TEXT CHECK(expected_version_id IS NULL OR expected_version_id <> id),
    observed_version_id TEXT CHECK(observed_version_id IS NULL OR observed_version_id <> id),
    applied INTEGER NOT NULL CHECK(applied IN (0, 1)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(id, project_id, channel_id),
    UNIQUE(id, artifact_id, project_id, channel_id),
    CHECK((applied = 1 AND expected_version_id IS observed_version_id)
       OR (applied = 0 AND expected_version_id IS NOT NULL AND observed_version_id IS NOT NULL AND expected_version_id <> observed_version_id)),
    FOREIGN KEY(artifact_id, project_id, channel_id) REFERENCES artifacts(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_operation_id, project_id, channel_id) REFERENCES workspace_operations(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(expected_version_id, artifact_id, project_id, channel_id)
        REFERENCES artifact_versions(id, artifact_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(observed_version_id, artifact_id, project_id, channel_id)
        REFERENCES artifact_versions(id, artifact_id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE submission_artifacts (
    submission_id TEXT NOT NULL,
    artifact_id TEXT NOT NULL,
    version_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    PRIMARY KEY(submission_id, artifact_id, version_id),
    FOREIGN KEY(submission_id, project_id, channel_id) REFERENCES submissions(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(version_id, artifact_id, project_id, channel_id)
        REFERENCES artifact_versions(id, artifact_id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Pending questions / user decisions (includes `kind = 'handover'` for Decision 3C temporary-member handover).
CREATE TABLE decisions (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    task_id TEXT,
    task_revision INTEGER CHECK(task_revision IS NULL OR task_revision > 0),
    assignment_id TEXT,
    mandate_id TEXT,
    authority_generation INTEGER CHECK(authority_generation IS NULL OR authority_generation > 0),
    owner_member_id TEXT,
    kind TEXT NOT NULL CHECK(kind IN ('decision', 'authorization', 'unblock', 'clarification', 'handover')),
    relay TEXT NOT NULL CHECK(relay IN ('task_owner', 'origin_thread')),
    recipient_id TEXT NOT NULL CHECK(recipient_id = 'user'),
    source_message_id TEXT NOT NULL,
    version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
    question_json TEXT NOT NULL CHECK(json_valid(question_json)),
    version_history_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(version_history_json) AND json_type(version_history_json) = 'array'),
    author_member_id TEXT NOT NULL,
    author_turn_id TEXT,
    expires_at TEXT CHECK(expires_at IS NULL OR expires_at > created_at),
    status TEXT NOT NULL DEFAULT 'open' CHECK(status IN ('open', 'answered', 'withdrawn')),
    answer_id TEXT UNIQUE,
    answer_actor_id TEXT,
    answer_text TEXT,
    answer_option_index INTEGER,
    answer_reply_message_id TEXT UNIQUE,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    answered_at TEXT,
    withdrawn_at TEXT,
    UNIQUE(id, project_id, channel_id),
    CHECK(kind = 'handover' OR author_member_id IN ('platform', 'user') OR author_turn_id IS NOT NULL),
    CHECK((status = 'open' AND answer_id IS NULL AND answer_actor_id IS NULL AND answer_text IS NULL AND answer_option_index IS NULL AND answer_reply_message_id IS NULL AND answered_at IS NULL AND withdrawn_at IS NULL)
       OR (status = 'answered' AND answer_id IS NOT NULL AND answer_actor_id IS NOT NULL AND answer_reply_message_id IS NOT NULL AND answered_at IS NOT NULL AND withdrawn_at IS NULL)
       OR (status = 'withdrawn' AND answer_id IS NULL AND answer_actor_id IS NULL AND answer_text IS NULL AND answer_option_index IS NULL AND answer_reply_message_id IS NULL AND answered_at IS NULL AND withdrawn_at IS NOT NULL)),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignment_id, project_id, channel_id) REFERENCES assignments(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(mandate_id, task_id, project_id, channel_id) REFERENCES mandates(id, task_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(owner_member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(author_turn_id, project_id, channel_id) REFERENCES turns(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(answer_reply_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE decision_reporters (
    decision_id TEXT NOT NULL REFERENCES decisions(id) ON DELETE RESTRICT,
    decision_version INTEGER NOT NULL CHECK(decision_version > 0),
    member_id TEXT NOT NULL REFERENCES channel_members(id) ON DELETE RESTRICT,
    turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE RESTRICT,
    source_message_id TEXT NOT NULL UNIQUE REFERENCES messages(id) ON DELETE RESTRICT,
    superseded_version INTEGER CHECK(superseded_version > decision_version),
    PRIMARY KEY(decision_id, decision_version, member_id)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX idx_decision_reporters_current ON decision_reporters(decision_id, member_id)
    WHERE superseded_version IS NULL;

CREATE TRIGGER decision_reporters_supersede AFTER UPDATE OF question_json ON decisions
    WHEN OLD.question_json <> NEW.question_json
BEGIN
    UPDATE decision_reporters SET superseded_version=NEW.version WHERE decision_id=NEW.id AND superseded_version IS NULL;
END;

-- ============================================================================
-- 6. Resource Locking, Workspace Writes, Experiences, Idempotency & Audit (5 tables)
-- ============================================================================

-- Exclusive execution resource locks (held across active & unknown states; released only on terminal receipt or formal reconciliation).
CREATE TABLE resource_claims (
    node_id TEXT NOT NULL,
    resource_key TEXT NOT NULL CHECK(resource_key <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    attempt_id TEXT,
    holder_member_id TEXT NOT NULL,
    acquired_at TEXT NOT NULL CHECK(acquired_at <> ''),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(turn_id, project_id, channel_id) REFERENCES turns(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(attempt_id, project_id, channel_id) REFERENCES attempts(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(holder_member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    PRIMARY KEY(node_id, resource_key),
    FOREIGN KEY(project_id, node_id) REFERENCES projects(id, node_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

-- Converged workspace write operations + terminal/unknown receipts.
CREATE TABLE workspace_operations (
    sequence INTEGER NOT NULL UNIQUE CHECK(sequence > 0),
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    assignment_id TEXT NOT NULL,
    attempt_id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    member_id TEXT NOT NULL,
    resource_key TEXT NOT NULL CHECK(resource_key LIKE 'workspace:%'),
    idempotency_key TEXT NOT NULL CHECK(idempotency_key <> ''),
    relative_path TEXT NOT NULL CHECK(relative_path <> ''),
    kind TEXT NOT NULL CHECK(kind IN ('create', 'replace', 'delete', 'rename')),
    expected_hash TEXT NOT NULL DEFAULT '',
    after_hash TEXT NOT NULL CHECK((kind = 'delete' AND after_hash = '' AND after_size = 0)
        OR (kind <> 'delete' AND length(after_hash) = 64 AND after_hash NOT GLOB '*[^0-9a-f]*')),
    after_size INTEGER NOT NULL CHECK(after_size >= 0),
    preimage_exists INTEGER NOT NULL CHECK(preimage_exists IN (0, 1)),
    preimage_hash TEXT NOT NULL DEFAULT '',
    preimage_size INTEGER NOT NULL CHECK(preimage_size >= 0),
    outcome TEXT NOT NULL DEFAULT 'pending' CHECK(outcome IN ('pending', 'unchanged', 'done', 'unknown', 'applied_sync_error')),
    observed_hash TEXT NOT NULL DEFAULT '',
    observed_size INTEGER NOT NULL DEFAULT 0 CHECK(observed_size >= 0),
    error_code TEXT NOT NULL DEFAULT '',
    file_move_plan TEXT CHECK(CASE WHEN kind IN ('delete','rename') THEN file_move_plan IS NOT NULL
        AND json_valid(file_move_plan) AND json_extract(file_move_plan,'$.Kind') IS kind
        AND json_extract(file_move_plan,'$.SourceBefore.Path') IS relative_path
        AND (kind <> 'rename' OR (json_type(file_move_plan,'$.Destination') IS 'text' AND length(json_extract(file_move_plan,'$.Destination'))>0))
        AND (kind <> 'delete' OR json_type(file_move_plan,'$.Stage') IS 'object')
        ELSE file_move_plan IS NULL END),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    finished_at TEXT,
    UNIQUE(id, project_id, channel_id),
    UNIQUE(project_id, channel_id, member_id, idempotency_key),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignment_id, project_id, channel_id) REFERENCES assignments(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(attempt_id, project_id, channel_id) REFERENCES attempts(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(turn_id, project_id, channel_id) REFERENCES turns(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT;

-- Project experiences with inline retirement provenance & witness receipt
-- (absorbs `project_experience_retirements` and `project_experience_retirement_witnesses`).
CREATE TABLE project_experiences (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    problem TEXT NOT NULL CHECK(trim(problem) <> ''),
    decision TEXT NOT NULL CHECK(trim(decision) <> ''),
    component TEXT NOT NULL CHECK(trim(component) <> ''),
    applicable_version TEXT NOT NULL CHECK(trim(applicable_version) <> ''),
    conditions TEXT NOT NULL DEFAULT '',
    original_message_id TEXT NOT NULL,
    confirmation_message_id TEXT,
    review_id TEXT,
    submission_id TEXT,
    task_id TEXT,
    artifact_id TEXT,
    version_id TEXT,
    confirmed_at TEXT NOT NULL CHECK(confirmed_at <> ''),
    selected_at TEXT NOT NULL CHECK(selected_at <> ''),
    -- Inline retirement provenance (PRD.md#L306-L308, L396).
    retirement_id TEXT UNIQUE,
    retired_at TEXT,
    retirement_message_id TEXT,
    replacement_version TEXT NOT NULL DEFAULT '',
    retirement_review_id TEXT,
    retirement_submission_id TEXT,
    retirement_task_id TEXT,
    retirement_artifact_id TEXT,
    retirement_version_id TEXT,
    retirement_witness_json TEXT CHECK(retirement_witness_json IS NULL OR json_valid(retirement_witness_json)),
    CHECK((retired_at IS NULL AND retirement_id IS NULL AND retirement_message_id IS NULL AND replacement_version = ''
           AND retirement_review_id IS NULL AND retirement_submission_id IS NULL AND retirement_task_id IS NULL
           AND retirement_artifact_id IS NULL AND retirement_version_id IS NULL AND retirement_witness_json IS NULL)
       OR (retired_at IS NOT NULL AND retirement_id IS NOT NULL AND retirement_message_id IS NOT NULL
           AND ((retirement_review_id IS NULL AND retirement_submission_id IS NULL AND retirement_task_id IS NULL
                 AND retirement_artifact_id IS NULL AND retirement_version_id IS NULL)
             OR (retirement_review_id IS NOT NULL AND retirement_submission_id IS NOT NULL AND retirement_task_id IS NOT NULL
                 AND retirement_artifact_id IS NOT NULL AND retirement_version_id IS NOT NULL AND trim(replacement_version) <> '')))),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(original_message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(confirmation_message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(review_id, project_id, channel_id) REFERENCES reviews(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(submission_id, artifact_id, version_id) REFERENCES submission_artifacts(submission_id, artifact_id, version_id) ON DELETE RESTRICT,
    FOREIGN KEY(retirement_message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(retirement_review_id, project_id, channel_id) REFERENCES reviews(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(retirement_task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(retirement_submission_id, retirement_artifact_id, retirement_version_id)
        REFERENCES submission_artifacts(submission_id, artifact_id, version_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE idempotency_keys (
    operation TEXT NOT NULL CHECK(operation <> ''),
    actor_id TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL CHECK(idempotency_key <> ''),
    payload_sha256 TEXT NOT NULL CHECK(length(payload_sha256) = 64),
    record_id TEXT NOT NULL,
    result_json TEXT CHECK(result_json IS NULL OR json_valid(result_json)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    PRIMARY KEY(operation, actor_id, scope_id, idempotency_key)
) STRICT, WITHOUT ROWID;

-- Append-only immutable audit log (includes crash recovery and formal reconciliation evidence).
CREATE TABLE audit_events (
    seq INTEGER PRIMARY KEY,
    id TEXT NOT NULL UNIQUE CHECK(id <> ''),
    project_id TEXT REFERENCES projects(id) ON DELETE RESTRICT,
    channel_id TEXT,
    actor_id TEXT NOT NULL CHECK(actor_id <> ''),
    event_type TEXT NOT NULL CHECK(event_type <> ''),
    entity_type TEXT NOT NULL CHECK(entity_type <> ''),
    entity_id TEXT NOT NULL CHECK(entity_id <> ''),
    payload_json TEXT NOT NULL CHECK(json_valid(payload_json)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT
) STRICT;

-- ============================================================================
-- 7. Structural Partial UNIQUE Indexes & Targeted Covering Indexes
-- ============================================================================

-- Exp 3 #1 invariant: at most 1 active native turn per session AND per (project, channel, thread, member).
CREATE UNIQUE INDEX idx_turns_active_session
    ON turns(session_id)
    WHERE session_id IS NOT NULL AND state IN ('starting', 'running', 'cancel_requested', 'unknown');
CREATE UNIQUE INDEX idx_turns_active_thread_member
    ON turns(project_id, channel_id, thread_id, member_id)
    WHERE state IN ('starting', 'running', 'cancel_requested', 'unknown');

-- Handover invariant: at most 1 active assignment per task, allowing cancelled/completed history rows.
CREATE UNIQUE INDEX idx_assignments_active_task
    ON assignments(task_id)
    WHERE status = 'active';

-- Policy revision uniqueness & single current policy per channel or thread scope.
CREATE UNIQUE INDEX idx_channel_policies_channel_rev
    ON channel_policies(project_id, channel_id, revision)
    WHERE thread_id IS NULL;
CREATE UNIQUE INDEX idx_channel_policies_thread_rev
    ON channel_policies(project_id, channel_id, thread_id, revision)
    WHERE thread_id IS NOT NULL;
CREATE UNIQUE INDEX idx_channel_policies_channel_current
    ON channel_policies(project_id, channel_id)
    WHERE thread_id IS NULL AND is_current = 1;
CREATE UNIQUE INDEX idx_channel_policies_thread_current
    ON channel_policies(project_id, channel_id, thread_id)
    WHERE thread_id IS NOT NULL AND is_current = 1;

-- At most one active grant per member, physical resource, and access scope.
CREATE UNIQUE INDEX idx_workspace_grants_active_member_scope
    ON workspace_grants(project_id, channel_id, member_id, resource_key, scope)
    WHERE status = 'active';

-- Single head revision per scope, task revision, and fact slot.
CREATE UNIQUE INDEX idx_thread_state_head
    ON thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, slot)
    WHERE is_head = 1;

CREATE UNIQUE INDEX idx_channel_members_preset_dedup
    ON channel_members(project_id, channel_id, preset_template_id)
    WHERE join_kind = 'preset' AND status = 'active';
CREATE UNIQUE INDEX idx_channel_members_origin_msg_dedup
    ON channel_members(project_id, channel_id, origin_message_id)
    WHERE origin_message_id IS NOT NULL;

-- Hot read/write & scheduler covering indexes.
CREATE INDEX idx_projects_workspace           ON projects(workspace_id, created_at, id);
CREATE INDEX idx_projects_root_path           ON projects(root_path) WHERE root_path <> '';
CREATE INDEX idx_channel_members_scope        ON channel_members(project_id, channel_id, status);
CREATE INDEX idx_messages_channel_seq         ON messages(project_id, channel_id, sequence);
CREATE INDEX idx_messages_thread_seq          ON messages(project_id, channel_id, thread_id, sequence);
CREATE INDEX idx_messages_reply_to            ON messages(reply_to_message_id) WHERE reply_to_message_id IS NOT NULL;
CREATE INDEX idx_deliveries_queued            ON deliveries(state, created_at, id) WHERE state = 'queued';
CREATE INDEX idx_wakeups_pending_interactive ON wakeups(created_at, id)
    WHERE state = 'pending' AND reason IN ('message', 'task_input', 'decision_answer', 'discussion_reply');
CREATE INDEX idx_wakeups_pending_background ON wakeups(created_at, id)
    WHERE state = 'pending' AND reason NOT IN ('message', 'task_input', 'decision_answer', 'discussion_reply');
CREATE INDEX idx_wakeups_pending_attempt ON wakeups(project_id, channel_id, attempt_id)
    WHERE state = 'pending' AND attempt_id IS NOT NULL;
CREATE INDEX idx_skill_snapshots_name_scope_source
    ON skill_snapshots(name, project_id, channel_id, source_kind, source_uri);
CREATE INDEX idx_turns_active                 ON turns(state, member_id, id) WHERE state IN ('starting', 'running', 'cancel_requested', 'unknown');
CREATE INDEX idx_turns_scope                  ON turns(project_id, channel_id, created_at, id);
CREATE INDEX idx_tasks_scope_created          ON tasks(project_id, channel_id, created_at, id);
CREATE INDEX idx_tasks_scope_status           ON tasks(project_id, channel_id, status, created_at, id);
CREATE INDEX idx_task_thread_links_thread     ON task_thread_links(project_id, channel_id, thread_id, task_id);
CREATE INDEX idx_mandates_task_status         ON mandates(task_id, status, authority_generation);
CREATE INDEX idx_task_dependencies_dep        ON task_dependencies(dependency_task_id, task_id);
CREATE INDEX idx_task_lineage_parent          ON task_lineage(parent_task_id, kind);
CREATE INDEX idx_assignments_task_status      ON assignments(task_id, status, created_at);
CREATE INDEX idx_attempts_task                ON attempts(task_id, task_revision, created_at, id);
CREATE INDEX idx_attempts_turn                ON attempts(turn_id) WHERE turn_id IS NOT NULL;
CREATE INDEX idx_attempts_active              ON attempts(state, id) WHERE state IN ('starting', 'running', 'cancel_requested', 'unknown');
CREATE INDEX idx_task_work_inputs_task_status ON task_work_inputs(task_id, status, created_at);
CREATE INDEX idx_task_constraint_impacts_task ON task_constraint_impacts(task_id, task_revision, kind);
CREATE INDEX idx_resource_claims_turn         ON resource_claims(turn_id);
CREATE INDEX idx_resource_claims_attempt      ON resource_claims(attempt_id) WHERE attempt_id IS NOT NULL;
CREATE INDEX idx_decisions_scope_status       ON decisions(project_id, channel_id, status, created_at);
CREATE INDEX idx_workspace_ops_scope          ON workspace_operations(project_id, channel_id, task_id, sequence);
CREATE INDEX idx_workspace_ops_turn_outcome   ON workspace_operations(turn_id, outcome);
CREATE INDEX idx_project_experiences_scope    ON project_experiences(project_id, channel_id, component, confirmed_at);
CREATE INDEX idx_audit_events_entity          ON audit_events(entity_type, entity_id, seq);
CREATE INDEX idx_audit_events_project         ON audit_events(project_id, seq);

-- ============================================================================
-- 8. Lightweight Single-Table Immutability Triggers ONLY (0 multi-table JOIN triggers)
-- ============================================================================

CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
BEGIN SELECT RAISE(ABORT, 'audit_events is append-only and immutable'); END;

CREATE TRIGGER audit_events_no_delete BEFORE DELETE ON audit_events
BEGIN SELECT RAISE(ABORT, 'audit_events is append-only and immutable'); END;

CREATE TRIGGER messages_no_update BEFORE UPDATE ON messages
BEGIN SELECT RAISE(ABORT, 'messages is append-only and immutable'); END;

CREATE TRIGGER messages_no_delete BEFORE DELETE ON messages
BEGIN SELECT RAISE(ABORT, 'messages is append-only and immutable'); END;

CREATE TRIGGER reviews_no_update BEFORE UPDATE ON reviews
BEGIN SELECT RAISE(ABORT, 'reviews is append-only and immutable'); END;

CREATE TRIGGER reviews_no_delete BEFORE DELETE ON reviews
BEGIN SELECT RAISE(ABORT, 'reviews is append-only and immutable'); END;

CREATE TRIGGER mandates_no_delete BEFORE DELETE ON mandates
BEGIN SELECT RAISE(ABORT, 'mandates is immutable and cannot be deleted'); END;

-- PRD.md#L234: a revoked mandate cannot be auto-restored and core authorization terms cannot mutate.
CREATE TRIGGER mandates_no_unrevoke_or_core_mutate BEFORE UPDATE ON mandates
WHEN OLD.status IN ('revoked', 'superseded')
  OR NEW.project_id <> OLD.project_id
  OR NEW.channel_id <> OLD.channel_id
  OR NEW.thread_id <> OLD.thread_id
  OR NEW.task_id <> OLD.task_id
  OR NEW.task_revision_at_admission <> OLD.task_revision_at_admission
  OR NEW.authority_generation <> OLD.authority_generation
  OR NEW.routing_decision_id <> OLD.routing_decision_id
  OR NEW.routing_kind <> OLD.routing_kind
  OR NEW.routing_reason <> OLD.routing_reason
  OR NEW.origin_trigger_id <> OLD.origin_trigger_id
  OR NEW.origin_message_id IS NOT OLD.origin_message_id
  OR NEW.authority_kind <> OLD.authority_kind
  OR NEW.authorized_by <> OLD.authorized_by
  OR NEW.strength <> OLD.strength
  OR NEW.policy_revision <> OLD.policy_revision
  OR NEW.objective <> OLD.objective
  OR NEW.description <> OLD.description
  OR NEW.acceptance <> OLD.acceptance
  OR NEW.assignee_member_id IS NOT OLD.assignee_member_id
  OR NEW.dependency_ids_json <> OLD.dependency_ids_json
  OR NEW.grant_ids_json <> OLD.grant_ids_json
  OR NEW.created_at <> OLD.created_at
BEGIN SELECT RAISE(ABORT, 'mandates core terms are immutable and revoked/superseded mandates cannot mutate'); END;

CREATE TRIGGER project_execution_node_immutable BEFORE UPDATE OF node_id ON projects
WHEN NEW.node_id <> OLD.node_id
BEGIN SELECT RAISE(ABORT, 'project execution node is immutable'); END;

CREATE TRIGGER workspace_grants_no_delete BEFORE DELETE ON workspace_grants
BEGIN SELECT RAISE(ABORT, 'workspace_grants cannot be deleted'); END;

CREATE TRIGGER workspace_grants_no_unrevoke_or_core_mutate BEFORE UPDATE ON workspace_grants
WHEN OLD.status = 'revoked'
  OR NEW.project_id <> OLD.project_id
  OR NEW.channel_id <> OLD.channel_id
  OR NEW.member_id <> OLD.member_id
  OR NEW.root <> OLD.root
  OR NEW.resolved_root <> OLD.resolved_root
  OR NEW.resource_key <> OLD.resource_key
  OR NEW.scope <> OLD.scope
  OR NEW.node_id <> OLD.node_id
  OR NEW.authorized_by <> OLD.authorized_by
  OR NEW.created_at <> OLD.created_at
BEGIN SELECT RAISE(ABORT, 'workspace_grants core terms are immutable and revoked grants cannot be restored'); END;

CREATE TRIGGER artifact_read_grants_no_delete BEFORE DELETE ON artifact_read_grants
BEGIN SELECT RAISE(ABORT, 'artifact_read_grants cannot be deleted'); END;

CREATE TRIGGER artifact_read_grants_no_unrevoke_or_core_mutate BEFORE UPDATE ON artifact_read_grants
WHEN OLD.status = 'revoked'
  OR NEW.project_id <> OLD.project_id
  OR NEW.channel_id <> OLD.channel_id
  OR NEW.thread_id <> OLD.thread_id
  OR NEW.delivery_id IS NOT OLD.delivery_id
  OR NEW.message_id IS NOT OLD.message_id
  OR NEW.recipient_member_id <> OLD.recipient_member_id
  OR NEW.source_project_id <> OLD.source_project_id
  OR NEW.source_channel_id <> OLD.source_channel_id
  OR NEW.artifact_id <> OLD.artifact_id
  OR NEW.version_id <> OLD.version_id
  OR NEW.authorized_by <> OLD.authorized_by
  OR NEW.created_at <> OLD.created_at
BEGIN SELECT RAISE(ABORT, 'artifact_read_grants core terms are immutable and revoked grants cannot be restored'); END;

CREATE INDEX idx_artifact_read_grants_scope ON artifact_read_grants(project_id, channel_id, created_at, id);
CREATE INDEX idx_artifact_read_grants_active_recipient ON artifact_read_grants
    (project_id, channel_id, thread_id, recipient_member_id, artifact_id, version_id)
    WHERE status = 'active' AND delivery_id IS NULL AND message_id IS NULL;


-- Group A: Zero-member channel background dispatch intents (1 table)
CREATE TABLE channel_dispatch_intents (
    sequence INTEGER PRIMARY KEY NOT NULL CHECK(sequence > 0),
    message_id TEXT NOT NULL UNIQUE,
    source_id TEXT NOT NULL UNIQUE CHECK(source_id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending', 'routed', 'superseded')),
    delivery_id TEXT UNIQUE,
    recipient_member_id TEXT,
    route_kind TEXT CHECK(route_kind IS NULL OR route_kind IN ('existing', 'preset', 'create')),
    join_notice_message_id TEXT UNIQUE,
    completed_at TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    CHECK((state = 'pending' AND delivery_id IS NULL AND recipient_member_id IS NULL AND route_kind IS NULL AND join_notice_message_id IS NULL AND completed_at IS NULL)
       OR (state = 'routed' AND delivery_id IS NOT NULL AND recipient_member_id IS NOT NULL AND route_kind IS NOT NULL AND completed_at IS NOT NULL
           AND ((route_kind = 'existing' AND join_notice_message_id IS NULL) OR (route_kind IN ('preset', 'create') AND join_notice_message_id IS NOT NULL)))
       OR (state = 'superseded' AND delivery_id IS NULL AND completed_at IS NOT NULL)),
    FOREIGN KEY(sequence) REFERENCES messages(sequence) ON DELETE RESTRICT,
    FOREIGN KEY(message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(delivery_id, project_id, channel_id, thread_id, recipient_member_id)
        REFERENCES deliveries(id, project_id, channel_id, thread_id, recipient_member_id) ON DELETE RESTRICT,
    FOREIGN KEY(recipient_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(join_notice_message_id, project_id, channel_id, thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_channel_dispatch_intents_pending
    ON channel_dispatch_intents(project_id, channel_id, thread_id, sequence) WHERE state = 'pending';
CREATE INDEX idx_channel_dispatch_sequence_pending
    ON channel_dispatch_intents(sequence) WHERE state = 'pending';


-- Group C: Thread attribution corrections (1 table; INTEGER PRIMARY KEY without AUTOINCREMENT avoids sqlite_sequence)
CREATE TABLE thread_corrections (
    sequence INTEGER PRIMARY KEY NOT NULL CHECK(sequence > 0),
    id TEXT NOT NULL UNIQUE CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    command_message_id TEXT NOT NULL UNIQUE,
    target_message_id TEXT,
    original_thread_id TEXT,
    previous_thread_id TEXT,
    effective_thread_id TEXT,
    question TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    CHECK((question <> '' AND target_message_id IS NULL AND original_thread_id IS NULL AND previous_thread_id IS NULL AND effective_thread_id IS NULL)
       OR (question = '' AND target_message_id IS NOT NULL AND target_message_id <> command_message_id AND original_thread_id IS NOT NULL AND previous_thread_id IS NOT NULL AND effective_thread_id IS NOT NULL)),
    FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE RESTRICT,
    FOREIGN KEY(command_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(target_message_id, project_id, channel_id, original_thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(previous_thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(effective_thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX idx_thread_corrections_latest
    ON thread_corrections(project_id, channel_id, target_message_id, sequence DESC)
    WHERE previous_thread_id <> effective_thread_id;

CREATE INDEX idx_thread_corrections_incoming
    ON thread_corrections(project_id, channel_id, effective_thread_id, target_message_id, sequence)
    WHERE previous_thread_id <> effective_thread_id;


-- Group B (Y-46 zero-polymorphism): In-task delegations, work reports, and handbacks (4 tables)
CREATE TABLE task_work_delegations (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    assignment_id TEXT NOT NULL,
    mandate_id TEXT NOT NULL,
    authority_generation INTEGER NOT NULL CHECK(authority_generation > 0),
    owner_member_id TEXT NOT NULL,
    parent_delegation_id TEXT,
    delegator_member_id TEXT NOT NULL,
    depth INTEGER NOT NULL DEFAULT 1 CHECK(depth >= 1),
    author_turn_id TEXT NOT NULL,
    author_attempt_id TEXT,
    member_id TEXT NOT NULL CHECK(member_id <> owner_member_id AND member_id <> delegator_member_id),
    question TEXT NOT NULL CHECK(length(CAST(question AS BLOB)) BETWEEN 1 AND 4096),
    allow_thread_messages INTEGER NOT NULL DEFAULT 0 CHECK(allow_thread_messages IN (0, 1)),
    artifact_versions_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(artifact_versions_json) AND json_type(artifact_versions_json) = 'array'),
    max_delegations INTEGER NOT NULL CHECK(max_delegations BETWEEN 1 AND 4),
    ordinal INTEGER NOT NULL CHECK(ordinal BETWEEN 1 AND max_delegations),
    delivery_id TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    CHECK((parent_delegation_id IS NULL AND depth = 1 AND delegator_member_id = owner_member_id AND author_attempt_id IS NOT NULL)
       OR (parent_delegation_id IS NOT NULL AND depth >= 2)),
    UNIQUE(project_id, channel_id, task_id, ordinal),
    UNIQUE(id, project_id, channel_id, task_id, member_id),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignment_id, task_id, project_id, channel_id, owner_member_id)
        REFERENCES assignments(id, task_id, project_id, channel_id, worker_member_id) ON DELETE RESTRICT,
    FOREIGN KEY(mandate_id, task_id, project_id, channel_id) REFERENCES mandates(id, task_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(delegator_member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(parent_delegation_id, project_id, channel_id, task_id, delegator_member_id)
        REFERENCES task_work_delegations(id, project_id, channel_id, task_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(author_turn_id, project_id, channel_id, delegator_member_id) REFERENCES turns(id, project_id, channel_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(author_attempt_id, task_id, project_id, channel_id, task_revision)
        REFERENCES attempts(id, task_id, project_id, channel_id, task_revision) ON DELETE RESTRICT,
    FOREIGN KEY(member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(delivery_id, project_id, channel_id, thread_id, member_id)
        REFERENCES deliveries(id, project_id, channel_id, thread_id, recipient_member_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_task_work_delegations_parent
    ON task_work_delegations(parent_delegation_id) WHERE parent_delegation_id IS NOT NULL;

CREATE TABLE task_delegation_directory_reads (
    delegation_id TEXT NOT NULL PRIMARY KEY REFERENCES task_work_delegations(id) ON DELETE CASCADE,
    grant_id TEXT NOT NULL REFERENCES workspace_grants(id) ON DELETE CASCADE,
    relative_path TEXT NOT NULL CHECK(relative_path <> ''),
    parent_root TEXT NOT NULL CHECK(parent_root <> ''),
    parent_key TEXT NOT NULL CHECK(parent_key LIKE 'workspace:%'),
    root_key TEXT NOT NULL CHECK(root_key LIKE 'workspace:%'),
    resolved_root TEXT NOT NULL CHECK(resolved_root <> ''),
    node_id TEXT NOT NULL DEFAULT 'local' CHECK(node_id <> ''),
    writable INTEGER NOT NULL DEFAULT 0 CHECK(writable IN (0, 1))
) STRICT, WITHOUT ROWID;

CREATE INDEX task_delegation_directory_reads_grant
    ON task_delegation_directory_reads(grant_id);

CREATE TRIGGER task_delegation_directory_read_immutable
BEFORE UPDATE ON task_delegation_directory_reads
BEGIN SELECT RAISE(ABORT, 'delegated directory reads are immutable'); END;

CREATE TABLE turn_execution_roots (
    turn_id TEXT NOT NULL,
    node_id TEXT NOT NULL CHECK(node_id <> ''),
    resource_key TEXT NOT NULL CHECK(resource_key LIKE 'workspace:%'),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    attempt_id TEXT NOT NULL,
    member_id TEXT NOT NULL,
    source_grant_id TEXT,
    delegation_id TEXT,
    resolved_root TEXT NOT NULL CHECK(resolved_root <> ''),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    PRIMARY KEY(turn_id, node_id, resource_key),
    FOREIGN KEY(turn_id, project_id, channel_id, member_id)
        REFERENCES turns(id, project_id, channel_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(attempt_id, project_id, channel_id)
        REFERENCES attempts(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_grant_id) REFERENCES workspace_grants(id) ON DELETE RESTRICT,
    FOREIGN KEY(delegation_id) REFERENCES task_work_delegations(id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_turn_execution_roots_node ON turn_execution_roots(node_id, resource_key);

CREATE TRIGGER turn_execution_roots_immutable
BEFORE UPDATE ON turn_execution_roots
BEGIN SELECT RAISE(ABORT, 'turn execution roots are immutable'); END;

CREATE TABLE task_work_reports (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    delegation_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    worker_member_id TEXT NOT NULL,
    source_turn_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('progress', 'question', 'blocked', 'delivered')),
    summary TEXT NOT NULL CHECK(length(CAST(summary AS BLOB)) BETWEEN 1 AND 8192),
    artifact_versions_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(artifact_versions_json) AND json_type(artifact_versions_json) = 'array'),
    ordinal INTEGER NOT NULL CHECK(ordinal BETWEEN 1 AND 4 AND (ordinal < 4 OR kind <> 'progress')),
    delivery_id TEXT UNIQUE,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    CHECK((delivery_id IS NULL) = (kind = 'progress')),
    UNIQUE(delegation_id, ordinal),
    FOREIGN KEY(delegation_id, project_id, channel_id, task_id, worker_member_id)
        REFERENCES task_work_delegations(id, project_id, channel_id, task_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_turn_id, project_id, channel_id, worker_member_id)
        REFERENCES turns(id, project_id, channel_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(delivery_id) REFERENCES deliveries(id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_task_work_reports_task ON task_work_reports(project_id, channel_id, task_id, created_at DESC, id DESC);

CREATE TABLE task_work_handbacks (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    task_revision INTEGER NOT NULL CHECK(task_revision > 0),
    assignment_id TEXT NOT NULL,
    mandate_id TEXT NOT NULL,
    authority_generation INTEGER NOT NULL CHECK(authority_generation > 0),
    owner_member_id TEXT NOT NULL,
    author_turn_id TEXT NOT NULL,
    author_attempt_id TEXT NOT NULL,
    coordinator_member_id TEXT NOT NULL CHECK(coordinator_member_id <> owner_member_id),
    summary TEXT NOT NULL CHECK(length(CAST(summary AS BLOB)) BETWEEN 1 AND 8192),
    artifact_versions_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(artifact_versions_json) AND json_type(artifact_versions_json) = 'array'),
    notice_message_id TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(project_id, channel_id, task_id),
    UNIQUE(id, project_id, channel_id),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(assignment_id, task_id, project_id, channel_id, owner_member_id)
        REFERENCES assignments(id, task_id, project_id, channel_id, worker_member_id) ON DELETE RESTRICT,
    FOREIGN KEY(mandate_id, task_id, project_id, channel_id) REFERENCES mandates(id, task_id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(author_turn_id, project_id, channel_id, owner_member_id) REFERENCES turns(id, project_id, channel_id, member_id) ON DELETE RESTRICT,
    FOREIGN KEY(author_attempt_id, task_id, project_id, channel_id, task_revision)
        REFERENCES attempts(id, task_id, project_id, channel_id, task_revision) ON DELETE RESTRICT,
    FOREIGN KEY(coordinator_member_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(notice_message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;


-- Group D: Controlled multi-member discussions & work-return closure (2 tables)
CREATE TABLE channel_discussions (
    origin_message_id TEXT PRIMARY KEY NOT NULL CHECK(origin_message_id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    root_inviter_id TEXT NOT NULL,
    max_invite_hops INTEGER NOT NULL CHECK(max_invite_hops BETWEEN 0 AND 32),
    max_targeted_wakes INTEGER NOT NULL CHECK(max_targeted_wakes BETWEEN 0 AND 64),
    work_return_invitation_message_id TEXT UNIQUE,
    work_return_handback_id TEXT UNIQUE,
    work_return_message_id TEXT UNIQUE,
    work_return_delivery_id TEXT UNIQUE,
    work_returned_at TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(origin_message_id, project_id, channel_id, thread_id),
    CHECK((work_return_handback_id IS NULL AND work_return_invitation_message_id IS NULL AND work_return_message_id IS NULL AND work_return_delivery_id IS NULL AND work_returned_at IS NULL)
       OR (work_return_handback_id IS NOT NULL AND work_return_invitation_message_id IS NOT NULL AND work_return_message_id IS NOT NULL AND work_return_message_id NOT IN (origin_message_id, work_return_invitation_message_id) AND work_returned_at IS NOT NULL)),
    FOREIGN KEY(origin_message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(root_inviter_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(work_return_handback_id, project_id, channel_id) REFERENCES task_work_handbacks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(work_return_message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(work_return_delivery_id) REFERENCES deliveries(id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE channel_discussion_events (
    message_id TEXT PRIMARY KEY NOT NULL CHECK(message_id <> ''),
    origin_message_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    step INTEGER NOT NULL CHECK(step > 0),
    source_message_id TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK(kind IN ('invite', 'reply', 'resolve')),
    actor_id TEXT NOT NULL,
    recipient_id TEXT,
    delivery_id TEXT UNIQUE,
    related_invitation_id TEXT,
    expected_reply TEXT NOT NULL DEFAULT '',
    message_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(message_json)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    UNIQUE(origin_message_id, step),
    UNIQUE(origin_message_id, message_id),
    CHECK((kind = 'invite' AND recipient_id IS NOT NULL AND delivery_id IS NOT NULL)
       OR (kind = 'reply' AND recipient_id IS NOT NULL AND expected_reply = '')
       OR (kind = 'resolve' AND recipient_id IS NULL AND delivery_id IS NULL AND expected_reply = '')),
    CHECK((step = 1 AND source_message_id = origin_message_id AND related_invitation_id IS NULL AND kind <> 'reply')
       OR (step > 1 AND source_message_id <> origin_message_id AND related_invitation_id IS NOT NULL)),
    FOREIGN KEY(origin_message_id, project_id, channel_id, thread_id)
        REFERENCES channel_discussions(origin_message_id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(message_id, project_id, channel_id, thread_id) REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(source_message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(recipient_id, project_id, channel_id) REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(delivery_id) REFERENCES deliveries(id) ON DELETE RESTRICT,
    FOREIGN KEY(origin_message_id, related_invitation_id) REFERENCES channel_discussion_events(origin_message_id, message_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_channel_discussion_events_recipient
    ON channel_discussion_events(project_id, channel_id, recipient_id, delivery_id) WHERE delivery_id IS NOT NULL;
