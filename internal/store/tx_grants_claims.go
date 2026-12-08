package store

import (
	"database/sql"
	"encoding/json"
	"time"

	"agentworkspace/internal/domain"
)

const grantSelect = `SELECT id,project_id,channel_id,member_id,root,scope,resolved_root,resource_key,node_id,status,created_at,revoked_at
	FROM workspace_grants WHERE project_id=? AND channel_id=?`

func scanGrant(s scanner) (g domain.WorkspaceGrant, err error) {
	err = s.Scan(&g.ID, &g.ProjectID, &g.ChannelID, &g.MemberID, &g.Root, &g.Scope, &g.ResolvedRoot, &g.ResourceKey, &g.NodeID, &g.Status,
		when(&g.CreatedAt), maybeWhen(&g.RevokedAt))
	return
}

func (r repository) Grants(s domain.Scope, q domain.PageQuery) (domain.Page[domain.WorkspaceGrant], error) {
	return readPage(r, scanGrant, q, func(g domain.WorkspaceGrant) []string { return []string{string(g.ID)} },
		grantSelect, "id", s.ProjectID, s.ChannelID)
}

func (r repository) Grant(s domain.Scope, id domain.ID) (domain.WorkspaceGrant, error) {
	return readOne(r, scanGrant, grantSelect+` AND id=?`, s.ProjectID, s.ChannelID, id)
}

func (r repository) InsertGrant(g domain.WorkspaceGrant) error {
	return r.exec(`INSERT INTO workspace_grants(id,project_id,channel_id,member_id,root,scope,resolved_root,resource_key,node_id,
		status,created_at,revoked_at,revoked_by) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,CASE WHEN ?='revoked' THEN 'user' END)`,
		g.ID, g.ProjectID, g.ChannelID, g.MemberID, g.Root, g.Scope, g.ResolvedRoot, g.ResourceKey, g.NodeID, g.Status,
		stamp(g.CreatedAt), optionalTime(g.RevokedAt), g.Status)
}

func (r repository) RevokeGrant(s domain.Scope, id domain.ID, at time.Time) error {
	return r.change(`UPDATE workspace_grants SET status='revoked',revoked_by='user',revoked_at=?
		WHERE id=? AND project_id=? AND channel_id=? AND status='active'`, domain.PreconditionFailed, stamp(at), id, s.ProjectID, s.ChannelID)
}

const artifactGrantSelect = `SELECT g.id,g.project_id,g.channel_id,g.thread_id,g.recipient_member_id,g.source_project_id,
	g.source_channel_id,g.artifact_id,g.version_id,g.status,g.created_at,g.revoked_at FROM artifact_read_grants g
	WHERE g.project_id=? AND g.channel_id=?`

const artifactGrantRecipient = ` AND g.delivery_id IS NULL AND g.message_id IS NULL
	AND EXISTS(SELECT 1 FROM channel_members m WHERE m.id=g.recipient_member_id AND m.project_id=g.project_id
		AND m.channel_id=g.channel_id AND m.status='active' AND (m.thread_id IS NULL OR m.thread_id=g.thread_id))`

const activeArtifactGrant = ` AND g.status='active'` + artifactGrantRecipient

func scanArtifactGrant(row scanner) (g domain.ArtifactReadGrant, err error) {
	err = row.Scan(&g.ID, &g.ProjectID, &g.ChannelID, &g.ThreadID, &g.RecipientMemberID, &g.SourceProjectID,
		&g.SourceChannelID, &g.ArtifactID, &g.VersionID, &g.Status, when(&g.CreatedAt), maybeWhen(&g.RevokedAt))
	return
}

func (r repository) ArtifactGrants(s domain.Scope, q domain.PageQuery) (domain.Page[domain.ArtifactReadGrant], error) {
	query, args := scopedRead(artifactGrantSelect, s, "g.thread_id", s.ProjectID, s.ChannelID)
	return readPage(r, scanArtifactGrant, q, func(g domain.ArtifactReadGrant) []string { return timeKey(g.CreatedAt, g.ID) },
		query, "g.created_at, g.id", args...)
}

func (r repository) ArtifactGrantRecord(s domain.Scope, id domain.ID) (domain.ArtifactReadGrant, error) {
	query, args := scopedRead(artifactGrantSelect+` AND g.id=?`, s, "g.thread_id", s.ProjectID, s.ChannelID, id)
	return readOne(r, scanArtifactGrant, query, args...)
}

func (r repository) ArtifactGrant(s domain.Scope, id domain.ID, ref domain.ArtifactRef) (domain.ArtifactReadGrant, error) {
	return readOne(r, scanArtifactGrant, artifactGrantSelect+
		` AND g.thread_id=? AND g.id=? AND g.artifact_id=? AND g.version_id=?`+activeArtifactGrant,
		s.ProjectID, s.ChannelID, s.ThreadID, id, ref.ArtifactID, ref.VersionID)
}

func (r repository) ArtifactGrantState(s domain.Scope, member domain.ID) (string, error) {
	return readOne(r, func(row scanner) (state string, err error) {
		err = row.Scan(&state)
		return
	}, `SELECT json_array(json_group_array(g.id ORDER BY g.id) FILTER (WHERE g.status='active'),
		COUNT(*) FILTER (WHERE g.status='revoked')) FROM artifact_read_grants g
		WHERE g.project_id=? AND g.channel_id=? AND g.thread_id=? AND g.recipient_member_id=?`+artifactGrantRecipient,
		s.ProjectID, s.ChannelID, s.ThreadID, member)
}

const artifactReadReferenceMatches = ` FROM artifact_read_grants g
	JOIN json_each(?1) ref ON g.artifact_id=ref.value->>'artifact_id' AND g.version_id=ref.value->>'version_id'
	WHERE g.project_id=?2 AND g.channel_id=?3 AND g.thread_id=?4 AND g.recipient_member_id=?5` + activeArtifactGrant

const submissionArtifactGrantMatches = artifactReadReferenceMatches + ` AND g.source_project_id=g.project_id AND g.source_channel_id=g.channel_id`

const groupArtifactReadReferences = ` GROUP BY g.artifact_id,g.version_id ORDER BY g.artifact_id,g.version_id`

func scanArtifactReadReference(row scanner) (ref domain.ArtifactReadReference, err error) {
	err = row.Scan(&ref.ArtifactID, &ref.VersionID, &ref.ReadGrantID)
	return
}

func (r repository) ArtifactReadReferences(s domain.Scope, member domain.ID, refs []domain.ArtifactRef) ([]domain.ArtifactReadReference, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	return readList(r, scanArtifactReadReference, `SELECT g.artifact_id,g.version_id,MIN(g.id)`+artifactReadReferenceMatches+groupArtifactReadReferences,
		jsonArray(refs), s.ProjectID, s.ChannelID, s.ThreadID, member)
}

func (r repository) ActiveSubmissionArtifactGrants(s domain.Scope, member domain.ID, refs []domain.ArtifactRef) ([]domain.ArtifactReadReference, error) {
	return readList(r, scanArtifactReadReference, `SELECT g.artifact_id,g.version_id,g.id`+submissionArtifactGrantMatches+
		` ORDER BY g.artifact_id,g.version_id,g.id`, jsonArray(refs), s.ProjectID, s.ChannelID, s.ThreadID, member)
}

func (r repository) SealedSubmissionArtifactGrants(s domain.Scope, member, submission domain.ID, refs []domain.ArtifactRef) ([]domain.ArtifactReadReference, error) {
	return readList(r, scanArtifactReadReference, `SELECT g.artifact_id,g.version_id,MIN(g.id)`+submissionArtifactGrantMatches+`
		AND g.id IN (SELECT original.value FROM audit_events a JOIN json_each(a.payload_json,'$.grant_ids') original
			WHERE a.id=?6 AND a.entity_type='submission' AND a.entity_id=a.id AND a.event_type=?7
			AND a.project_id=?2 AND a.channel_id=?3 AND a.actor_id=?5 AND a.payload_json->>'thread_id'=?4)`+groupArtifactReadReferences,
		jsonArray(refs), s.ProjectID, s.ChannelID, s.ThreadID, member, submission, domain.SubmissionArtifactGrantsEvent)
}

func (r repository) InsertArtifactGrant(g domain.ArtifactReadGrant) error {
	source, err := g.SourceChannel.Resolve(domain.Scope{ProjectID: g.ProjectID, ChannelID: g.ChannelID})
	if err != nil {
		return err
	}
	return r.exec(`INSERT INTO artifact_read_grants(id,project_id,channel_id,thread_id,recipient_member_id,source_project_id,
		source_channel_id,artifact_id,version_id,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		g.ID, g.ProjectID, g.ChannelID, g.ThreadID, g.RecipientMemberID, source.SourceProjectID, source.SourceChannelID,
		g.ArtifactID, g.VersionID, stamp(g.CreatedAt))
}

func (r repository) RevokeArtifactGrant(s domain.Scope, id domain.ID, at time.Time) error {
	query, args := scopedRead(`UPDATE artifact_read_grants SET status='revoked',revoked_at=?
		WHERE project_id=? AND channel_id=? AND id=? AND status='active'`, s, "thread_id", stamp(at), s.ProjectID, s.ChannelID, id)
	return r.change(query, domain.PreconditionFailed, args...)
}

func (r repository) Claims(turn domain.ID) ([]domain.ResourceClaim, error) {
	return readList(r, func(row scanner) (c domain.ResourceClaim, err error) {
		err = row.Scan(&c.Key, &c.NodeID, &c.TurnID, &c.AttemptID, &c.ProjectID, &c.ChannelID, &c.ThreadID, &c.MemberID, when(&c.CreatedAt))
		return
	}, `SELECT c.resource_key,c.node_id,c.turn_id,COALESCE(c.attempt_id,''),c.project_id,c.channel_id,t.thread_id,c.holder_member_id,c.acquired_at
		FROM resource_claims c JOIN turns t ON t.id=c.turn_id WHERE c.turn_id=? ORDER BY c.resource_key`, turn)
}

func (r repository) InsertClaim(c domain.ResourceClaim) error {
	return r.change(`INSERT INTO resource_claims(resource_key,node_id,project_id,channel_id,turn_id,attempt_id,holder_member_id,acquired_at)
		SELECT ?,p.node_id,t.project_id,t.channel_id,t.id,?,?,? FROM turns t JOIN projects p ON p.id=t.project_id
		WHERE t.id=? AND t.project_id=? AND t.channel_id=? AND t.thread_id=?
		AND t.member_id=? AND t.state IN `+activeRunStates, domain.PreconditionFailed, c.Key, nullZero(c.AttemptID), c.MemberID,
		stamp(c.CreatedAt), c.TurnID, c.ProjectID, c.ChannelID, c.ThreadID, c.MemberID)
}

func (r repository) ReleaseClaims(turn domain.ID) error {
	return r.exec(`DELETE FROM resource_claims WHERE turn_id=? AND EXISTS(
		SELECT 1 FROM turns WHERE id=? AND (state IN ('not_started','failed_reconciled','aborted_after_crash')
		OR (state NOT IN `+activeRunStates+` AND receipt_json<>'')))`, turn, turn)
}

func (r repository) MoveStartingClaim(c domain.ResourceClaim, previous string) error {
	return r.change(`UPDATE resource_claims SET resource_key=?
		WHERE resource_key=? AND turn_id=? AND attempt_id=? AND holder_member_id=? AND project_id=? AND channel_id=?
		AND node_id=(SELECT node_id FROM projects WHERE id=?)
		AND EXISTS(SELECT 1 FROM turns WHERE id=? AND thread_id=? AND state='starting')`, domain.PreconditionFailed,
		c.Key, previous, c.TurnID, c.AttemptID, c.MemberID, c.ProjectID, c.ChannelID, c.ProjectID, c.TurnID, c.ThreadID)
}

func scanTurnExecutionRoot(row scanner) (root domain.TurnExecutionRoot, err error) {
	err = row.Scan(&root.TurnID, &root.NodeID, &root.ResourceKey, &root.ProjectID, &root.ChannelID, &root.ThreadID,
		&root.AttemptID, &root.MemberID, &root.SourceGrantID, &root.DelegationID, &root.ResolvedRoot, when(&root.CreatedAt))
	return
}

func (r repository) InsertTurnExecutionRoot(root domain.TurnExecutionRoot) error {
	return r.change(`INSERT INTO turn_execution_roots(turn_id,node_id,resource_key,project_id,channel_id,thread_id,
		attempt_id,member_id,source_grant_id,delegation_id,resolved_root,created_at)
		SELECT t.id,p.node_id,?,t.project_id,t.channel_id,t.thread_id,a.id,t.member_id,?,?,?,?
		FROM turns t
		JOIN projects p ON p.id=t.project_id
		JOIN attempts a ON a.id=? AND a.project_id=t.project_id AND a.channel_id=t.channel_id AND a.turn_id=t.id
		WHERE t.id=? AND t.project_id=? AND t.channel_id=? AND t.thread_id=? AND t.member_id=?
		AND p.node_id=? AND t.state IN `+activeRunStates,
		domain.PreconditionFailed, root.ResourceKey, nullZero(root.SourceGrantID), nullZero(root.DelegationID),
		root.ResolvedRoot, stamp(root.CreatedAt), root.AttemptID, root.TurnID, root.ProjectID, root.ChannelID, root.ThreadID,
		root.MemberID, root.NodeID)
}

func (r repository) TurnExecutionRoots(turn domain.ID) ([]domain.TurnExecutionRoot, error) {
	return readList(r, scanTurnExecutionRoot, `SELECT turn_id,node_id,resource_key,project_id,channel_id,thread_id,
		attempt_id,member_id,COALESCE(source_grant_id,''),COALESCE(delegation_id,''),resolved_root,created_at
		FROM turn_execution_roots WHERE turn_id=? ORDER BY created_at,node_id,resource_key`, turn)
}

func (r repository) AllClaimedExecutionRoots() ([]domain.TurnExecutionRoot, error) {
	return readList(r, scanTurnExecutionRoot, `SELECT c.turn_id,c.node_id,c.resource_key,c.project_id,c.channel_id,t.thread_id,
		COALESCE(r.attempt_id,c.attempt_id,''),c.holder_member_id,COALESCE(r.source_grant_id,''),COALESCE(r.delegation_id,''),
		COALESCE(r.resolved_root,
			(SELECT a.worktree_path FROM attempts a WHERE a.id=c.attempt_id AND a.project_id=c.project_id AND a.worktree_path IS NOT NULL),
			(SELECT g.resolved_root FROM workspace_grants g WHERE g.project_id=c.project_id AND g.channel_id=c.channel_id
				AND g.member_id=c.holder_member_id AND g.node_id=c.node_id AND g.resource_key=c.resource_key AND g.status='active' LIMIT 1),
			(SELECT g.resolved_root FROM workspace_grants g WHERE g.project_id=c.project_id AND g.channel_id=c.channel_id
				AND g.member_id=c.holder_member_id AND g.node_id=c.node_id AND g.resource_key=c.resource_key
				ORDER BY g.created_at DESC, g.id DESC LIMIT 1),
			''),
		c.acquired_at
		FROM resource_claims c
		JOIN turns t ON t.id=c.turn_id
		LEFT JOIN turn_execution_roots r ON r.turn_id=c.turn_id AND r.node_id=c.node_id AND r.resource_key=c.resource_key
		ORDER BY c.acquired_at,c.turn_id,c.node_id,c.resource_key`)
}

const operationColumns = `id,sequence,project_id,channel_id,task_id,task_revision,assignment_id,attempt_id,turn_id,
	member_id,resource_key,idempotency_key,relative_path,kind,expected_hash,after_hash,after_size,preimage_exists,
	preimage_hash,preimage_size,outcome,observed_hash,observed_size,error_code,created_at,finished_at,file_move_plan`

const operationSelect = `SELECT ` + operationColumns + ` FROM workspace_operations`

func scanOperation(s scanner) (o domain.WorkspaceOperation, err error) {
	var plan sql.NullString
	err = s.Scan(&o.ID, &o.Sequence, &o.ProjectID, &o.ChannelID, &o.TaskID, &o.TaskRevision, &o.AssignmentID, &o.AttemptID, &o.TurnID,
		&o.MemberID, &o.ResourceKey, &o.IdempotencyKey, &o.Path, &o.Kind, &o.ExpectedHash, &o.AfterHash, &o.AfterSize, &o.PreimageExists,
		&o.PreimageHash, &o.PreimageSize, &o.Outcome, &o.ObservedHash, &o.ObservedSize, &o.ErrorCode, when(&o.CreatedAt), maybeWhen(&o.FinishedAt), &plan)
	if plan.Valid {
		o.FileMovePlan = json.RawMessage(plan.String)
	}
	return
}

func (r repository) Operations(turn domain.ID) ([]domain.WorkspaceOperation, error) {
	ops, err := readList(r, scanOperation, operationSelect+` WHERE turn_id=? ORDER BY sequence`, turn)
	if err != nil || len(ops) == 0 {
		return ops, err
	}
	effects, err := readList(r, scanWorkspaceEffect, selectWorkspaceEffects+` WHERE o.turn_id=? ORDER BY o.sequence,e.ordinal`, turn)
	if err != nil {
		return nil, err
	}
	byID := make(map[domain.ID][]domain.WorkspaceOperationEffect, len(ops))
	for _, effect := range effects {
		byID[effect.op] = append(byID[effect.op], effect.WorkspaceOperationEffect)
	}
	for i := range ops {
		ops[i].Effects = byID[ops[i].ID]
		if len(ops[i].Effects) == 0 {
			return nil, domain.PreconditionFailed
		}
	}
	return ops, nil
}

func (r repository) SaveOperation(o domain.WorkspaceOperation) (domain.WorkspaceOperation, error) {
	saved, err := readOne(r, scanOperation, `INSERT INTO workspace_operations(sequence,id,project_id,channel_id,task_id,task_revision,assignment_id,
		attempt_id,turn_id,member_id,resource_key,idempotency_key,relative_path,kind,expected_hash,after_hash,after_size,
		preimage_exists,preimage_hash,preimage_size,outcome,observed_hash,observed_size,error_code,created_at,finished_at,file_move_plan)
		VALUES((SELECT value+1 FROM sequence_high_water WHERE name='workspace_operations'),?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET outcome=excluded.outcome,observed_hash=excluded.observed_hash,observed_size=excluded.observed_size,
		error_code=excluded.error_code,finished_at=excluded.finished_at WHERE project_id=excluded.project_id
		AND channel_id=excluded.channel_id AND attempt_id=excluded.attempt_id AND turn_id=excluded.turn_id AND file_move_plan IS excluded.file_move_plan
		AND outcome IN ('pending','unknown','applied_sync_error') RETURNING `+operationColumns,
		o.ID, o.ProjectID, o.ChannelID, o.TaskID, o.TaskRevision, o.AssignmentID, o.AttemptID, o.TurnID, o.MemberID, o.ResourceKey,
		o.IdempotencyKey, o.Path, o.Kind, o.ExpectedHash, o.AfterHash, o.AfterSize, o.PreimageExists, o.PreimageHash, o.PreimageSize,
		o.Outcome, o.ObservedHash, o.ObservedSize, o.ErrorCode, stamp(o.CreatedAt), optionalTime(o.FinishedAt), nullZero(string(o.FileMovePlan)))
	if err != nil {
		return saved, err
	}
	saved.Effects, err = r.saveWorkspaceEffects(saved, o.Effects)
	return saved, err
}
