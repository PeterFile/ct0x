package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

func extractFromV48(db *sql.DB) (*DomainSnapshot, error) {
	snap := &DomainSnapshot{}
	type chScope struct {
		ChannelID string
		ProjectID string
		CreatedAt string
	}
	groupToChannel := map[string]chScope{}

	rows, err := db.Query(`SELECT id, name, is_default FROM workspaces ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("workspaces: %w", err)
	}
	for rows.Next() {
		var r WorkspaceRow
		if err := rows.Scan(&r.ID, &r.Name, &r.IsDefault); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Workspaces = append(snap.Workspaces, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT p.id, p.workspace_id, p.name, p.description,
		       coalesce(pd.path, ''), coalesce(pd.node_id, 'local'), p.created_at
		FROM projects p
		LEFT JOIN project_directories pd ON pd.project_id = p.id
		ORDER BY p.id`)
	if err != nil {
		return nil, fmt.Errorf("projects: %w", err)
	}
	for rows.Next() {
		var r ProjectRow
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.Name, &r.Description, &r.RootPath, &r.NodeID, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.DefaultPolicyTier = "chat_only"
		snap.Projects = append(snap.Projects, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, legacy_group_id, name, description, created_at FROM channels ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("channels: %w", err)
	}
	for rows.Next() {
		var r ChannelRow
		var legacyGID string
		if err := rows.Scan(&r.ID, &r.ProjectID, &legacyGID, &r.Name, &r.Description, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		groupToChannel[legacyGID] = chScope{ChannelID: r.ID, ProjectID: r.ProjectID, CreatedAt: r.CreatedAt}
		snap.Channels = append(snap.Channels, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	hasBGJoins := tableExists(db, "group_background_joins")
	memQuery := `
		SELECT m.id, c.project_id, c.id, m.name, m.role, m.provider_id, m.model,
		       m.creator_id, m.owner_id, m.status, m.workspace,
		       'manual', '', NULL, m.created_at
		FROM members m
		JOIN channels c ON c.legacy_group_id = m.group_id
		ORDER BY m.id`
	if hasBGJoins {
		memQuery = `
		SELECT m.id, c.project_id, c.id, m.name, m.role, m.provider_id, m.model,
		       m.creator_id, m.owner_id, m.status, m.workspace,
		       coalesce(j.kind, 'manual'), coalesce(j.template_id, ''), j.origin_message_id, m.created_at
		FROM members m
		JOIN channels c ON c.legacy_group_id = m.group_id
		LEFT JOIN group_background_joins j ON j.group_id = m.group_id AND j.member_id = m.id
		ORDER BY m.id`
	}
	rows, err = db.Query(memQuery)
	if err != nil {
		return nil, fmt.Errorf("channel_members: %w", err)
	}
	for rows.Next() {
		var r ChannelMemberRow
		var origMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.Name, &r.Role, &r.ProviderID, &r.Model,
			&r.CreatorID, &r.OwnerID, &r.Status, &r.Workspace, &r.JoinKind, &r.PresetTemplateID, &origMsg, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThinkingLevel = ""
		r.Lifecycle = "permanent"
		r.OriginMessageID = ptrStr(origMsg)
		snap.ChannelMembers = append(snap.ChannelMembers, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		WITH topic_keys AS (
			SELECT group_id, topic_id FROM messages
			UNION SELECT group_id, topic_id FROM conversations
			UNION SELECT group_id, topic_id FROM thread_routing_topics
			UNION SELECT group_id, topic_id FROM decision_requests
			UNION SELECT group_id, topic_id FROM project_experiences
			UNION SELECT group_id, topic_id FROM chat_policy_revisions
			UNION SELECT group_id, topic_id FROM chat_discussion_policy_revisions
			UNION SELECT group_id, topic_id FROM mandates
			UNION SELECT group_id, topic_id FROM task_successors
			UNION SELECT group_id, topic_id FROM task_work_inputs
			UNION SELECT group_id, topic_id FROM thread_state_revisions
			UNION SELECT group_id, topic_id FROM chat_repair_links
		),
		msg_min AS (
			SELECT group_id, topic_id, MIN(created_at) AS min_created_at
			FROM messages
			GROUP BY group_id, topic_id
		)
		SELECT c.project_id, c.id, tk.topic_id,
		       coalesce(trt.title, CASE WHEN tk.topic_id = '' THEN 'default' ELSE tk.topic_id END),
		       coalesce(trt.issue_id, ''),
		       trt.origin_message_id,
		       coalesce(mm.min_created_at, c.created_at)
		FROM topic_keys tk
		JOIN channels c ON c.legacy_group_id = tk.group_id
		LEFT JOIN thread_routing_topics trt ON trt.group_id = tk.group_id AND trt.topic_id = tk.topic_id
		LEFT JOIN msg_min mm ON mm.group_id = tk.group_id AND mm.topic_id = tk.topic_id`)
	if err != nil {
		return nil, fmt.Errorf("threads: %w", err)
	}
	for rows.Next() {
		var projID, chanID, topicKey, title, issueID, createdAt string
		var originMsg sql.NullString
		if err := rows.Scan(&projID, &chanID, &topicKey, &title, &issueID, &originMsg, &createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Threads = append(snap.Threads, ThreadRow{
			ID:              deterministicThreadID(chanID, topicKey),
			ProjectID:       projID,
			ChannelID:       chanID,
			TopicKey:        topicKey,
			Title:           title,
			IssueID:         issueID,
			Status:          "open",
			OriginMessageID: ptrStr(originMsg),
			CreatedAt:       createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.Threads, func(i, j int) bool { return snap.Threads[i].ID < snap.Threads[j].ID })

	hasBGBindings := tableExists(db, "group_background_bindings")
	polChQuery := `
		WITH ch_revs AS (
			SELECT group_id, revision FROM group_coordinator_binding_revisions
			UNION
			SELECT group_id, revision FROM group_dispatch_policy_revisions
		),
		ch_max AS (
			SELECT group_id, MAX(revision) AS max_rev FROM ch_revs GROUP BY group_id
		)
		SELECT c.project_id, c.id, r.revision,
		       CASE WHEN r.revision = cm.max_rev THEN 1 ELSE 0 END,
		       gcbr.member_id,
		       coalesce(gdpr.allowed_worker_ids, '[]'),
		       0,
		       c.created_at
		FROM ch_revs r
		JOIN ch_max cm ON cm.group_id = r.group_id
		JOIN channels c ON c.legacy_group_id = r.group_id
		LEFT JOIN group_coordinator_binding_revisions gcbr ON gcbr.group_id = r.group_id AND gcbr.revision = r.revision
		LEFT JOIN group_dispatch_policy_revisions gdpr ON gdpr.group_id = r.group_id AND gdpr.revision = r.revision`
	if hasBGBindings {
		polChQuery = `
		WITH ch_revs AS (
			SELECT group_id, revision FROM group_coordinator_binding_revisions
			UNION
			SELECT group_id, revision FROM group_dispatch_policy_revisions
			UNION
			SELECT group_id, 1 AS revision FROM group_background_bindings
		),
		ch_max AS (
			SELECT group_id, MAX(revision) AS max_rev FROM ch_revs GROUP BY group_id
		)
		SELECT c.project_id, c.id, r.revision,
		       CASE WHEN r.revision = cm.max_rev THEN 1 ELSE 0 END,
		       gcbr.member_id,
		       coalesce(gdpr.allowed_worker_ids, '[]'),
		       CASE WHEN gbb.group_id IS NOT NULL THEN 1 ELSE 0 END,
		       c.created_at
		FROM ch_revs r
		JOIN ch_max cm ON cm.group_id = r.group_id
		JOIN channels c ON c.legacy_group_id = r.group_id
		LEFT JOIN group_coordinator_binding_revisions gcbr ON gcbr.group_id = r.group_id AND gcbr.revision = r.revision
		LEFT JOIN group_dispatch_policy_revisions gdpr ON gdpr.group_id = r.group_id AND gdpr.revision = r.revision
		LEFT JOIN group_background_bindings gbb ON gbb.group_id = r.group_id`
	}
	rows, err = db.Query(polChQuery)
	if err != nil {
		return nil, fmt.Errorf("channel_policies (channel-wide): %w", err)
	}
	for rows.Next() {
		var projID, chanID, workersJSON, createdAt string
		var rev, isCur, allowPreset int
		var coordID sql.NullString
		if err := rows.Scan(&projID, &chanID, &rev, &isCur, &coordID, &workersJSON, &allowPreset, &createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.ChannelPolicies = append(snap.ChannelPolicies, ChannelPolicyRow{
			ID:                     fmt.Sprintf("pol_ch_%s_r%d", chanID, rev),
			ProjectID:              projID,
			ChannelID:              chanID,
			ThreadID:               nil,
			Revision:               rev,
			IsCurrent:              isCur,
			Tier:                   "chat_only",
			Enabled:                0,
			AllowPreparation:       0,
			AllowAutoText:          0,
			AllowWorkspaceChanges:  0,
			ScopeKind:              "",
			InvestigationScopeJSON: "{}",
			MaxAdmissions:          4,
			MaxInviteHops:          2,
			MaxMembers:             20,
			AllowZeroMemberPreset:  allowPreset,
			AllowZeroMemberCreate:  0,
			PresetCatalogJSON:      "[]",
			CoordinatorMemberID:    ptrStr(coordID),
			AllowedWorkerIDsJSON:   workersJSON,
			CommandSourceID:        "",
			AuthorizedBy:           "user",
			CreatedAt:              createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		WITH th_revs AS (
			SELECT group_id, topic_id, revision FROM chat_policy_revisions
			UNION
			SELECT group_id, topic_id, revision FROM chat_discussion_policy_revisions
		),
		th_max AS (
			SELECT group_id, topic_id, MAX(revision) AS max_rev FROM th_revs GROUP BY group_id, topic_id
		)
		SELECT c.project_id, c.id, r.topic_id, r.revision,
		       CASE
		         WHEN cp.revision IS NOT NULL THEN CASE WHEN cp.revision = r.revision THEN 1 ELSE 0 END
		         WHEN r.revision = tm.max_rev THEN 1 ELSE 0
		       END,
		       coalesce(cpr.enabled, 0),
		       coalesce(cpr.allow_preparation, 0),
		       CASE WHEN catpr.revision IS NOT NULL THEN 1 ELSE 0 END,
		       coalesce(cwpr.allow_workspace_changes, 0),
		       CASE
		         WHEN coalesce(cwpr.allow_workspace_changes, 0) = 1 THEN 'authorized_write'
		         WHEN cipr.revision IS NOT NULL THEN 'read_only_collab'
		         ELSE 'chat_only'
		       END,
		       coalesce(cps.scope_kind, ''),
		       coalesce(cipr.scope_json, '{}'),
		       coalesce(cpr.max_admissions, 4),
		       coalesce(cdpr.max_invite_hops, 2),
		       cpr.preauthorization_message_id,
		       coalesce(cps.command_source_id, ''),
		       coalesce(cpr.authorized_by, 'user'),
		       c.created_at
		FROM th_revs r
		JOIN th_max tm ON tm.group_id = r.group_id AND tm.topic_id = r.topic_id
		JOIN channels c ON c.legacy_group_id = r.group_id
		LEFT JOIN chat_policies cp ON cp.group_id = r.group_id AND cp.topic_id = r.topic_id
		LEFT JOIN chat_policy_revisions cpr ON cpr.group_id = r.group_id AND cpr.topic_id = r.topic_id AND cpr.revision = r.revision
		LEFT JOIN chat_policy_scopes cps ON cps.group_id = r.group_id AND cps.topic_id = r.topic_id AND cps.revision = r.revision
		LEFT JOIN chat_automatic_text_policy_revisions catpr ON catpr.group_id = r.group_id AND catpr.topic_id = r.topic_id AND catpr.revision = r.revision
		LEFT JOIN chat_workspace_policy_revisions cwpr ON cwpr.group_id = r.group_id AND cwpr.topic_id = r.topic_id AND cwpr.revision = r.revision
		LEFT JOIN chat_discussion_policy_revisions cdpr ON cdpr.group_id = r.group_id AND cdpr.topic_id = r.topic_id AND cdpr.revision = r.revision
		LEFT JOIN chat_investigation_policy_revisions cipr ON cipr.group_id = r.group_id AND cipr.topic_id = r.topic_id AND cipr.revision = r.revision`)
	if err != nil {
		return nil, fmt.Errorf("channel_policies (thread-scoped): %w", err)
	}
	for rows.Next() {
		var projID, chanID, topicKey, tier, scopeKind, invJSON, cmdSrc, authBy, createdAt string
		var rev, isCur, enabled, allowPrep, allowAuto, allowWS, maxAdm, maxHops int
		var preauthMsg sql.NullString
		if err := rows.Scan(&projID, &chanID, &topicKey, &rev, &isCur,
			&enabled, &allowPrep, &allowAuto, &allowWS, &tier,
			&scopeKind, &invJSON, &maxAdm, &maxHops, &preauthMsg, &cmdSrc, &authBy, &createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		thrID := deterministicThreadID(chanID, topicKey)
		snap.ChannelPolicies = append(snap.ChannelPolicies, ChannelPolicyRow{
			ID:                        fmt.Sprintf("pol_th_%s_r%d", thrID, rev),
			ProjectID:                 projID,
			ChannelID:                 chanID,
			ThreadID:                  &thrID,
			Revision:                  rev,
			IsCurrent:                 isCur,
			Tier:                      tier,
			Enabled:                   enabled,
			AllowPreparation:          allowPrep,
			AllowAutoText:             allowAuto,
			AllowWorkspaceChanges:     allowWS,
			ScopeKind:                 scopeKind,
			InvestigationScopeJSON:    invJSON,
			MaxAdmissions:             maxAdm,
			MaxInviteHops:             maxHops,
			MaxMembers:                20,
			AllowZeroMemberPreset:     0,
			AllowZeroMemberCreate:     0,
			PresetCatalogJSON:         "[]",
			CoordinatorMemberID:       nil,
			AllowedWorkerIDsJSON:      "[]",
			PreauthorizationMessageID: ptrStr(preauthMsg),
			CommandSourceID:           cmdSrc,
			AuthorizedBy:              authBy,
			CreatedAt:                 createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.ChannelPolicies, func(i, j int) bool { return snap.ChannelPolicies[i].ID < snap.ChannelPolicies[j].ID })

	rows, err = db.Query(`
		SELECT g.id, c.project_id, c.id, g.member_id, g.root, g.resolved_root, g.resource_key, g.scope, g.node_id, g.authorized_by, g.created_at
		FROM (
			SELECT id, group_id, member_id, root, resolved_root, resource_key, scope, node_id, authorized_by, created_at FROM workspace_grants
			UNION ALL
			SELECT id, group_id, member_id, root, resolved_root, resource_key, scope, node_id, authorized_by, created_at FROM workspace_write_grants
		) g
		JOIN channels c ON c.legacy_group_id = g.group_id
		ORDER BY g.id`)
	if err != nil {
		return nil, fmt.Errorf("workspace_grants: %w", err)
	}
	for rows.Next() {
		var r WorkspaceGrantRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.MemberID, &r.Root, &r.ResolvedRoot,
			&r.ResourceKey, &r.Scope, &r.NodeID, &r.AuthorizedBy, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.Status = "active"
		snap.WorkspaceGrants = append(snap.WorkspaceGrants, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT darg.delivery_id, c.project_id, c.id, darg.topic_id, darg.message_id, darg.recipient_id,
		       darg.artifact_id, darg.version_id, d.created_at
		FROM delivery_artifact_read_grants darg
		JOIN channels c ON c.legacy_group_id = darg.group_id
		JOIN deliveries d ON d.id = darg.delivery_id
		ORDER BY darg.delivery_id`)
	if err != nil {
		return nil, fmt.Errorf("artifact_read_grants: %w", err)
	}
	for rows.Next() {
		var delID, projID, chanID, topicKey, msgID, recID, artID, verID, createdAt string
		if err := rows.Scan(&delID, &projID, &chanID, &topicKey, &msgID, &recID, &artID, &verID, &createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		dCopy, mCopy := delID, msgID
		snap.ArtifactReadGrants = append(snap.ArtifactReadGrants, ArtifactReadGrantRow{
			ID:                "arg_" + delID,
			ProjectID:         projID,
			ChannelID:         chanID,
			ThreadID:          deterministicThreadID(chanID, topicKey),
			DeliveryID:        &dCopy,
			MessageID:         &mCopy,
			RecipientMemberID: recID,
			ArtifactID:        artID,
			VersionID:         verID,
			AuthorizedBy:      "user",
			Status:            "active",
			CreatedAt:         createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT c.project_id, c.id, tsr.topic_id, tsr.task_id, tsr.task_revision, tsr.revision,
		       CASE WHEN tsh.revision IS NOT NULL THEN 1 ELSE 0 END,
		       tsr.slot, tsr.kind, tsr.content, tsr.source_id, mcs.message_id, tsr.source_position,
		       tsr.confirmed_at, tsr.confirmed_at_correction_tip, tsr.invalidates_revision,
		       tsr.covered_through_message_id, tsr.covered_through_position
		FROM thread_state_revisions tsr
		JOIN channels c ON c.legacy_group_id = tsr.group_id
		LEFT JOIN thread_state_heads tsh
		  ON tsh.group_id = tsr.group_id AND tsh.topic_id = tsr.topic_id
		 AND tsh.task_id = tsr.task_id AND tsh.task_revision = tsr.task_revision AND tsh.revision = tsr.revision
		LEFT JOIN message_command_sources mcs ON mcs.id = tsr.source_id
		ORDER BY c.project_id, c.id, tsr.topic_id, tsr.task_id, tsr.task_revision, tsr.revision`)
	if err != nil {
		return nil, fmt.Errorf("thread_state_revisions: %w", err)
	}
	for rows.Next() {
		var r ThreadStateRevisionRow
		var topicKey string
		var srcMsg, covMsg sql.NullString
		var invRev, covPos sql.NullInt64
		if err := rows.Scan(&r.ProjectID, &r.ChannelID, &topicKey, &r.TaskID, &r.TaskRevision, &r.Revision,
			&r.IsHead, &r.Slot, &r.Kind, &r.Content, &r.SourceID, &srcMsg, &r.SourceSequence,
			&r.ConfirmedAt, &r.ConfirmedAtCorrectionTip, &invRev, &covMsg, &covPos); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.SourceMessageID = ptrStr(srcMsg)
		r.InvalidatesRevision = ptrInt(invRev)
		r.CoveredThroughMessageID = ptrStr(covMsg)
		r.CoveredThroughSequence = ptrInt64(covPos)
		snap.ThreadStateRevisions = append(snap.ThreadStateRevisions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.ThreadStateRevisions, func(i, j int) bool {
		a, b := snap.ThreadStateRevisions[i], snap.ThreadStateRevisions[j]
		if a.ProjectID != b.ProjectID {
			return a.ProjectID < b.ProjectID
		}
		if a.ChannelID != b.ChannelID {
			return a.ChannelID < b.ChannelID
		}
		if a.ThreadID != b.ThreadID {
			return a.ThreadID < b.ThreadID
		}
		if a.TaskID != b.TaskID {
			return a.TaskID < b.TaskID
		}
		if a.TaskRevision != b.TaskRevision {
			return a.TaskRevision < b.TaskRevision
		}
		return a.Revision < b.Revision
	})

	rows, err = db.Query(`
		SELECT ml.sequence, m.id, c.project_id, c.id, m.topic_id, m.sender_id,
		       coalesce((SELECT s.kind FROM message_command_sources s WHERE s.message_id = m.id ORDER BY s.id LIMIT 1), 'unknown'),
		       coalesce((SELECT s.id FROM message_command_sources s WHERE s.message_id = m.id ORDER BY s.id LIMIT 1), ''),
		       m.content,
		       coalesce(mq.quoted_message_id, trl.reply_to_message_id),
		       coalesce(mq.excerpt, ''),
		       coalesce(mq.quoted_source_kind, ''),
		       m.created_at
		FROM messages m
		JOIN message_log ml ON ml.message_id = m.id
		JOIN channels c ON c.legacy_group_id = m.group_id
		LEFT JOIN message_quotes mq ON mq.message_id = m.id
		LEFT JOIN thread_routing_links trl ON trl.message_id = m.id
		ORDER BY m.id`)
	if err != nil {
		return nil, fmt.Errorf("messages: %w", err)
	}
	for rows.Next() {
		var r MessageRow
		var topicKey string
		var replyTo sql.NullString
		if err := rows.Scan(&r.Sequence, &r.ID, &r.ProjectID, &r.ChannelID, &topicKey, &r.SenderID,
			&r.SourceKind, &r.CommandSourceID, &r.Content, &replyTo, &r.QuoteExcerpt, &r.QuotedSourceKind, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.ReplyToMessageID = ptrStr(replyTo)
		snap.Messages = append(snap.Messages, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT d.id, c.project_id, c.id, d.topic_id, d.message_id, d.recipient_id,
		       d.state, d.error, d.created_at, d.turn_id,
		       t.accepted_at, t.updated_at
		FROM deliveries d
		JOIN channels c ON c.legacy_group_id = d.group_id
		LEFT JOIN turns t ON t.id = d.turn_id
		ORDER BY d.id`)
	if err != nil {
		return nil, fmt.Errorf("deliveries: %w", err)
	}
	for rows.Next() {
		var d DeliveryRow
		var topicKey, turnID string
		var acceptedAt, turnUpdated sql.NullString
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.ChannelID, &topicKey, &d.MessageID, &d.RecipientMemberID,
			&d.State, &d.Error, &d.CreatedAt, &turnID, &acceptedAt, &turnUpdated); err != nil {
			rows.Close()
			return nil, err
		}
		d.ThreadID = deterministicThreadID(d.ChannelID, topicKey)
		if d.State == "accepted" {
			if acceptedAt.Valid {
				v := acceptedAt.String
				d.AckedAt = &v
			} else {
				v := d.CreatedAt
				d.AckedAt = &v
			}
		}
		snap.Deliveries = append(snap.Deliveries, d)

		wState := "settled"
		if d.State == "queued" {
			if turnID == "" {
				wState = "pending"
			} else {
				wState = "claimed"
			}
		}
		wUpdated := d.CreatedAt
		if turnUpdated.Valid && turnUpdated.String != "" {
			wUpdated = turnUpdated.String
		}
		snap.Wakeups = append(snap.Wakeups, WakeupRow{
			ID:         "wkp_" + d.ID,
			ProjectID:  d.ProjectID,
			ChannelID:  d.ChannelID,
			ThreadID:   d.ThreadID,
			DeliveryID: d.ID,
			MemberID:   d.RecipientMemberID,
			Reason:     "delivery",
			State:      wState,
			CreatedAt:  d.CreatedAt,
			UpdatedAt:  wUpdated,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.Wakeups, func(i, j int) bool { return snap.Wakeups[i].ID < snap.Wakeups[j].ID })

	rows, err = db.Query(`
		SELECT n.turn_id, c.project_id, c.id, conv.topic_id, n.member_id, m.provider_id,
		       t.native_session_id, n.purpose, n.profile_sha256, n.binding_json, n.native_ref_json,
		       n.resumed_from_turn_id, t.created_at, t.updated_at
		FROM native_run_bindings n
		JOIN turns t ON t.id = n.turn_id
		JOIN conversations conv ON conv.id = n.conversation_id
		JOIN channels c ON c.legacy_group_id = n.group_id
		JOIN members m ON m.id = n.member_id AND m.group_id = n.group_id
		ORDER BY n.seq ASC`)
	if err != nil {
		return nil, fmt.Errorf("sessions: %w", err)
	}
	for rows.Next() {
		var turnID, projID, chanID, topicKey, memberID, providerID, nativeSessID, purpose, createdAt, updatedAt string
		var profSHA, bindJSON, refJSON, resumedFromTurn sql.NullString
		if err := rows.Scan(&turnID, &projID, &chanID, &topicKey, &memberID, &providerID, &nativeSessID,
			&purpose, &profSHA, &bindJSON, &refJSON, &resumedFromTurn, &createdAt, &updatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		var resumedFromSess *string
		if resumedFromTurn.Valid && resumedFromTurn.String != "" {
			v := "ses_" + resumedFromTurn.String
			resumedFromSess = &v
		}
		snap.Sessions = append(snap.Sessions, SessionRow{
			ID:                   "ses_" + turnID,
			ProjectID:            projID,
			ChannelID:            chanID,
			ThreadID:             deterministicThreadID(chanID, topicKey),
			MemberID:             memberID,
			ProviderID:           providerID,
			NativeSessionID:      nativeSessID,
			Purpose:              purpose,
			ProfileSHA256:        ptrStr(profSHA),
			BindingJSON:          ptrStr(bindJSON),
			NativeRefJSON:        ptrStr(refJSON),
			ResumedFromSessionID: resumedFromSess,
			CreatedAt:            createdAt,
			UpdatedAt:            updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.Sessions, func(i, j int) bool { return snap.Sessions[i].ID < snap.Sessions[j].ID })

	rows, err = db.Query(`
		SELECT t.id, c.project_id, c.id, conv.topic_id, t.delivery_id,
		       CASE WHEN n.turn_id IS NOT NULL THEN 'ses_' || t.id ELSE NULL END,
		       t.member_id, t.claim_token, t.state, t.native_session_id,
		       t.accepted_at, t.cancel_requested_at, t.candidate_text, t.candidate_terminal,
		       t.reply_message_id, t.reason, t.receipt_json, t.created_at, t.updated_at
		FROM turns t
		JOIN conversations conv ON conv.id = t.conversation_id
		JOIN channels c ON c.legacy_group_id = t.group_id
		LEFT JOIN native_run_bindings n ON n.turn_id = t.id
		ORDER BY t.id`)
	if err != nil {
		return nil, fmt.Errorf("turns: %w", err)
	}
	for rows.Next() {
		var r TurnRow
		var topicKey string
		var sessID, accAt, cancAt sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &topicKey, &r.DeliveryID, &sessID,
			&r.MemberID, &r.ClaimToken, &r.State, &r.NativeSessionID,
			&accAt, &cancAt, &r.CandidateText, &r.CandidateTerminal,
			&r.ReplyMessageID, &r.Reason, &r.ReceiptJSON, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.WakeupID = "wkp_" + r.DeliveryID
		r.SessionID = ptrStr(sessID)
		r.AcceptedAt = ptrStr(accAt)
		r.CancelRequestedAt = ptrStr(cancAt)
		snap.Turns = append(snap.Turns, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT e.id, c.project_id, c.id, e.topic_id, e.member_id, e.idempotency_key, e.text, e.created_at
		FROM agent_run_explanations e
		JOIN channels c ON c.legacy_group_id = e.group_id
		ORDER BY e.id`)
	if err != nil {
		return nil, fmt.Errorf("run_explanations: %w", err)
	}
	for rows.Next() {
		var r RunExplanationRow
		var topicKey string
		if err := rows.Scan(&r.TurnID, &r.ProjectID, &r.ChannelID, &topicKey, &r.MemberID, &r.IdempotencyKey, &r.Text, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		snap.RunExplanations = append(snap.RunExplanations, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT t.id, c.project_id, c.id, t.title, t.description, t.acceptance,
		       t.assignee_id, t.status, t.revision, t.active_attempt_id, t.current_submission_id, t.created_at
		FROM tasks t
		JOIN channels c ON c.legacy_group_id = t.group_id
		ORDER BY t.id`)
	if err != nil {
		return nil, fmt.Errorf("tasks: %w", err)
	}
	for rows.Next() {
		var r TaskRow
		var assignee, activeAtt, curSub sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.Title, &r.Description, &r.Acceptance,
			&assignee, &r.Status, &r.Revision, &activeAtt, &curSub, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.AssigneeMemberID = ptrStr(assignee)
		r.ActiveAttemptID = ptrStr(activeAtt)
		r.CurrentSubmissionID = ptrStr(curSub)
		snap.Tasks = append(snap.Tasks, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		WITH raw_links AS (
			SELECT task_id, group_id, topic_id, 1 AS prio, 'origin' AS link_kind FROM mandates
			UNION ALL SELECT task_id, group_id, topic_id, 1, 'origin' FROM task_coordination
			UNION ALL SELECT successor_task_id, group_id, topic_id, 1, 'origin' FROM task_successors
			UNION ALL SELECT repair_task_id, group_id, topic_id, 1, 'origin' FROM chat_repair_links
			UNION ALL SELECT task_id, group_id, topic_id, 2, 'followup' FROM task_work_inputs
			UNION ALL SELECT task_id, group_id, topic_id, 2, 'followup' FROM decision_requests WHERE task_id IS NOT NULL
			UNION ALL SELECT task_id, group_id, topic_id, 3, 'reference' FROM project_experiences WHERE task_id IS NOT NULL
			UNION ALL SELECT task_id, group_id, topic_id, 3, 'reference' FROM thread_routing_links WHERE task_id IS NOT NULL
		)
		SELECT rl.task_id, c.project_id, c.id, rl.topic_id, MIN(rl.prio), t.created_at
		FROM raw_links rl
		JOIN channels c ON c.legacy_group_id = rl.group_id
		JOIN tasks t ON t.id = rl.task_id
		GROUP BY rl.task_id, c.project_id, c.id, rl.topic_id`)
	if err != nil {
		return nil, fmt.Errorf("task_thread_links: %w", err)
	}
	for rows.Next() {
		var taskID, projID, chanID, topicKey, createdAt string
		var prio int
		if err := rows.Scan(&taskID, &projID, &chanID, &topicKey, &prio, &createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		kind := "origin"
		if prio == 2 {
			kind = "followup"
		} else if prio == 3 {
			kind = "reference"
		}
		snap.TaskThreadLinks = append(snap.TaskThreadLinks, TaskThreadLinkRow{
			TaskID:    taskID,
			ThreadID:  deterministicThreadID(chanID, topicKey),
			ProjectID: projID,
			ChannelID: chanID,
			LinkKind:  kind,
			CreatedAt: createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.TaskThreadLinks, func(i, j int) bool {
		if snap.TaskThreadLinks[i].TaskID != snap.TaskThreadLinks[j].TaskID {
			return snap.TaskThreadLinks[i].TaskID < snap.TaskThreadLinks[j].TaskID
		}
		return snap.TaskThreadLinks[i].ThreadID < snap.TaskThreadLinks[j].ThreadID
	})

	rows, err = db.Query(`
		SELECT m.id, c.project_id, c.id, m.topic_id, m.task_id, m.task_revision_at_admission,
		       coalesce(tc.authority_generation, 1),
		       m.decision_id, coalesce(rd.kind, 'create_new'), coalesce(rd.reason, ''),
		       m.origin_trigger_id, ct.message_id,
		       m.authority_kind, m.authorized_by, m.strength, m.policy_revision,
		       m.objective, m.description, m.acceptance,
		       NULLIF(m.assignee_id, ''), m.dependency_ids,
		       CASE
		         WHEN tc.current_mandate_id IS NULL OR tc.current_mandate_id = m.id THEN 'active'
		         ELSE 'superseded'
		       END,
		       m.created_at
		FROM mandates m
		JOIN channels c ON c.legacy_group_id = m.group_id
		LEFT JOIN routing_decisions rd ON rd.id = m.decision_id
		LEFT JOIN coordination_triggers ct ON ct.id = m.origin_trigger_id
		LEFT JOIN task_coordination tc ON tc.task_id = m.task_id
		ORDER BY m.id`)
	if err != nil {
		return nil, fmt.Errorf("mandates: %w", err)
	}
	for rows.Next() {
		var r MandateRow
		var topicKey string
		var origMsg, assignee sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &topicKey, &r.TaskID, &r.TaskRevisionAtAdmission,
			&r.AuthorityGeneration, &r.RoutingDecisionID, &r.RoutingKind, &r.RoutingReason,
			&r.OriginTriggerID, &origMsg, &r.AuthorityKind, &r.AuthorizedBy, &r.Strength, &r.PolicyRevision,
			&r.Objective, &r.Description, &r.Acceptance, &assignee, &r.DependencyIDsJSON, &r.Status, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.OriginMessageID = ptrStr(origMsg)
		r.AssigneeMemberID = ptrStr(assignee)
		snap.Mandates = append(snap.Mandates, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT td.task_id, td.dependency_id, c.project_id, c.id,
		       coalesce(tad.ready_when, 'accepted'),
		       tad.dependency_revision, tad.submission_id, tad.artifact_id, tad.version_id,
		       t.created_at
		FROM task_dependencies td
		JOIN channels c ON c.legacy_group_id = td.group_id
		JOIN tasks t ON t.id = td.task_id
		LEFT JOIN task_artifact_dependencies tad
		  ON tad.group_id = td.group_id AND tad.task_id = td.task_id AND tad.dependency_id = td.dependency_id
		ORDER BY td.task_id, td.dependency_id`)
	if err != nil {
		return nil, fmt.Errorf("task_dependencies: %w", err)
	}
	for rows.Next() {
		var r TaskDependencyRow
		var depRev sql.NullInt64
		var pSub, pArt, pVer sql.NullString
		if err := rows.Scan(&r.TaskID, &r.DependencyTaskID, &r.ProjectID, &r.ChannelID, &r.ReadyWhen,
			&depRev, &pSub, &pArt, &pVer, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.PinnedDependencyRevision = ptrInt(depRev)
		r.PinnedSubmissionID = ptrStr(pSub)
		r.PinnedArtifactID = ptrStr(pArt)
		r.PinnedVersionID = ptrStr(pVer)
		snap.TaskDependencies = append(snap.TaskDependencies, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	repairArtMap := map[string][]map[string]string{}
	rows, err = db.Query(`SELECT repair_task_id, artifact_id, version_id FROM chat_repair_artifact_versions ORDER BY repair_task_id, artifact_id, version_id`)
	if err != nil {
		return nil, fmt.Errorf("chat_repair_artifact_versions: %w", err)
	}
	for rows.Next() {
		var rt, art, ver string
		if err := rows.Scan(&rt, &art, &ver); err != nil {
			rows.Close()
			return nil, err
		}
		repairArtMap[rt] = append(repairArtMap[rt], map[string]string{"artifact_id": art, "version_id": ver})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT crl.id, c.project_id, c.id, crl.topic_id, crl.repair_task_id, crl.parent_task_id,
		       crl.reviewed_task_revision, crl.parent_submission_id, crl.parent_review_id,
		       crl.parent_mandate_id, crl.mandate_id, crl.authorization, crl.authorization_source_kind,
		       crl.authorization_source_id, crl.authorization_message_id, crl.policy_revision, crl.created_at
		FROM chat_repair_links crl
		JOIN channels c ON c.legacy_group_id = crl.group_id
		ORDER BY crl.id`)
	if err != nil {
		return nil, fmt.Errorf("task_lineage (repairs): %w", err)
	}
	for rows.Next() {
		var r TaskLineageRow
		var topicKey string
		var authMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &topicKey, &r.ChildTaskID, &r.ParentTaskID,
			&r.ParentTaskRevision, &r.ParentSubmissionID, &r.ParentReviewID,
			&r.ParentMandateID, &r.ChildMandateID, &r.AuthorizationKind, &r.AuthorizationSourceKind,
			&r.AuthorizationSourceID, &authMsg, &r.PolicyRevision, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.Kind = "repair"
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.AuthorizationMessageID = ptrStr(authMsg)
		arts := repairArtMap[r.ChildTaskID]
		if arts == nil {
			arts = []map[string]string{}
		}
		rawArts, _ := json.Marshal(arts)
		r.ParentArtifactVersionsJS = string(rawArts)
		snap.TaskLineage = append(snap.TaskLineage, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT ts.successor_task_id, c.project_id, c.id, ts.topic_id, ts.predecessor_task_id,
		       ts.predecessor_task_revision, ts.predecessor_submission_id, ts.predecessor_review_id,
		       ts.predecessor_mandate_id, ts.successor_mandate_id, ts.source_trigger_id,
		       ts.chat_policy_revision, st.created_at
		FROM task_successors ts
		JOIN channels c ON c.legacy_group_id = ts.group_id
		JOIN tasks st ON st.id = ts.successor_task_id
		ORDER BY ts.successor_task_id`)
	if err != nil {
		return nil, fmt.Errorf("task_lineage (successors): %w", err)
	}
	for rows.Next() {
		var r TaskLineageRow
		var topicKey string
		if err := rows.Scan(&r.ChildTaskID, &r.ProjectID, &r.ChannelID, &topicKey, &r.ParentTaskID,
			&r.ParentTaskRevision, &r.ParentSubmissionID, &r.ParentReviewID,
			&r.ParentMandateID, &r.ChildMandateID, &r.AuthorizationSourceID,
			&r.PolicyRevision, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ID = "lin_succ_" + r.ChildTaskID
		r.Kind = "successor"
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.AuthorizationKind = "successor_continuation"
		r.AuthorizationSourceKind = "local_user_chat"
		r.ParentArtifactVersionsJS = "[]"
		snap.TaskLineage = append(snap.TaskLineage, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.TaskLineage, func(i, j int) bool { return snap.TaskLineage[i].ID < snap.TaskLineage[j].ID })

	rows, err = db.Query(`
		SELECT a.id, c.project_id, c.id, a.task_id, cdr.mandate_id, a.worker_member_id, a.request_id, a.decision_id,
		       CASE WHEN t.status = 'accepted' THEN 'completed' ELSE 'active' END, a.created_at
		FROM coordination_assignments a
		JOIN channels c ON c.legacy_group_id = a.group_id
		JOIN tasks t ON t.id = a.task_id
		LEFT JOIN coordination_dispatch_requests cdr ON cdr.id = a.request_id
		ORDER BY a.id`)
	if err != nil {
		return nil, fmt.Errorf("assignments: %w", err)
	}
	for rows.Next() {
		var r AssignmentRow
		var mandateID sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &mandateID, &r.WorkerMemberID,
			&r.RequestID, &r.DecisionID, &r.Status, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.MandateID = ptrStr(mandateID)
		snap.Assignments = append(snap.Assignments, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT ta.id, c.project_id, c.id, ta.task_id, ta.task_revision,
		       caa.assignment_id, ta.actor_id, ta.turn_id,
		       coalesce(t.state, CASE WHEN ts.id IS NOT NULL THEN 'succeeded' ELSE 'running' END),
		       t.cancel_requested_at, ta.created_at, coalesce(t.updated_at, ta.created_at)
		FROM task_attempts ta
		JOIN channels c ON c.legacy_group_id = ta.group_id
		LEFT JOIN coordination_assignment_attempts caa ON caa.attempt_id = ta.id
		LEFT JOIN turns t ON t.id = ta.turn_id
		LEFT JOIN task_submissions ts ON ts.attempt_id = ta.id
		ORDER BY ta.id`)
	if err != nil {
		return nil, fmt.Errorf("attempts: %w", err)
	}
	for rows.Next() {
		var r AttemptRow
		var assignID, turnID, cancAt sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision,
			&assignID, &r.ActorID, &turnID, &r.State, &cancAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.AssignmentID = ptrStr(assignID)
		r.TurnID = ptrStr(turnID)
		r.CancelRequestedAt = ptrStr(cancAt)
		snap.Attempts = append(snap.Attempts, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT twi.id, twi.source_id, mcs.message_id, c.project_id, c.id, twi.topic_id,
		       twi.task_id, twi.task_revision, twi.mandate_id, twi.assignment_id, twi.worker_member_id,
		       twi.before_revision, twi.before_constraint, twi.after_revision, twi.after_constraint,
		       twi.content,
		       CASE
		         WHEN twir.input_id IS NOT NULL THEN 'returned'
		         WHEN twic.input_id IS NOT NULL THEN 'consumed'
		         ELSE 'pending'
		       END,
		       twic.turn_id, twic.attempt_id, twic.consumed_at,
		       twir.turn_id, twir.attempt_id, twir.member_id,
		       coalesce(twir.reason, ''), coalesce(twir.question, ''), twir.notice_message_id,
		       coalesce(twir.disposition, ''), coalesce(twir.policy_revision, 0), coalesce(twir.policy_source_id, ''),
		       twir.returned_at, twi.created_at
		FROM task_work_inputs twi
		JOIN channels c ON c.legacy_group_id = twi.group_id
		LEFT JOIN message_command_sources mcs ON mcs.id = twi.source_id
		LEFT JOIN task_work_input_consumptions twic ON twic.input_id = twi.id
		LEFT JOIN task_work_input_returns twir ON twir.input_id = twi.id
		ORDER BY twi.id`)
	if err != nil {
		return nil, fmt.Errorf("task_work_inputs: %w", err)
	}
	for rows.Next() {
		var r TaskWorkInputRow
		var topicKey string
		var srcMsg, cTurn, cAtt, cAt, rTurn, rAtt, rMem, rNotice, rAt sql.NullString
		if err := rows.Scan(&r.ID, &r.SourceID, &srcMsg, &r.ProjectID, &r.ChannelID, &topicKey,
			&r.TaskID, &r.TaskRevision, &r.MandateID, &r.AssignmentID, &r.WorkerMemberID,
			&r.BeforeRevision, &r.BeforeConstraint, &r.AfterRevision, &r.AfterConstraint,
			&r.Content, &r.Status,
			&cTurn, &cAtt, &cAt, &rTurn, &rAtt, &rMem,
			&r.ReturnReason, &r.ReturnQuestion, &rNotice,
			&r.ReturnDisposition, &r.ReturnPolicyRevision, &r.ReturnPolicySourceID,
			&rAt, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.SourceMessageID = ptrStr(srcMsg)
		r.ConsumedTurnID = ptrStr(cTurn)
		r.ConsumedAttemptID = ptrStr(cAtt)
		r.ConsumedAt = ptrStr(cAt)
		r.ReturnedTurnID = ptrStr(rTurn)
		r.ReturnedAttemptID = ptrStr(rAtt)
		r.ReturnedByMemberID = ptrStr(rMem)
		r.ReturnNoticeMessageID = ptrStr(rNotice)
		r.ReturnedAt = ptrStr(rAt)
		snap.TaskWorkInputs = append(snap.TaskWorkInputs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT tci.id, tci.input_id, c.project_id, c.id, tci.source_task_id, tci.task_id, tci.task_revision,
		       tci.kind, tci.ref_id, tci.notice_message_id, tci.pin_review_id, tci.affected_submission_id, tci.created_at
		FROM task_constraint_impacts tci
		JOIN channels c ON c.legacy_group_id = tci.group_id
		ORDER BY tci.id`)
	if err != nil {
		return nil, fmt.Errorf("task_constraint_impacts: %w", err)
	}
	for rows.Next() {
		var r TaskConstraintImpactRow
		var nMsg, pRev, aSub sql.NullString
		if err := rows.Scan(&r.ID, &r.InputID, &r.ProjectID, &r.ChannelID, &r.SourceTaskID, &r.TaskID, &r.TaskRevision,
			&r.Kind, &r.RefID, &nMsg, &pRev, &aSub, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.NoticeMessageID = ptrStr(nMsg)
		r.PinReviewID = ptrStr(pRev)
		r.AffectedSubmissionID = ptrStr(aSub)
		snap.TaskConstraintImpacts = append(snap.TaskConstraintImpacts, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT s.id, c.project_id, c.id, s.task_id, s.task_revision, s.attempt_id, s.summary, s.submitted_by, csn.message_id, s.created_at
		FROM task_submissions s
		JOIN channels c ON c.legacy_group_id = s.group_id
		LEFT JOIN chat_submission_notices csn ON csn.submission_id = s.id
		ORDER BY s.id`)
	if err != nil {
		return nil, fmt.Errorf("submissions: %w", err)
	}
	for rows.Next() {
		var r SubmissionRow
		var noticeMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision, &r.AttemptID, &r.Summary, &r.SubmittedBy, &noticeMsg, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.NoticeMessageID = ptrStr(noticeMsg)
		snap.Submissions = append(snap.Submissions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT r.id, c.project_id, c.id, r.task_id, r.task_revision, r.submission_id, r.outcome, r.reviewed_by, r.reason, crn.message_id, r.created_at
		FROM task_review_decisions r
		JOIN channels c ON c.legacy_group_id = r.group_id
		LEFT JOIN chat_review_notices crn ON crn.review_id = r.id
		ORDER BY r.id`)
	if err != nil {
		return nil, fmt.Errorf("reviews: %w", err)
	}
	for rows.Next() {
		var r ReviewRow
		var noticeMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision, &r.SubmissionID, &r.Outcome, &r.ReviewedBy, &r.Reason, &noticeMsg, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.NoticeMessageID = ptrStr(noticeMsg)
		snap.Reviews = append(snap.Reviews, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT a.id, c.project_id, c.id, a.name, a.current_version_id, a.created_at
		FROM artifacts a
		JOIN channels c ON c.legacy_group_id = a.group_id
		ORDER BY a.id`)
	if err != nil {
		return nil, fmt.Errorf("artifacts: %w", err)
	}
	for rows.Next() {
		var r ArtifactRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.Name, &r.CurrentVersionID, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Artifacts = append(snap.Artifacts, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT v.id, v.artifact_id, c.project_id, c.id, v.source_task_id,
		       wap.operation_id, coalesce(wap.idempotency_key, ''),
		       v.author_id, v.blob_hash, v.size, v.expected_version_id, v.observed_version_id, v.applied, v.created_at
		FROM artifact_versions v
		JOIN channels c ON c.legacy_group_id = v.group_id
		LEFT JOIN worker_artifact_publications wap ON wap.version_id = v.id
		ORDER BY v.id`)
	if err != nil {
		return nil, fmt.Errorf("artifact_versions: %w", err)
	}
	for rows.Next() {
		var r ArtifactVersionRow
		var srcTask, srcOp, expV, obsV sql.NullString
		if err := rows.Scan(&r.ID, &r.ArtifactID, &r.ProjectID, &r.ChannelID, &srcTask,
			&srcOp, &r.PublicationIdempotencyKey,
			&r.AuthorID, &r.BlobHash, &r.Size, &expV, &obsV, &r.Applied, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.SourceTaskID = ptrStr(srcTask)
		r.SourceOperationID = ptrStr(srcOp)
		r.ExpectedVersionID = ptrStr(expV)
		r.ObservedVersionID = ptrStr(obsV)
		snap.ArtifactVersions = append(snap.ArtifactVersions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT sa.submission_id, sa.artifact_id, sa.version_id, c.project_id, c.id
		FROM task_submission_artifacts sa
		JOIN channels c ON c.legacy_group_id = sa.group_id
		ORDER BY sa.submission_id, sa.artifact_id, sa.version_id`)
	if err != nil {
		return nil, fmt.Errorf("submission_artifacts: %w", err)
	}
	for rows.Next() {
		var r SubmissionArtifactRow
		if err := rows.Scan(&r.SubmissionID, &r.ArtifactID, &r.VersionID, &r.ProjectID, &r.ChannelID); err != nil {
			rows.Close()
			return nil, err
		}
		snap.SubmissionArtifacts = append(snap.SubmissionArtifacts, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT dr.id, c.project_id, c.id, dr.topic_id, dr.task_id, dr.assignment_id,
		       dr.kind, dr.relay, dr.recipient_id, dr.source_message_id,
		       drv.version, drv.question_json, drv.author_member_id, drv.author_turn_id,
		       CASE
		         WHEN da.id IS NOT NULL THEN 'answered'
		         WHEN dr.withdrawn_at IS NOT NULL THEN 'withdrawn'
		         ELSE 'open'
		       END,
		       da.id, da.actor_id, da.text, da.option_index, da.reply_message_id,
		       dr.created_at, da.created_at, dr.withdrawn_at
		FROM decision_requests dr
		JOIN channels c ON c.legacy_group_id = dr.group_id
		JOIN decision_request_versions drv ON drv.request_id = dr.id
		     AND drv.version = (SELECT MAX(v2.version) FROM decision_request_versions v2 WHERE v2.request_id = dr.id)
		LEFT JOIN decision_answers da ON da.request_id = dr.id
		ORDER BY dr.id`)
	if err != nil {
		return nil, fmt.Errorf("decisions: %w", err)
	}
	for rows.Next() {
		var r DecisionRow
		var topicKey string
		var taskID, assignID, authTurn, ansID, ansActor, ansText, ansReply, ansAt, withAt sql.NullString
		var ansOpt sql.NullInt64
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &topicKey, &taskID, &assignID,
			&r.Kind, &r.Relay, &r.RecipientID, &r.SourceMessageID,
			&r.Version, &r.QuestionJSON, &r.AuthorMemberID, &authTurn, &r.Status,
			&ansID, &ansActor, &ansText, &ansOpt, &ansReply,
			&r.CreatedAt, &ansAt, &withAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.TaskID = ptrStr(taskID)
		r.AssignmentID = ptrStr(assignID)
		r.AuthorTurnID = ptrStr(authTurn)
		r.AnswerID = ptrStr(ansID)
		r.AnswerActorID = ptrStr(ansActor)
		r.AnswerText = ptrStr(ansText)
		r.AnswerOptionIndex = ptrInt(ansOpt)
		r.AnswerReplyMessageID = ptrStr(ansReply)
		r.AnsweredAt = ptrStr(ansAt)
		r.WithdrawnAt = ptrStr(withAt)
		snap.Decisions = append(snap.Decisions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT rc.resource_key, c.project_id, c.id, rc.turn_id,
		       (SELECT ta.id FROM task_attempts ta WHERE ta.turn_id = rc.turn_id ORDER BY ta.id LIMIT 1),
		       t.member_id, t.created_at
		FROM resource_claims rc
		JOIN turns t ON t.id = rc.turn_id
		JOIN channels c ON c.legacy_group_id = t.group_id
		ORDER BY rc.resource_key`)
	if err != nil {
		return nil, fmt.Errorf("resource_claims: %w", err)
	}
	for rows.Next() {
		var r ResourceClaimRow
		var attID sql.NullString
		if err := rows.Scan(&r.ResourceKey, &r.ProjectID, &r.ChannelID, &r.TurnID, &attID, &r.HolderMemberID, &r.AcquiredAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.AttemptID = ptrStr(attID)
		snap.ResourceClaims = append(snap.ResourceClaims, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT o.sequence, o.id, c.project_id, c.id, o.task_id, o.task_revision, o.assignment_id,
		       o.attempt_id, o.turn_id, o.member_id, o.resource_key, o.idempotency_key,
		       o.relative_path, o.kind, o.expected_hash, o.after_hash, o.after_size,
		       o.preimage_exists, o.preimage_hash, o.preimage_size,
		       coalesce(r.outcome, 'pending'), coalesce(r.observed_hash, ''), coalesce(r.observed_size, 0),
		       coalesce(r.error_code, ''), o.created_at, r.finished_at
		FROM workspace_operations o
		JOIN channels c ON c.legacy_group_id = o.group_id
		LEFT JOIN workspace_operation_receipts r ON r.operation_id = o.id
		ORDER BY o.id`)
	if err != nil {
		return nil, fmt.Errorf("workspace_operations: %w", err)
	}
	for rows.Next() {
		var r WorkspaceOpRow
		var finAt sql.NullString
		if err := rows.Scan(&r.Sequence, &r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision,
			&r.AssignmentID, &r.AttemptID, &r.TurnID, &r.MemberID, &r.ResourceKey, &r.IdempotencyKey,
			&r.RelativePath, &r.Kind, &r.ExpectedHash, &r.AfterHash, &r.AfterSize,
			&r.PreimageExists, &r.PreimageHash, &r.PreimageSize,
			&r.Outcome, &r.ObservedHash, &r.ObservedSize, &r.ErrorCode, &r.CreatedAt, &finAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.FinishedAt = ptrStr(finAt)
		snap.WorkspaceOperations = append(snap.WorkspaceOperations, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`
		SELECT pe.id, pe.workspace_id, pe.project_id, pe.channel_id, pe.topic_id, pe.problem, pe.decision,
		       pe.component, pe.applicable_version, pe.conditions, pe.original_message_id,
		       pe.confirmation_message_id, pe.review_id, pe.submission_id, pe.task_id, pe.artifact_id, pe.version_id,
		       pe.confirmed_at, pe.selected_at,
		       per.id, per.retired_at, per.message_id, coalesce(per.replacement_version, ''),
		       per.review_id, per.submission_id, per.task_id, per.artifact_id, per.version_id,
		       pew.receipt
		FROM project_experiences pe
		LEFT JOIN project_experience_retirements per ON per.experience_id = pe.id
		LEFT JOIN project_experience_retirement_witnesses pew ON pew.experience_id = pe.id
		ORDER BY pe.id`)
	if err != nil {
		return nil, fmt.Errorf("project_experiences: %w", err)
	}
	for rows.Next() {
		var r ProjectExperienceRow
		var topicKey string
		var confMsg, revID, subID, taskID, artID, verID sql.NullString
		var retID, retAt, retMsg, retRev, retSub, retTask, retArt, retVer, retWit sql.NullString
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.ProjectID, &r.ChannelID, &topicKey,
			&r.Problem, &r.Decision, &r.Component, &r.ApplicableVersion, &r.Conditions,
			&r.OriginalMessageID, &confMsg, &revID, &subID, &taskID, &artID, &verID,
			&r.ConfirmedAt, &r.SelectedAt,
			&retID, &retAt, &retMsg, &r.ReplacementVersion,
			&retRev, &retSub, &retTask, &retArt, &retVer, &retWit); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = deterministicThreadID(r.ChannelID, topicKey)
		r.ConfirmationMessageID = ptrStr(confMsg)
		r.ReviewID = ptrStr(revID)
		r.SubmissionID = ptrStr(subID)
		r.TaskID = ptrStr(taskID)
		r.ArtifactID = ptrStr(artID)
		r.VersionID = ptrStr(verID)
		r.RetirementID = ptrStr(retID)
		r.RetiredAt = ptrStr(retAt)
		r.RetirementMessageID = ptrStr(retMsg)
		r.RetirementReviewID = ptrStr(retRev)
		r.RetirementSubmissionID = ptrStr(retSub)
		r.RetirementTaskID = ptrStr(retTask)
		r.RetirementArtifactID = ptrStr(retArt)
		r.RetirementVersionID = ptrStr(retVer)
		r.RetirementWitnessJSON = ptrStr(retWit)
		snap.ProjectExperiences = append(snap.ProjectExperiences, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT operation, actor_id, group_id, idempotency_key, payload, record_id FROM mutation_idempotency ORDER BY operation, actor_id, group_id, idempotency_key`)
	if err != nil {
		return nil, fmt.Errorf("idempotency_keys: %w", err)
	}
	for rows.Next() {
		var op, actor, gid, key, recID string
		var payload []byte
		if err := rows.Scan(&op, &actor, &gid, &key, &payload, &recID); err != nil {
			rows.Close()
			return nil, err
		}
		scopeID := gid
		createdAt := "1970-01-01T00:00:00.000000000Z"
		if ch, ok := groupToChannel[gid]; ok {
			scopeID = ch.ChannelID
			createdAt = ch.CreatedAt
		}
		sum := sha256.Sum256(payload)
		snap.IdempotencyKeys = append(snap.IdempotencyKeys, IdempotencyKeyRow{
			Operation:      op,
			ActorID:        actor,
			ScopeID:        scopeID,
			IdempotencyKey: key,
			PayloadSHA256:  hex.EncodeToString(sum[:]),
			RecordID:       recID,
			CreatedAt:      createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	sort.Slice(snap.IdempotencyKeys, func(i, j int) bool {
		a, b := snap.IdempotencyKeys[i], snap.IdempotencyKeys[j]
		if a.Operation != b.Operation {
			return a.Operation < b.Operation
		}
		if a.ActorID != b.ActorID {
			return a.ActorID < b.ActorID
		}
		if a.ScopeID != b.ScopeID {
			return a.ScopeID < b.ScopeID
		}
		return a.IdempotencyKey < b.IdempotencyKey
	})

	return snap, nil
}
