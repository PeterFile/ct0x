package store

import (
	"database/sql"
)

func ExtractTargetSnapshot(db *sql.DB) (*DomainSnapshot, error) {
	snap := &DomainSnapshot{}

	rows, err := db.Query(`SELECT id, name, is_default FROM workspaces ORDER BY id`)
	if err != nil {
		return nil, err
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

	rows, err = db.Query(`SELECT id, workspace_id, name, description, root_path, node_id, default_policy_tier, created_at FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ProjectRow
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.Name, &r.Description, &r.RootPath, &r.NodeID, &r.DefaultPolicyTier, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Projects = append(snap.Projects, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, name, description, created_at FROM channels ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ChannelRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Name, &r.Description, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Channels = append(snap.Channels, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, name, role, provider_id, model, thinking_level, lifecycle, creator_id, owner_id, status, workspace, join_kind, preset_template_id, origin_message_id, created_at FROM channel_members ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ChannelMemberRow
		var origMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.Name, &r.Role, &r.ProviderID, &r.Model, &r.ThinkingLevel, &r.Lifecycle, &r.CreatorID, &r.OwnerID, &r.Status, &r.Workspace, &r.JoinKind, &r.PresetTemplateID, &origMsg, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.OriginMessageID = ptrStr(origMsg)
		snap.ChannelMembers = append(snap.ChannelMembers, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, revision, is_current, tier, enabled, allow_preparation, allow_auto_text, allow_workspace_changes, scope_kind, investigation_scope_json, max_admissions, max_invite_hops, max_members, allow_zero_member_preset, allow_zero_member_create, preset_catalog_json, coordinator_member_id, allowed_worker_ids_json, preauthorization_message_id, command_source_id, authorized_by, created_at FROM channel_policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ChannelPolicyRow
		var tid, coord, preauth sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &tid, &r.Revision, &r.IsCurrent, &r.Tier, &r.Enabled, &r.AllowPreparation, &r.AllowAutoText, &r.AllowWorkspaceChanges, &r.ScopeKind, &r.InvestigationScopeJSON, &r.MaxAdmissions, &r.MaxInviteHops, &r.MaxMembers, &r.AllowZeroMemberPreset, &r.AllowZeroMemberCreate, &r.PresetCatalogJSON, &coord, &r.AllowedWorkerIDsJSON, &preauth, &r.CommandSourceID, &r.AuthorizedBy, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ThreadID = ptrStr(tid)
		r.CoordinatorMemberID = ptrStr(coord)
		r.PreauthorizationMessageID = ptrStr(preauth)
		snap.ChannelPolicies = append(snap.ChannelPolicies, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, member_id, root, resolved_root, resource_key, scope, node_id, authorized_by, status, created_at, revoked_at, revoked_by FROM workspace_grants ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r WorkspaceGrantRow
		var revAt, revBy sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.MemberID, &r.Root, &r.ResolvedRoot, &r.ResourceKey, &r.Scope, &r.NodeID, &r.AuthorizedBy, &r.Status, &r.CreatedAt, &revAt, &revBy); err != nil {
			rows.Close()
			return nil, err
		}
		r.RevokedAt = ptrStr(revAt)
		r.RevokedBy = ptrStr(revBy)
		snap.WorkspaceGrants = append(snap.WorkspaceGrants, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, delivery_id, message_id, recipient_member_id, artifact_id, version_id, authorized_by, status, created_at, revoked_at FROM artifact_read_grants ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ArtifactReadGrantRow
		var dID, mID, revAt sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &dID, &mID, &r.RecipientMemberID, &r.ArtifactID, &r.VersionID, &r.AuthorizedBy, &r.Status, &r.CreatedAt, &revAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.DeliveryID = ptrStr(dID)
		r.MessageID = ptrStr(mID)
		r.RevokedAt = ptrStr(revAt)
		snap.ArtifactReadGrants = append(snap.ArtifactReadGrants, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, topic_key, title, issue_id, status, origin_message_id, created_at FROM threads ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ThreadRow
		var orig sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TopicKey, &r.Title, &r.IssueID, &r.Status, &orig, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.OriginMessageID = ptrStr(orig)
		snap.Threads = append(snap.Threads, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT project_id, channel_id, thread_id, task_id, task_revision, revision, is_head, slot, kind, content, source_id, source_message_id, source_sequence, confirmed_at, confirmed_at_correction_tip, invalidates_revision, covered_through_message_id, covered_through_sequence FROM thread_state_revisions ORDER BY project_id, channel_id, thread_id, task_id, task_revision, revision`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ThreadStateRevisionRow
		var srcMsg, covMsg sql.NullString
		var invRev, covSeq sql.NullInt64
		if err := rows.Scan(&r.ProjectID, &r.ChannelID, &r.ThreadID, &r.TaskID, &r.TaskRevision, &r.Revision, &r.IsHead, &r.Slot, &r.Kind, &r.Content, &r.SourceID, &srcMsg, &r.SourceSequence, &r.ConfirmedAt, &r.ConfirmedAtCorrectionTip, &invRev, &covMsg, &covSeq); err != nil {
			rows.Close()
			return nil, err
		}
		r.SourceMessageID = ptrStr(srcMsg)
		r.InvalidatesRevision = ptrInt(invRev)
		r.CoveredThroughMessageID = ptrStr(covMsg)
		r.CoveredThroughSequence = ptrInt64(covSeq)
		snap.ThreadStateRevisions = append(snap.ThreadStateRevisions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT sequence, id, project_id, channel_id, command_message_id, target_message_id, original_thread_id, previous_thread_id, effective_thread_id, question, created_at FROM thread_corrections ORDER BY sequence ASC`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ThreadCorrectionRow
		var tgtMsg, origThr, prevThr, effThr sql.NullString
		if err := rows.Scan(&r.Sequence, &r.ID, &r.ProjectID, &r.ChannelID, &r.CommandMessageID, &tgtMsg, &origThr, &prevThr, &effThr, &r.Question, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.TargetMessageID = ptrStr(tgtMsg)
		r.OriginalThreadID = ptrStr(origThr)
		r.PreviousThreadID = ptrStr(prevThr)
		r.EffectiveThreadID = ptrStr(effThr)
		snap.ThreadCorrections = append(snap.ThreadCorrections, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, command_source_id, content, reply_to_message_id, quote_excerpt, quoted_source_kind, created_at FROM messages ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r MessageRow
		var rep sql.NullString
		if err := rows.Scan(&r.Sequence, &r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.SenderID, &r.SourceKind, &r.CommandSourceID, &r.Content, &rep, &r.QuoteExcerpt, &r.QuotedSourceKind, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ReplyToMessageID = ptrStr(rep)
		snap.Messages = append(snap.Messages, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, error, created_at, acked_at FROM deliveries ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r DeliveryRow
		var ack sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.MessageID, &r.RecipientMemberID, &r.State, &r.Error, &r.CreatedAt, &ack); err != nil {
			rows.Close()
			return nil, err
		}
		r.AckedAt = ptrStr(ack)
		snap.Deliveries = append(snap.Deliveries, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, delivery_id, member_id, reason, state, created_at, updated_at FROM wakeups ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r WakeupRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.DeliveryID, &r.MemberID, &r.Reason, &r.State, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Wakeups = append(snap.Wakeups, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT sequence, message_id, source_id, project_id, channel_id, thread_id, state, delivery_id, recipient_member_id, route_kind, join_notice_message_id, completed_at, created_at FROM channel_dispatch_intents ORDER BY sequence ASC`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ChannelDispatchIntentRow
		var delID, recID, routeKind, joinMsg, compAt sql.NullString
		if err := rows.Scan(&r.Sequence, &r.MessageID, &r.SourceID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.State, &delID, &recID, &routeKind, &joinMsg, &compAt, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.DeliveryID = ptrStr(delID)
		r.RecipientMemberID = ptrStr(recID)
		r.RouteKind = ptrStr(routeKind)
		r.JoinNoticeMessageID = ptrStr(joinMsg)
		r.CompletedAt = ptrStr(compAt)
		snap.ChannelDispatchIntents = append(snap.ChannelDispatchIntents, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT origin_message_id, project_id, channel_id, thread_id, root_inviter_id, max_invite_hops, max_targeted_wakes, work_return_invitation_message_id, work_return_handback_id, work_return_message_id, work_return_delivery_id, work_returned_at, created_at FROM channel_discussions ORDER BY origin_message_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ChannelDiscussionRow
		var wrInv, wrHB, wrMsg, wrDel, wrAt sql.NullString
		if err := rows.Scan(&r.OriginMessageID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.RootInviterID, &r.MaxInviteHops, &r.MaxTargetedWakes, &wrInv, &wrHB, &wrMsg, &wrDel, &wrAt, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.WorkReturnInvitationMessageID = ptrStr(wrInv)
		r.WorkReturnHandbackID = ptrStr(wrHB)
		r.WorkReturnMessageID = ptrStr(wrMsg)
		r.WorkReturnDeliveryID = ptrStr(wrDel)
		r.WorkReturnedAt = ptrStr(wrAt)
		snap.ChannelDiscussions = append(snap.ChannelDiscussions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT message_id, origin_message_id, project_id, channel_id, thread_id, step, source_message_id, kind, actor_id, recipient_id, delivery_id, related_invitation_id, expected_reply, message_json, created_at FROM channel_discussion_events ORDER BY origin_message_id, step ASC`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ChannelDiscussionEventRow
		var recID, delID, relInv sql.NullString
		if err := rows.Scan(&r.MessageID, &r.OriginMessageID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.Step, &r.SourceMessageID, &r.Kind, &r.ActorID, &recID, &delID, &relInv, &r.ExpectedReply, &r.MessageJSON, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.RecipientID = ptrStr(recID)
		r.DeliveryID = ptrStr(delID)
		r.RelatedInvitationID = ptrStr(relInv)
		snap.ChannelDiscussionEvents = append(snap.ChannelDiscussionEvents, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, member_id, provider_id, native_session_id, purpose, profile_sha256, binding_json, native_ref_json, resumed_from_session_id, created_at, updated_at FROM sessions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r SessionRow
		var ps, bj, nj, rf sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.MemberID, &r.ProviderID, &r.NativeSessionID, &r.Purpose, &ps, &bj, &nj, &rf, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ProfileSHA256 = ptrStr(ps)
		r.BindingJSON = ptrStr(bj)
		r.NativeRefJSON = ptrStr(nj)
		r.ResumedFromSessionID = ptrStr(rf)
		snap.Sessions = append(snap.Sessions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, name, source_kind, source_uri, content_sha256, metadata_json, created_at FROM skill_snapshots ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r SkillSnapshotRow
		var pid, cid sql.NullString
		if err := rows.Scan(&r.ID, &pid, &cid, &r.Name, &r.SourceKind, &r.SourceURI, &r.ContentSHA256, &r.MetadataJSON, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.ProjectID = ptrStr(pid)
		r.ChannelID = ptrStr(cid)
		snap.SkillSnapshots = append(snap.SkillSnapshots, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, native_session_id, external_pid, external_pgid, external_process_started_at, external_boot_id, accepted_at, cancel_requested_at, candidate_text, candidate_terminal, reply_message_id, reason, receipt_json, created_at, updated_at FROM turns ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TurnRow
		var sid, acc, canc sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.DeliveryID, &r.WakeupID, &sid, &r.MemberID, &r.ClaimToken, &r.State, &r.NativeSessionID, &r.ExternalPID, &r.ExternalPGID, &r.ExternalProcessStartedAt, &r.ExternalBootID, &acc, &canc, &r.CandidateText, &r.CandidateTerminal, &r.ReplyMessageID, &r.Reason, &r.ReceiptJSON, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.SessionID = ptrStr(sid)
		r.AcceptedAt = ptrStr(acc)
		r.CancelRequestedAt = ptrStr(canc)
		snap.Turns = append(snap.Turns, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT turn_id, skill_snapshot_id, loaded_at FROM turn_skill_bindings ORDER BY turn_id, skill_snapshot_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TurnSkillBindingRow
		if err := rows.Scan(&r.TurnID, &r.SkillSnapshotID, &r.LoadedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.TurnSkillBindings = append(snap.TurnSkillBindings, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT turn_id, project_id, channel_id, thread_id, member_id, idempotency_key, text, created_at FROM run_explanations ORDER BY turn_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r RunExplanationRow
		if err := rows.Scan(&r.TurnID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.MemberID, &r.IdempotencyKey, &r.Text, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.RunExplanations = append(snap.RunExplanations, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, title, description, acceptance, assignee_member_id, status, revision, active_attempt_id, current_submission_id, cancelled_at, cancel_reason, created_at FROM tasks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskRow
		var ass, act, cur, cancAt sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.Title, &r.Description, &r.Acceptance, &ass, &r.Status, &r.Revision, &act, &cur, &cancAt, &r.CancelReason, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.AssigneeMemberID = ptrStr(ass)
		r.ActiveAttemptID = ptrStr(act)
		r.CurrentSubmissionID = ptrStr(cur)
		r.CancelledAt = ptrStr(cancAt)
		snap.Tasks = append(snap.Tasks, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT task_id, thread_id, project_id, channel_id, link_kind, created_at FROM task_thread_links ORDER BY task_id, thread_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskThreadLinkRow
		if err := rows.Scan(&r.TaskID, &r.ThreadID, &r.ProjectID, &r.ChannelID, &r.LinkKind, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.TaskThreadLinks = append(snap.TaskThreadLinks, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, task_id, task_revision_at_admission, authority_generation, routing_decision_id, routing_kind, routing_reason, origin_trigger_id, origin_message_id, authority_kind, authorized_by, strength, policy_revision, objective, description, acceptance, assignee_member_id, dependency_ids_json, status, revoked_at, revoked_by, revoke_reason, created_at FROM mandates ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r MandateRow
		var origMsg, ass, revAt, revBy sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.TaskID, &r.TaskRevisionAtAdmission, &r.AuthorityGeneration, &r.RoutingDecisionID, &r.RoutingKind, &r.RoutingReason, &r.OriginTriggerID, &origMsg, &r.AuthorityKind, &r.AuthorizedBy, &r.Strength, &r.PolicyRevision, &r.Objective, &r.Description, &r.Acceptance, &ass, &r.DependencyIDsJSON, &r.Status, &revAt, &revBy, &r.RevokeReason, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.OriginMessageID = ptrStr(origMsg)
		r.AssigneeMemberID = ptrStr(ass)
		r.RevokedAt = ptrStr(revAt)
		r.RevokedBy = ptrStr(revBy)
		snap.Mandates = append(snap.Mandates, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT task_id, dependency_task_id, project_id, channel_id, ready_when, pinned_dependency_revision, pinned_submission_id, pinned_artifact_id, pinned_version_id, rebound_from_version_id, rebound_by, rebound_at, rebind_decision_id, created_at FROM task_dependencies ORDER BY task_id, dependency_task_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskDependencyRow
		var depRev sql.NullInt64
		var pSub, pArt, pVer, rFrom, rBy, rAt, rDec sql.NullString
		if err := rows.Scan(&r.TaskID, &r.DependencyTaskID, &r.ProjectID, &r.ChannelID, &r.ReadyWhen, &depRev, &pSub, &pArt, &pVer, &rFrom, &rBy, &rAt, &rDec, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.PinnedDependencyRevision = ptrInt(depRev)
		r.PinnedSubmissionID = ptrStr(pSub)
		r.PinnedArtifactID = ptrStr(pArt)
		r.PinnedVersionID = ptrStr(pVer)
		r.ReboundFromVersionID = ptrStr(rFrom)
		r.ReboundBy = ptrStr(rBy)
		r.ReboundAt = ptrStr(rAt)
		r.RebindDecisionID = ptrStr(rDec)
		snap.TaskDependencies = append(snap.TaskDependencies, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, kind, child_task_id, parent_task_id, parent_task_revision, parent_submission_id, parent_review_id, parent_mandate_id, child_mandate_id, authorization_kind, authorization_source_kind, authorization_source_id, authorization_message_id, policy_revision, parent_artifact_versions_json, created_at FROM task_lineage ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskLineageRow
		var authMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.Kind, &r.ChildTaskID, &r.ParentTaskID, &r.ParentTaskRevision, &r.ParentSubmissionID, &r.ParentReviewID, &r.ParentMandateID, &r.ChildMandateID, &r.AuthorizationKind, &r.AuthorizationSourceKind, &r.AuthorizationSourceID, &authMsg, &r.PolicyRevision, &r.ParentArtifactVersionsJS, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.AuthorizationMessageID = ptrStr(authMsg)
		snap.TaskLineage = append(snap.TaskLineage, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, task_id, mandate_id, worker_member_id, request_id, decision_id, status, created_at, ended_at FROM assignments ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r AssignmentRow
		var mid, endAt sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &mid, &r.WorkerMemberID, &r.RequestID, &r.DecisionID, &r.Status, &r.CreatedAt, &endAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.MandateID = ptrStr(mid)
		r.EndedAt = ptrStr(endAt)
		snap.Assignments = append(snap.Assignments, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, task_id, task_revision, assignment_id, actor_id, turn_id, state, cancel_requested_at, created_at, updated_at FROM attempts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r AttemptRow
		var aid, tid, canc sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision, &aid, &r.ActorID, &tid, &r.State, &canc, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.AssignmentID = ptrStr(aid)
		r.TurnID = ptrStr(tid)
		r.CancelRequestedAt = ptrStr(canc)
		snap.Attempts = append(snap.Attempts, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, source_id, source_message_id, project_id, channel_id, thread_id, task_id, task_revision, mandate_id, assignment_id, worker_member_id, before_revision, before_constraint, after_revision, after_constraint, content, status, consumed_turn_id, consumed_attempt_id, consumed_at, returned_turn_id, returned_attempt_id, returned_by_member_id, return_reason, return_question, return_notice_message_id, return_disposition, return_policy_revision, return_policy_source_id, returned_at, created_at FROM task_work_inputs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskWorkInputRow
		var srcMsg, cTurn, cAtt, cAt, rTurn, rAtt, rMem, rNotice, rAt sql.NullString
		if err := rows.Scan(&r.ID, &r.SourceID, &srcMsg, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.TaskID, &r.TaskRevision, &r.MandateID, &r.AssignmentID, &r.WorkerMemberID, &r.BeforeRevision, &r.BeforeConstraint, &r.AfterRevision, &r.AfterConstraint, &r.Content, &r.Status, &cTurn, &cAtt, &cAt, &rTurn, &rAtt, &rMem, &r.ReturnReason, &r.ReturnQuestion, &rNotice, &r.ReturnDisposition, &r.ReturnPolicyRevision, &r.ReturnPolicySourceID, &rAt, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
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

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, author_turn_id, author_attempt_id, member_id, question, allow_thread_messages, artifact_versions_json, max_delegations, ordinal, delivery_id, created_at FROM task_work_delegations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskWorkDelegationRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.TaskID, &r.TaskRevision, &r.AssignmentID, &r.MandateID, &r.AuthorityGeneration, &r.OwnerMemberID, &r.AuthorTurnID, &r.AuthorAttemptID, &r.MemberID, &r.Question, &r.AllowThreadMessages, &r.ArtifactVersionsJSON, &r.MaxDelegations, &r.Ordinal, &r.DeliveryID, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.TaskWorkDelegations = append(snap.TaskWorkDelegations, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, delegation_id, project_id, channel_id, thread_id, task_id, worker_member_id, source_turn_id, kind, summary, ordinal, delivery_id, created_at FROM task_work_reports ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskWorkReportRow
		var delID sql.NullString
		if err := rows.Scan(&r.ID, &r.DelegationID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.TaskID, &r.WorkerMemberID, &r.SourceTurnID, &r.Kind, &r.Summary, &r.Ordinal, &delID, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.DeliveryID = ptrStr(delID)
		snap.TaskWorkReports = append(snap.TaskWorkReports, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, author_turn_id, author_attempt_id, coordinator_member_id, summary, notice_message_id, created_at FROM task_work_handbacks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskWorkHandbackRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.TaskID, &r.TaskRevision, &r.AssignmentID, &r.MandateID, &r.AuthorityGeneration, &r.OwnerMemberID, &r.AuthorTurnID, &r.AuthorAttemptID, &r.CoordinatorMemberID, &r.Summary, &r.NoticeMessageID, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.TaskWorkHandbacks = append(snap.TaskWorkHandbacks, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, input_id, project_id, channel_id, source_task_id, task_id, task_revision, kind, ref_id, notice_message_id, pin_review_id, affected_submission_id, created_at FROM task_constraint_impacts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskConstraintImpactRow
		var nMsg, pRev, aSub sql.NullString
		if err := rows.Scan(&r.ID, &r.InputID, &r.ProjectID, &r.ChannelID, &r.SourceTaskID, &r.TaskID, &r.TaskRevision, &r.Kind, &r.RefID, &nMsg, &pRev, &aSub, &r.CreatedAt); err != nil {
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

	rows, err = db.Query(`SELECT id, project_id, channel_id, task_id, task_revision, attempt_id, summary, submitted_by, notice_message_id, created_at FROM submissions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r SubmissionRow
		var nMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision, &r.AttemptID, &r.Summary, &r.SubmittedBy, &nMsg, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.NoticeMessageID = ptrStr(nMsg)
		snap.Submissions = append(snap.Submissions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, task_id, submission_id, verifier_id, kind, outcome, evidence_json, created_at FROM verifications ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r VerificationRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.SubmissionID, &r.VerifierID, &r.Kind, &r.Outcome, &r.EvidenceJSON, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Verifications = append(snap.Verifications, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, task_id, task_revision, submission_id, outcome, reviewed_by, reason, notice_message_id, created_at FROM reviews ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ReviewRow
		var nMsg sql.NullString
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision, &r.SubmissionID, &r.Outcome, &r.ReviewedBy, &r.Reason, &nMsg, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.NoticeMessageID = ptrStr(nMsg)
		snap.Reviews = append(snap.Reviews, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, project_id, channel_id, name, current_version_id, created_at FROM artifacts ORDER BY id`)
	if err != nil {
		return nil, err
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

	rows, err = db.Query(`SELECT id, artifact_id, project_id, channel_id, source_task_id, source_operation_id, publication_idempotency_key, author_id, blob_hash, size, expected_version_id, observed_version_id, applied, created_at FROM artifact_versions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ArtifactVersionRow
		var st, sop, ev, ov sql.NullString
		if err := rows.Scan(&r.ID, &r.ArtifactID, &r.ProjectID, &r.ChannelID, &st, &sop, &r.PublicationIdempotencyKey, &r.AuthorID, &r.BlobHash, &r.Size, &ev, &ov, &r.Applied, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.SourceTaskID = ptrStr(st)
		r.SourceOperationID = ptrStr(sop)
		r.ExpectedVersionID = ptrStr(ev)
		r.ObservedVersionID = ptrStr(ov)
		snap.ArtifactVersions = append(snap.ArtifactVersions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT submission_id, artifact_id, version_id, project_id, channel_id FROM submission_artifacts ORDER BY submission_id, artifact_id, version_id`)
	if err != nil {
		return nil, err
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

	rows, err = db.Query(`SELECT id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, kind, relay, recipient_id, source_message_id, version, question_json, version_history_json, author_member_id, author_turn_id, expires_at, status, answer_id, answer_actor_id, answer_text, answer_option_index, answer_reply_message_id, created_at, answered_at, withdrawn_at FROM decisions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r DecisionRow
		var tid, aid, mid, omid, authTurn, expAt, ansid, ansact, anstxt, ansrep, ansat, withat sql.NullString
		var trev, ag, ansopt sql.NullInt64
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &tid, &trev, &aid, &mid, &ag, &omid, &r.Kind, &r.Relay, &r.RecipientID, &r.SourceMessageID, &r.Version, &r.QuestionJSON, &r.VersionHistoryJSON, &r.AuthorMemberID, &authTurn, &expAt, &r.Status, &ansid, &ansact, &anstxt, &ansopt, &ansrep, &r.CreatedAt, &ansat, &withat); err != nil {
			rows.Close()
			return nil, err
		}
		r.TaskID = ptrStr(tid)
		r.TaskRevision = ptrInt(trev)
		r.AssignmentID = ptrStr(aid)
		r.MandateID = ptrStr(mid)
		r.AuthorityGeneration = ptrInt(ag)
		r.OwnerMemberID = ptrStr(omid)
		r.AuthorTurnID = ptrStr(authTurn)
		r.ExpiresAt = ptrStr(expAt)
		r.AnswerID = ptrStr(ansid)
		r.AnswerActorID = ptrStr(ansact)
		r.AnswerText = ptrStr(anstxt)
		r.AnswerOptionIndex = ptrInt(ansopt)
		r.AnswerReplyMessageID = ptrStr(ansrep)
		r.AnsweredAt = ptrStr(ansat)
		r.WithdrawnAt = ptrStr(withat)
		snap.Decisions = append(snap.Decisions, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT resource_key, project_id, channel_id, turn_id, attempt_id, holder_member_id, acquired_at FROM resource_claims ORDER BY resource_key`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ResourceClaimRow
		var aid sql.NullString
		if err := rows.Scan(&r.ResourceKey, &r.ProjectID, &r.ChannelID, &r.TurnID, &aid, &r.HolderMemberID, &r.AcquiredAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.AttemptID = ptrStr(aid)
		snap.ResourceClaims = append(snap.ResourceClaims, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT sequence, id, project_id, channel_id, task_id, task_revision, assignment_id, attempt_id, turn_id, member_id, resource_key, idempotency_key, relative_path, kind, expected_hash, after_hash, after_size, preimage_exists, preimage_hash, preimage_size, outcome, observed_hash, observed_size, error_code, created_at, finished_at FROM workspace_operations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r WorkspaceOpRow
		var fin sql.NullString
		if err := rows.Scan(&r.Sequence, &r.ID, &r.ProjectID, &r.ChannelID, &r.TaskID, &r.TaskRevision, &r.AssignmentID, &r.AttemptID, &r.TurnID, &r.MemberID, &r.ResourceKey, &r.IdempotencyKey, &r.RelativePath, &r.Kind, &r.ExpectedHash, &r.AfterHash, &r.AfterSize, &r.PreimageExists, &r.PreimageHash, &r.PreimageSize, &r.Outcome, &r.ObservedHash, &r.ObservedSize, &r.ErrorCode, &r.CreatedAt, &fin); err != nil {
			rows.Close()
			return nil, err
		}
		r.FinishedAt = ptrStr(fin)
		snap.WorkspaceOperations = append(snap.WorkspaceOperations, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, workspace_id, project_id, channel_id, thread_id, problem, decision, component, applicable_version, conditions, original_message_id, confirmation_message_id, review_id, submission_id, task_id, artifact_id, version_id, confirmed_at, selected_at, retirement_id, retired_at, retirement_message_id, replacement_version, retirement_review_id, retirement_submission_id, retirement_task_id, retirement_artifact_id, retirement_version_id, retirement_witness_json FROM project_experiences ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ProjectExperienceRow
		var cm, rv, sb, tk, ar, vr, rid, rat, rmsg, rrev, rsub, rtsk, rart, rver, rwit sql.NullString
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.ProjectID, &r.ChannelID, &r.ThreadID, &r.Problem, &r.Decision, &r.Component, &r.ApplicableVersion, &r.Conditions, &r.OriginalMessageID, &cm, &rv, &sb, &tk, &ar, &vr, &r.ConfirmedAt, &r.SelectedAt, &rid, &rat, &rmsg, &r.ReplacementVersion, &rrev, &rsub, &rtsk, &rart, &rver, &rwit); err != nil {
			rows.Close()
			return nil, err
		}
		r.ConfirmationMessageID = ptrStr(cm)
		r.ReviewID = ptrStr(rv)
		r.SubmissionID = ptrStr(sb)
		r.TaskID = ptrStr(tk)
		r.ArtifactID = ptrStr(ar)
		r.VersionID = ptrStr(vr)
		r.RetirementID = ptrStr(rid)
		r.RetiredAt = ptrStr(rat)
		r.RetirementMessageID = ptrStr(rmsg)
		r.RetirementReviewID = ptrStr(rrev)
		r.RetirementSubmissionID = ptrStr(rsub)
		r.RetirementTaskID = ptrStr(rtsk)
		r.RetirementArtifactID = ptrStr(rart)
		r.RetirementVersionID = ptrStr(rver)
		r.RetirementWitnessJSON = ptrStr(rwit)
		snap.ProjectExperiences = append(snap.ProjectExperiences, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = db.Query(`SELECT operation, actor_id, scope_id, idempotency_key, payload_sha256, record_id, created_at FROM idempotency_keys ORDER BY operation, actor_id, scope_id, idempotency_key`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r IdempotencyKeyRow
		if err := rows.Scan(&r.Operation, &r.ActorID, &r.ScopeID, &r.IdempotencyKey, &r.PayloadSHA256, &r.RecordID, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.IdempotencyKeys = append(snap.IdempotencyKeys, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	return snap, nil
}
