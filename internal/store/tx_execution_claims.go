package store

import "agentworkspace/internal/domain"

func (r repository) Claims(turn domain.ID) ([]domain.ResourceClaim, error) {
	return readList(r, func(row scanner) (c domain.ResourceClaim, err error) {
		err = row.Scan(&c.Key, &c.NodeID, &c.TurnID, &c.AttemptID, &c.ProjectID, &c.ChannelID, &c.MemberID, when(&c.CreatedAt))
		return
	}, `SELECT c.resource_key,c.node_id,c.turn_id,COALESCE(c.attempt_id,''),c.project_id,c.channel_id,c.holder_member_id,c.acquired_at
		FROM resource_claims c JOIN turns t ON t.id=c.turn_id WHERE c.turn_id=? ORDER BY c.resource_key`, turn)
}

func (r repository) InsertClaim(c domain.ResourceClaim) error {
	return r.change(`INSERT INTO resource_claims(resource_key,node_id,project_id,channel_id,turn_id,attempt_id,holder_member_id,acquired_at)
		SELECT ?,p.node_id,t.project_id,t.channel_id,t.id,?,?,? FROM turns t JOIN projects p ON p.id=t.project_id
		WHERE t.id=? AND t.project_id=? AND t.channel_id=?
		AND t.member_id=? AND t.state IN `+activeRunStates, domain.PreconditionFailed, c.Key, nullZero(c.AttemptID), c.MemberID,
		stamp(c.CreatedAt), c.TurnID, c.ProjectID, c.ChannelID, c.MemberID)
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
		AND EXISTS(SELECT 1 FROM turns WHERE id=? AND state='starting')`, domain.PreconditionFailed,
		c.Key, previous, c.TurnID, c.AttemptID, c.MemberID, c.ProjectID, c.ChannelID, c.ProjectID, c.TurnID)
}

func scanTurnExecutionRoot(row scanner) (root domain.TurnExecutionRoot, err error) {
	err = row.Scan(&root.TurnID, &root.NodeID, &root.ResourceKey, &root.ProjectID, &root.ChannelID,
		&root.AttemptID, &root.MemberID, &root.SourceRootID, &root.DelegationID, &root.ResolvedRoot, when(&root.CreatedAt), &root.SharedSource)
	return
}

func (r repository) InsertTurnExecutionRoot(root domain.TurnExecutionRoot) error {
	if root.SharedSource {
		return domain.PreconditionFailed
	}
	return r.change(`INSERT INTO turn_execution_roots(turn_id,node_id,resource_key,project_id,channel_id,
		attempt_id,member_id,source_root_id,delegation_id,resolved_root,created_at)
		SELECT t.id,p.node_id,?,t.project_id,t.channel_id,a.id,t.member_id,?,?,?,?
		FROM turns t
		JOIN projects p ON p.id=t.project_id
		LEFT JOIN attempts a ON a.id=? AND a.project_id=t.project_id AND a.channel_id=t.channel_id AND a.turn_id=t.id AND a.task_id=t.task_id
		WHERE (a.id IS NOT NULL OR (t.task_id IS NULL AND ? IS NULL))
		AND t.id=? AND t.project_id=? AND t.channel_id=? AND t.member_id=?
		AND p.node_id=? AND t.state IN `+activeRunStates,
		domain.PreconditionFailed, root.ResourceKey, nullZero(root.SourceRootID), nullZero(root.DelegationID),
		root.ResolvedRoot, stamp(root.CreatedAt), root.AttemptID, nullZero(root.AttemptID), root.TurnID, root.ProjectID, root.ChannelID,
		root.MemberID, root.NodeID)
}

func (r repository) TurnExecutionRoots(turn domain.ID) ([]domain.TurnExecutionRoot, error) {
	return readList(r, scanTurnExecutionRoot, `SELECT turn_id,node_id,resource_key,project_id,channel_id,
		COALESCE(attempt_id,''),member_id,COALESCE(source_root_id,''),COALESCE(delegation_id,''),resolved_root,created_at,0
		FROM turn_execution_roots WHERE turn_id=? ORDER BY created_at,node_id,resource_key`, turn)
}

func (r repository) AllClaimedExecutionRoots() ([]domain.TurnExecutionRoot, error) {
	return readList(r, scanTurnExecutionRoot, `SELECT c.turn_id,c.node_id,c.resource_key,c.project_id,c.channel_id,
		COALESCE(r.attempt_id,c.attempt_id,''),c.holder_member_id,COALESCE(r.source_root_id,''),COALESCE(r.delegation_id,''),
		COALESCE(r.resolved_root,
			(SELECT a.worktree_path FROM attempts a WHERE a.id=c.attempt_id AND a.project_id=c.project_id AND a.worktree_path IS NOT NULL),
			(SELECT p.root_path FROM projects p WHERE p.id=c.project_id AND p.node_id=c.node_id),
			''),
		c.acquired_at,0
		FROM resource_claims c
		JOIN turns t ON t.id=c.turn_id
		LEFT JOIN turn_execution_roots r ON r.turn_id=c.turn_id AND r.node_id=c.node_id AND r.resource_key=c.resource_key
		UNION ALL
		SELECT c.turn_id,c.node_id,p.root_resource_key,c.project_id,c.channel_id,
			'',c.holder_member_id,p.id,'',p.root_path,c.acquired_at,1
		FROM resource_claims c
		JOIN turns t ON t.id=c.turn_id AND t.task_id IS NULL
		JOIN execution_nodes n ON n.id=c.node_id AND n.is_default=1
		JOIN projects p ON p.id=c.project_id AND p.node_id=c.node_id
		JOIN turn_execution_roots r ON r.turn_id=c.turn_id AND r.node_id=c.node_id AND r.resource_key=c.resource_key
		WHERE c.attempt_id IS NULL AND r.attempt_id IS NULL AND r.delegation_id IS NULL AND r.source_root_id=p.id
			AND p.root_resource_key<>'' AND p.root_path<>'' AND p.root_resource_key<>c.resource_key AND p.root_path<>r.resolved_root
		ORDER BY c.acquired_at,c.turn_id,c.node_id,c.resource_key`)
}
