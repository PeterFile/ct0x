package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type MigrationAction string

const (
	MigrationFresh    MigrationAction = "fresh"
	MigrationNoop     MigrationAction = "noop"
	MigrationMigrated MigrationAction = "migrated"
)

type MigrationReport struct {
	Action               MigrationAction        `json:"action"`
	SourceVersion        int                    `json:"source_version"`
	TargetVersion        int                    `json:"target_version"`
	Accounting           SourceTableAccounting  `json:"accounting"`
	PreDigests           map[string]TableDigest `json:"pre_digests,omitempty"`
	PostDigests          map[string]TableDigest `json:"post_digests,omitempty"`
	AllSHA256Matched     bool                   `json:"all_sha256_matched"`
	IntegrityCheck       string                 `json:"integrity_check"`
	ForeignKeyViolations int                    `json:"foreign_key_violations"`
	ElapsedMs            float64                `json:"elapsed_ms"`
}

func migrateToTargetV1Atomic(absPath string, syncMode SQLiteSyncMode, faultHook func(stage string) error) (*MigrationReport, error) {
	t0 := time.Now()
	syncPragma, err := syncMode.pragmaValue()
	if err != nil {
		return nil, err
	}

	normalizedPath, sourceVersion, cleanup, err := normalizeLegacyToV48(absPath)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	srcDB, err := openReadOnlySQLite(normalizedPath)
	if err != nil {
		return nil, err
	}
	accounting, accErr := AuditV48SourceTables(srcDB)
	if accErr != nil {
		_ = srcDB.Close()
		return nil, accErr
	}
	if !accounting.ZeroSilentDrops {
		_ = srcDB.Close()
		return nil, fmt.Errorf("%w：检测到未记账的历史表：%v", ErrInvalid, accounting.UnaccountedSourceTables)
	}
	snap, snapErr := ExtractV48Snapshot(srcDB)
	closeErr := srcDB.Close()
	if snapErr != nil {
		return nil, errors.Join(snapErr, closeErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	preDigests := snap.Digests()

	tmpPath := absPath + ".migrating." + rand.Text()
	fInit, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := fInit.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	renamed := false
	defer func() {
		if !renamed {
			removeSQLiteFiles(tmpPath)
		}
	}()

	tmpDSN := url.URL{
		Scheme: "file",
		Path:   tmpPath,
		RawQuery: fmt.Sprintf(
			"_pragma=journal_mode(WAL)&_pragma=synchronous(%s)&_pragma=fullfsync(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(1000)&_txlock=immediate",
			syncPragma,
		),
	}
	dstDB, err := sql.Open("sqlite", tmpDSN.String())
	if err != nil {
		return nil, err
	}
	dstDB.SetMaxOpenConns(1)
	dstDB.SetMaxIdleConns(1)

	ctx := context.Background()
	tx, err := dstDB.BeginTx(ctx, nil)
	if err != nil {
		_ = dstDB.Close()
		return nil, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, targetSchemaSQL); err != nil {
		_ = tx.Rollback()
		_ = dstDB.Close()
		return nil, fmt.Errorf("应用 target_v1 架构失败：%w", err)
	}

	for k, v := range map[string]string{
		"schema_family":       TargetSchemaFamily,
		"schema_revision":     TargetSchemaRev,
		"schema_version":      fmt.Sprintf("%d", TargetUserVersion),
		"migrated_from":       fmt.Sprintf("v%d", sourceVersion),
		"migration_timestamp": nowUTC(),
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_meta(key, value) VALUES(?, ?)`, k, v); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("写入 schema_meta(%s) 失败：%w", k, err)
		}
	}

	for _, r := range snap.Workspaces {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workspaces(id, name, is_default) VALUES(?, ?, ?)`, r.ID, r.Name, r.IsDefault); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 workspaces 失败：%w", err)
		}
	}
	for _, r := range snap.Projects {
		if _, err := tx.ExecContext(ctx, `INSERT INTO projects(id, workspace_id, name, description, root_path, node_id, default_policy_tier, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.WorkspaceID, r.Name, r.Description, r.RootPath, r.NodeID, r.DefaultPolicyTier, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 projects 失败：%w", err)
		}
	}
	for _, r := range snap.Channels {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channels(id, project_id, name, description, created_at) VALUES(?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.Name, r.Description, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 channels 失败：%w", err)
		}
	}
	for _, r := range snap.ChannelMembers {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_members(id, project_id, channel_id, name, role, provider_id, model, thinking_level, lifecycle, creator_id, owner_id, status, workspace, join_kind, preset_template_id, origin_message_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.Name, r.Role, r.ProviderID, r.Model, r.ThinkingLevel, r.Lifecycle, r.CreatorID, r.OwnerID, r.Status, r.Workspace, r.JoinKind, r.PresetTemplateID, r.OriginMessageID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 channel_members 失败：%w", err)
		}
	}
	for _, r := range snap.Threads {
		if _, err := tx.ExecContext(ctx, `INSERT INTO threads(id, project_id, channel_id, topic_key, title, issue_id, status, origin_message_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.TopicKey, r.Title, r.IssueID, r.Status, r.OriginMessageID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 threads 失败：%w", err)
		}
	}

	msgsBySeq := append([]MessageRow(nil), snap.Messages...)
	sort.Slice(msgsBySeq, func(i, j int) bool { return msgsBySeq[i].Sequence < msgsBySeq[j].Sequence })
	for _, r := range msgsBySeq {
		if _, err := tx.ExecContext(ctx, `INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, command_source_id, content, reply_to_message_id, quote_excerpt, quoted_source_kind, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.Sequence, r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.SenderID, r.SourceKind, r.CommandSourceID, r.Content, r.ReplyToMessageID, r.QuoteExcerpt, r.QuotedSourceKind, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 messages 失败：%w", err)
		}
	}

	if faultHook != nil {
		if err := faultHook("after_messages"); err != nil {
			_ = tx.Rollback()
			_ = dstDB.Close()
			return nil, err
		}
	}

	for _, r := range snap.ChannelPolicies {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_policies(id, project_id, channel_id, thread_id, revision, is_current, tier, enabled, allow_preparation, allow_auto_text, allow_workspace_changes, scope_kind, investigation_scope_json, max_admissions, max_invite_hops, max_members, allow_zero_member_preset, allow_zero_member_create, preset_catalog_json, coordinator_member_id, allowed_worker_ids_json, preauthorization_message_id, command_source_id, authorized_by, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.Revision, r.IsCurrent, r.Tier, r.Enabled, r.AllowPreparation, r.AllowAutoText, r.AllowWorkspaceChanges, r.ScopeKind, r.InvestigationScopeJSON, r.MaxAdmissions, r.MaxInviteHops, r.MaxMembers, r.AllowZeroMemberPreset, r.AllowZeroMemberCreate, r.PresetCatalogJSON, r.CoordinatorMemberID, r.AllowedWorkerIDsJSON, r.PreauthorizationMessageID, r.CommandSourceID, r.AuthorizedBy, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 channel_policies 失败：%w", err)
		}
	}
	for _, r := range snap.WorkspaceGrants {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workspace_grants(id, project_id, channel_id, member_id, root, resolved_root, resource_key, scope, node_id, authorized_by, status, created_at, revoked_at, revoked_by) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.MemberID, r.Root, r.ResolvedRoot, r.ResourceKey, r.Scope, r.NodeID, r.AuthorizedBy, r.Status, r.CreatedAt, r.RevokedAt, r.RevokedBy); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 workspace_grants 失败：%w", err)
		}
	}
	for _, r := range snap.ThreadStateRevisions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, revision, is_head, slot, kind, content, source_id, source_message_id, source_sequence, confirmed_at, confirmed_at_correction_tip, invalidates_revision, covered_through_message_id, covered_through_sequence) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ProjectID, r.ChannelID, r.ThreadID, r.TaskID, r.TaskRevision, r.Revision, r.IsHead, r.Slot, r.Kind, r.Content, r.SourceID, r.SourceMessageID, r.SourceSequence, r.ConfirmedAt, r.ConfirmedAtCorrectionTip, r.InvalidatesRevision, r.CoveredThroughMessageID, r.CoveredThroughSequence); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 thread_state_revisions 失败：%w", err)
		}
	}
	for _, r := range snap.ThreadCorrections {
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_corrections(sequence, id, project_id, channel_id, command_message_id, target_message_id, original_thread_id, previous_thread_id, effective_thread_id, question, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.Sequence, r.ID, r.ProjectID, r.ChannelID, r.CommandMessageID, r.TargetMessageID, r.OriginalThreadID, r.PreviousThreadID, r.EffectiveThreadID, r.Question, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 thread_corrections 失败：%w", err)
		}
	}
	for _, r := range snap.Deliveries {
		if _, err := tx.ExecContext(ctx, `INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, error, created_at, acked_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.MessageID, r.RecipientMemberID, r.State, r.Error, r.CreatedAt, r.AckedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 deliveries 失败：%w", err)
		}
	}
	for _, r := range snap.Wakeups {
		if _, err := tx.ExecContext(ctx, `INSERT INTO wakeups(id, project_id, channel_id, thread_id, delivery_id, member_id, reason, state, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.DeliveryID, r.MemberID, r.Reason, r.State, r.CreatedAt, r.UpdatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 wakeups 失败：%w", err)
		}
	}
	for _, r := range snap.ChannelDispatchIntents {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_dispatch_intents(sequence, message_id, source_id, project_id, channel_id, thread_id, state, delivery_id, recipient_member_id, route_kind, join_notice_message_id, completed_at, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.Sequence, r.MessageID, r.SourceID, r.ProjectID, r.ChannelID, r.ThreadID, r.State, r.DeliveryID, r.RecipientMemberID, r.RouteKind, r.JoinNoticeMessageID, r.CompletedAt, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 channel_dispatch_intents 失败：%w", err)
		}
	}

	insertedSess := map[string]bool{}
	remainingSess := append([]SessionRow(nil), snap.Sessions...)
	for len(remainingSess) > 0 {
		var next []SessionRow
		progressed := false
		for _, r := range remainingSess {
			if r.ResumedFromSessionID != nil && !insertedSess[*r.ResumedFromSessionID] {
				next = append(next, r)
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(id, project_id, channel_id, thread_id, member_id, provider_id, native_session_id, purpose, profile_sha256, binding_json, native_ref_json, resumed_from_session_id, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.MemberID, r.ProviderID, r.NativeSessionID, r.Purpose, r.ProfileSHA256, r.BindingJSON, r.NativeRefJSON, r.ResumedFromSessionID, r.CreatedAt, r.UpdatedAt); err != nil {
				_ = dstDB.Close()
				return nil, fmt.Errorf("迁移 sessions 失败：%w", err)
			}
			insertedSess[r.ID] = true
			progressed = true
		}
		if !progressed {
			_ = dstDB.Close()
			return nil, errors.New("sessions.resumed_from_session_id 存在环依赖")
		}
		remainingSess = next
	}

	for _, r := range snap.SkillSnapshots {
		if _, err := tx.ExecContext(ctx, `INSERT INTO skill_snapshots(id, project_id, channel_id, name, source_kind, source_uri, content_sha256, metadata_json, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.Name, r.SourceKind, r.SourceURI, r.ContentSHA256, r.MetadataJSON, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 skill_snapshots 失败：%w", err)
		}
	}
	for _, r := range snap.Turns {
		if _, err := tx.ExecContext(ctx, `INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, native_session_id, external_pid, external_pgid, external_process_started_at, external_boot_id, accepted_at, cancel_requested_at, candidate_text, candidate_terminal, reply_message_id, reason, receipt_json, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.DeliveryID, r.WakeupID, r.SessionID, r.MemberID, r.ClaimToken, r.State, r.NativeSessionID, r.ExternalPID, r.ExternalPGID, r.ExternalProcessStartedAt, r.ExternalBootID, r.AcceptedAt, r.CancelRequestedAt, r.CandidateText, r.CandidateTerminal, r.ReplyMessageID, r.Reason, r.ReceiptJSON, r.CreatedAt, r.UpdatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 turns 失败：%w", err)
		}
	}
	for _, r := range snap.TurnSkillBindings {
		if _, err := tx.ExecContext(ctx, `INSERT INTO turn_skill_bindings(turn_id, skill_snapshot_id, loaded_at) VALUES(?, ?, ?)`,
			r.TurnID, r.SkillSnapshotID, r.LoadedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 turn_skill_bindings 失败：%w", err)
		}
	}
	for _, r := range snap.RunExplanations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_explanations(turn_id, project_id, channel_id, thread_id, member_id, idempotency_key, text, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			r.TurnID, r.ProjectID, r.ChannelID, r.ThreadID, r.MemberID, r.IdempotencyKey, r.Text, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 run_explanations 失败：%w", err)
		}
	}
	for _, r := range snap.Tasks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tasks(id, project_id, channel_id, title, description, acceptance, assignee_member_id, status, revision, active_attempt_id, current_submission_id, cancelled_at, cancel_reason, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.Title, r.Description, r.Acceptance, r.AssigneeMemberID, r.Status, r.Revision, r.ActiveAttemptID, r.CurrentSubmissionID, r.CancelledAt, r.CancelReason, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 tasks 失败：%w", err)
		}
	}
	for _, r := range snap.TaskThreadLinks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_thread_links(task_id, thread_id, project_id, channel_id, link_kind, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
			r.TaskID, r.ThreadID, r.ProjectID, r.ChannelID, r.LinkKind, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_thread_links 失败：%w", err)
		}
	}
	for _, r := range snap.Mandates {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mandates(id, project_id, channel_id, thread_id, task_id, task_revision_at_admission, authority_generation, routing_decision_id, routing_kind, routing_reason, origin_trigger_id, origin_message_id, authority_kind, authorized_by, strength, policy_revision, objective, description, acceptance, assignee_member_id, dependency_ids_json, status, revoked_at, revoked_by, revoke_reason, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.TaskID, r.TaskRevisionAtAdmission, r.AuthorityGeneration, r.RoutingDecisionID, r.RoutingKind, r.RoutingReason, r.OriginTriggerID, r.OriginMessageID, r.AuthorityKind, r.AuthorizedBy, r.Strength, r.PolicyRevision, r.Objective, r.Description, r.Acceptance, r.AssigneeMemberID, r.DependencyIDsJSON, r.Status, r.RevokedAt, r.RevokedBy, r.RevokeReason, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 mandates 失败：%w", err)
		}
	}
	for _, r := range snap.Assignments {
		if _, err := tx.ExecContext(ctx, `INSERT INTO assignments(id, project_id, channel_id, task_id, mandate_id, worker_member_id, request_id, decision_id, status, created_at, ended_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.TaskID, r.MandateID, r.WorkerMemberID, r.RequestID, r.DecisionID, r.Status, r.CreatedAt, r.EndedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 assignments 失败：%w", err)
		}
	}
	for _, r := range snap.Attempts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO attempts(id, project_id, channel_id, task_id, task_revision, assignment_id, actor_id, turn_id, state, cancel_requested_at, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.TaskID, r.TaskRevision, r.AssignmentID, r.ActorID, r.TurnID, r.State, r.CancelRequestedAt, r.CreatedAt, r.UpdatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 attempts 失败：%w", err)
		}
	}
	for _, r := range snap.Submissions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO submissions(id, project_id, channel_id, task_id, task_revision, attempt_id, summary, submitted_by, notice_message_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.TaskID, r.TaskRevision, r.AttemptID, r.Summary, r.SubmittedBy, r.NoticeMessageID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 submissions 失败：%w", err)
		}
	}
	for _, r := range snap.Verifications {
		if _, err := tx.ExecContext(ctx, `INSERT INTO verifications(id, project_id, channel_id, task_id, submission_id, verifier_id, kind, outcome, evidence_json, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.TaskID, r.SubmissionID, r.VerifierID, r.Kind, r.Outcome, r.EvidenceJSON, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 verifications 失败：%w", err)
		}
	}
	for _, r := range snap.Reviews {
		if _, err := tx.ExecContext(ctx, `INSERT INTO reviews(id, project_id, channel_id, task_id, task_revision, submission_id, outcome, reviewed_by, reason, notice_message_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.TaskID, r.TaskRevision, r.SubmissionID, r.Outcome, r.ReviewedBy, r.Reason, r.NoticeMessageID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 reviews 失败：%w", err)
		}
	}
	for _, r := range snap.WorkspaceOperations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workspace_operations(sequence, id, project_id, channel_id, task_id, task_revision, assignment_id, attempt_id, turn_id, member_id, resource_key, idempotency_key, relative_path, kind, expected_hash, after_hash, after_size, preimage_exists, preimage_hash, preimage_size, outcome, observed_hash, observed_size, error_code, created_at, finished_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.Sequence, r.ID, r.ProjectID, r.ChannelID, r.TaskID, r.TaskRevision, r.AssignmentID, r.AttemptID, r.TurnID, r.MemberID, r.ResourceKey, r.IdempotencyKey, r.RelativePath, r.Kind, r.ExpectedHash, r.AfterHash, r.AfterSize, r.PreimageExists, r.PreimageHash, r.PreimageSize, r.Outcome, r.ObservedHash, r.ObservedSize, r.ErrorCode, r.CreatedAt, r.FinishedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 workspace_operations 失败：%w", err)
		}
	}
	for _, r := range snap.Artifacts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(id, project_id, channel_id, name, current_version_id, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.Name, r.CurrentVersionID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 artifacts 失败：%w", err)
		}
	}

	insertedAV := map[string]bool{}
	remainingAV := append([]ArtifactVersionRow(nil), snap.ArtifactVersions...)
	for len(remainingAV) > 0 {
		var next []ArtifactVersionRow
		progressed := false
		for _, r := range remainingAV {
			if (r.ExpectedVersionID != nil && !insertedAV[*r.ExpectedVersionID]) || (r.ObservedVersionID != nil && !insertedAV[*r.ObservedVersionID]) {
				next = append(next, r)
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_versions(id, artifact_id, project_id, channel_id, source_task_id, source_operation_id, publication_idempotency_key, author_id, blob_hash, size, expected_version_id, observed_version_id, applied, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.ID, r.ArtifactID, r.ProjectID, r.ChannelID, r.SourceTaskID, r.SourceOperationID, r.PublicationIdempotencyKey, r.AuthorID, r.BlobHash, r.Size, r.ExpectedVersionID, r.ObservedVersionID, r.Applied, r.CreatedAt); err != nil {
				_ = dstDB.Close()
				return nil, fmt.Errorf("迁移 artifact_versions 失败：%w", err)
			}
			insertedAV[r.ID] = true
			progressed = true
		}
		if !progressed {
			_ = dstDB.Close()
			return nil, errors.New("artifact_versions 版本引用存在环依赖")
		}
		remainingAV = next
	}

	for _, r := range snap.SubmissionArtifacts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO submission_artifacts(submission_id, artifact_id, version_id, project_id, channel_id) VALUES(?, ?, ?, ?, ?)`,
			r.SubmissionID, r.ArtifactID, r.VersionID, r.ProjectID, r.ChannelID); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 submission_artifacts 失败：%w", err)
		}
	}
	for _, r := range snap.ArtifactReadGrants {
		if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_read_grants(id, project_id, channel_id, thread_id, delivery_id, message_id, recipient_member_id, artifact_id, version_id, authorized_by, status, created_at, revoked_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.DeliveryID, r.MessageID, r.RecipientMemberID, r.ArtifactID, r.VersionID, r.AuthorizedBy, r.Status, r.CreatedAt, r.RevokedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 artifact_read_grants 失败：%w", err)
		}
	}
	for _, r := range snap.Decisions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO decisions(id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, kind, relay, recipient_id, source_message_id, version, question_json, version_history_json, author_member_id, author_turn_id, expires_at, status, answer_id, answer_actor_id, answer_text, answer_option_index, answer_reply_message_id, created_at, answered_at, withdrawn_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.TaskID, r.TaskRevision, r.AssignmentID, r.MandateID, r.AuthorityGeneration, r.OwnerMemberID, r.Kind, r.Relay, r.RecipientID, r.SourceMessageID, r.Version, r.QuestionJSON, r.VersionHistoryJSON, r.AuthorMemberID, r.AuthorTurnID, r.ExpiresAt, r.Status, r.AnswerID, r.AnswerActorID, r.AnswerText, r.AnswerOptionIndex, r.AnswerReplyMessageID, r.CreatedAt, r.AnsweredAt, r.WithdrawnAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 decisions 失败：%w", err)
		}
	}
	for _, r := range snap.TaskDependencies {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_dependencies(task_id, dependency_task_id, project_id, channel_id, ready_when, pinned_dependency_revision, pinned_submission_id, pinned_artifact_id, pinned_version_id, rebound_from_version_id, rebound_by, rebound_at, rebind_decision_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.TaskID, r.DependencyTaskID, r.ProjectID, r.ChannelID, r.ReadyWhen, r.PinnedDependencyRevision, r.PinnedSubmissionID, r.PinnedArtifactID, r.PinnedVersionID, r.ReboundFromVersionID, r.ReboundBy, r.ReboundAt, r.RebindDecisionID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_dependencies 失败：%w", err)
		}
	}
	for _, r := range snap.TaskLineage {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_lineage(id, project_id, channel_id, thread_id, kind, child_task_id, parent_task_id, parent_task_revision, parent_submission_id, parent_review_id, parent_mandate_id, child_mandate_id, authorization_kind, authorization_source_kind, authorization_source_id, authorization_message_id, policy_revision, parent_artifact_versions_json, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.Kind, r.ChildTaskID, r.ParentTaskID, r.ParentTaskRevision, r.ParentSubmissionID, r.ParentReviewID, r.ParentMandateID, r.ChildMandateID, r.AuthorizationKind, r.AuthorizationSourceKind, r.AuthorizationSourceID, r.AuthorizationMessageID, r.PolicyRevision, r.ParentArtifactVersionsJS, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_lineage 失败：%w", err)
		}
	}
	for _, r := range snap.TaskWorkInputs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_work_inputs(id, source_id, source_message_id, project_id, channel_id, thread_id, task_id, task_revision, mandate_id, assignment_id, worker_member_id, before_revision, before_constraint, after_revision, after_constraint, content, status, consumed_turn_id, consumed_attempt_id, consumed_at, returned_turn_id, returned_attempt_id, returned_by_member_id, return_reason, return_question, return_notice_message_id, return_disposition, return_policy_revision, return_policy_source_id, returned_at, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.SourceID, r.SourceMessageID, r.ProjectID, r.ChannelID, r.ThreadID, r.TaskID, r.TaskRevision, r.MandateID, r.AssignmentID, r.WorkerMemberID, r.BeforeRevision, r.BeforeConstraint, r.AfterRevision, r.AfterConstraint, r.Content, r.Status, r.ConsumedTurnID, r.ConsumedAttemptID, r.ConsumedAt, r.ReturnedTurnID, r.ReturnedAttemptID, r.ReturnedByMemberID, r.ReturnReason, r.ReturnQuestion, r.ReturnNoticeMessageID, r.ReturnDisposition, r.ReturnPolicyRevision, r.ReturnPolicySourceID, r.ReturnedAt, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_work_inputs 失败：%w", err)
		}
	}
	for _, r := range snap.TaskWorkDelegations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_work_delegations(id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, author_turn_id, author_attempt_id, member_id, question, allow_thread_messages, artifact_versions_json, max_delegations, ordinal, delivery_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.TaskID, r.TaskRevision, r.AssignmentID, r.MandateID, r.AuthorityGeneration, r.OwnerMemberID, r.AuthorTurnID, r.AuthorAttemptID, r.MemberID, r.Question, r.AllowThreadMessages, r.ArtifactVersionsJSON, r.MaxDelegations, r.Ordinal, r.DeliveryID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_work_delegations 失败：%w", err)
		}
	}
	for _, r := range snap.TaskWorkReports {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_work_reports(id, delegation_id, project_id, channel_id, thread_id, task_id, worker_member_id, source_turn_id, kind, summary, ordinal, delivery_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.DelegationID, r.ProjectID, r.ChannelID, r.ThreadID, r.TaskID, r.WorkerMemberID, r.SourceTurnID, r.Kind, r.Summary, r.Ordinal, r.DeliveryID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_work_reports 失败：%w", err)
		}
	}
	for _, r := range snap.TaskWorkHandbacks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_work_handbacks(id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, author_turn_id, author_attempt_id, coordinator_member_id, summary, notice_message_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.ProjectID, r.ChannelID, r.ThreadID, r.TaskID, r.TaskRevision, r.AssignmentID, r.MandateID, r.AuthorityGeneration, r.OwnerMemberID, r.AuthorTurnID, r.AuthorAttemptID, r.CoordinatorMemberID, r.Summary, r.NoticeMessageID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_work_handbacks 失败：%w", err)
		}
	}
	for _, r := range snap.ChannelDiscussions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_discussions(origin_message_id, project_id, channel_id, thread_id, root_inviter_id, max_invite_hops, max_targeted_wakes, work_return_invitation_message_id, work_return_handback_id, work_return_message_id, work_return_delivery_id, work_returned_at, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.OriginMessageID, r.ProjectID, r.ChannelID, r.ThreadID, r.RootInviterID, r.MaxInviteHops, r.MaxTargetedWakes, r.WorkReturnInvitationMessageID, r.WorkReturnHandbackID, r.WorkReturnMessageID, r.WorkReturnDeliveryID, r.WorkReturnedAt, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 channel_discussions 失败：%w", err)
		}
	}
	for _, r := range snap.ChannelDiscussionEvents {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_discussion_events(message_id, origin_message_id, project_id, channel_id, thread_id, step, source_message_id, kind, actor_id, recipient_id, delivery_id, related_invitation_id, expected_reply, message_json, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.MessageID, r.OriginMessageID, r.ProjectID, r.ChannelID, r.ThreadID, r.Step, r.SourceMessageID, r.Kind, r.ActorID, r.RecipientID, r.DeliveryID, r.RelatedInvitationID, r.ExpectedReply, r.MessageJSON, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 channel_discussion_events 失败：%w", err)
		}
	}
	for _, r := range snap.TaskConstraintImpacts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_constraint_impacts(id, input_id, project_id, channel_id, source_task_id, task_id, task_revision, kind, ref_id, notice_message_id, pin_review_id, affected_submission_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.InputID, r.ProjectID, r.ChannelID, r.SourceTaskID, r.TaskID, r.TaskRevision, r.Kind, r.RefID, r.NoticeMessageID, r.PinReviewID, r.AffectedSubmissionID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 task_constraint_impacts 失败：%w", err)
		}
	}
	for _, r := range snap.ResourceClaims {
		if _, err := tx.ExecContext(ctx, `INSERT INTO resource_claims(resource_key, project_id, channel_id, turn_id, attempt_id, holder_member_id, acquired_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			r.ResourceKey, r.ProjectID, r.ChannelID, r.TurnID, r.AttemptID, r.HolderMemberID, r.AcquiredAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 resource_claims 失败：%w", err)
		}
	}
	for _, r := range snap.ProjectExperiences {
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_experiences(id, workspace_id, project_id, channel_id, thread_id, problem, decision, component, applicable_version, conditions, original_message_id, confirmation_message_id, review_id, submission_id, task_id, artifact_id, version_id, confirmed_at, selected_at, retirement_id, retired_at, retirement_message_id, replacement_version, retirement_review_id, retirement_submission_id, retirement_task_id, retirement_artifact_id, retirement_version_id, retirement_witness_json) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.WorkspaceID, r.ProjectID, r.ChannelID, r.ThreadID, r.Problem, r.Decision, r.Component, r.ApplicableVersion, r.Conditions, r.OriginalMessageID, r.ConfirmationMessageID, r.ReviewID, r.SubmissionID, r.TaskID, r.ArtifactID, r.VersionID, r.ConfirmedAt, r.SelectedAt, r.RetirementID, r.RetiredAt, r.RetirementMessageID, r.ReplacementVersion, r.RetirementReviewID, r.RetirementSubmissionID, r.RetirementTaskID, r.RetirementArtifactID, r.RetirementVersionID, r.RetirementWitnessJSON); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 project_experiences 失败：%w", err)
		}
	}
	for _, r := range snap.IdempotencyKeys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO idempotency_keys(operation, actor_id, scope_id, idempotency_key, payload_sha256, record_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			r.Operation, r.ActorID, r.ScopeID, r.IdempotencyKey, r.PayloadSHA256, r.RecordID, r.CreatedAt); err != nil {
			_ = dstDB.Close()
			return nil, fmt.Errorf("迁移 idempotency_keys 失败：%w", err)
		}
	}

	auditPayload, _ := json.Marshal(map[string]any{
		"source_schema":   fmt.Sprintf("v%d", sourceVersion),
		"source_version":  sourceVersion,
		"target_schema":   TargetSchemaFamily,
		"schema_revision": TargetSchemaRev,
		"user_version":    TargetUserVersion,
	})
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events(id, project_id, channel_id, actor_id, event_type, entity_type, entity_id, payload_json, created_at) VALUES(?, NULL, NULL, 'system', 'schema_migrated', 'database', ?, ?, ?)`,
		"aud_mig_"+strings.ToLower(rand.Text()[:16]), TargetSchemaFamily, string(auditPayload), nowUTC()); err != nil {
		_ = dstDB.Close()
		return nil, fmt.Errorf("写入迁移审计事件失败：%w", err)
	}

	if err := tx.Commit(); err != nil {
		_ = dstDB.Close()
		return nil, fmt.Errorf("提交迁移事务失败：%w", err)
	}

	ic, fkCount, chkErr := CheckIntegrityAndFK(dstDB)
	if chkErr != nil || ic != "ok" || fkCount != 0 {
		_ = dstDB.Close()
		return nil, fmt.Errorf("迁移完整性校验失败：integrity=%s fk=%d err=%v", ic, fkCount, chkErr)
	}
	counts, cntErr := InspectSchemaCounts(dstDB)
	if cntErr != nil {
		_ = dstDB.Close()
		return nil, fmt.Errorf("迁移对象计数检查失败：%w", cntErr)
	}
	if valErr := counts.ValidateTargetV1(); valErr != nil {
		_ = dstDB.Close()
		return nil, valErr
	}
	postSnap, postErr := ExtractTargetSnapshot(dstDB)
	if postErr != nil {
		_ = dstDB.Close()
		return nil, fmt.Errorf("迁移后读取快照失败：%w", postErr)
	}
	postDigests := postSnap.Digests()
	matched, diffs := CompareDigests(preDigests, postDigests)
	if !matched {
		_ = dstDB.Close()
		return nil, fmt.Errorf("迁移前后 44 张业务表 SHA-256 不一致：%s", strings.Join(diffs, "; "))
	}

	var busy, logPages, ckpt int
	if err := dstDB.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &ckpt); err != nil {
		_ = dstDB.Close()
		return nil, fmt.Errorf("迁移临时库 wal_checkpoint 失败：%w", err)
	}
	if busy != 0 {
		_ = dstDB.Close()
		return nil, fmt.Errorf("迁移临时库 wal_checkpoint 仍被占用：busy=%d", busy)
	}
	if err := dstDB.Close(); err != nil {
		return nil, err
	}

	fSync, err := os.OpenFile(tmpPath, os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := fSync.Sync(); err != nil {
		_ = fSync.Close()
		return nil, err
	}
	if err := fSync.Close(); err != nil {
		return nil, err
	}

	if faultHook != nil {
		if err := faultHook("before_rename"); err != nil {
			return nil, err
		}
	}

	_ = os.Remove(absPath + "-wal")
	_ = os.Remove(absPath + "-shm")
	if err := os.Rename(tmpPath, absPath); err != nil {
		return nil, err
	}
	renamed = true
	_ = os.Remove(tmpPath + "-wal")
	_ = os.Remove(tmpPath + "-shm")
	if dir, err := os.Open(filepath.Dir(absPath)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}

	return &MigrationReport{
		Action:               MigrationMigrated,
		SourceVersion:        sourceVersion,
		TargetVersion:        TargetUserVersion,
		Accounting:           accounting,
		PreDigests:           preDigests,
		PostDigests:          postDigests,
		AllSHA256Matched:     true,
		IntegrityCheck:       ic,
		ForeignKeyViolations: fkCount,
		ElapsedMs:            float64(time.Since(t0).Microseconds()) / 1000.0,
	}, nil
}
