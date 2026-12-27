package store

import "agentworkspace/internal/domain"

const worktreeSyncSchema = `
CREATE TABLE IF NOT EXISTS worktree_syncs (
	seq INTEGER PRIMARY KEY,
	tree_id TEXT NOT NULL UNIQUE CHECK(tree_id<>''),
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	task_revision INTEGER NOT NULL,
	attempt_id TEXT NOT NULL,
	repository_id TEXT NOT NULL CHECK(repository_id<>''),
	original_tree_id TEXT NOT NULL CHECK(original_tree_id<>'' AND original_tree_id<>tree_id),
	previous_tree_id TEXT NOT NULL CHECK(previous_tree_id<>'' AND previous_tree_id<>tree_id),
	previous_revision TEXT NOT NULL CHECK(previous_revision<>''),
	original_key TEXT NOT NULL CHECK(original_key<>''),
	previous_key TEXT NOT NULL CHECK(previous_key<>''),
	source_key TEXT NOT NULL CHECK(source_key<>''),
	repository_key TEXT NOT NULL CHECK(repository_key<>''),
	merge_version TEXT NOT NULL CHECK(merge_version<>''),
	target_commit TEXT NOT NULL CHECK(target_commit<>''),
	result_tree TEXT NOT NULL CHECK(result_tree<>''),
	path TEXT NOT NULL UNIQUE CHECK(path<>''),
	root_key TEXT NOT NULL DEFAULT '',
	revision TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','current','superseded')),
	worktree_state TEXT NOT NULL DEFAULT 'active' CHECK(worktree_state IN ('active','released')),
	CHECK((status='pending')=(revision='') AND (status='pending' OR root_key<>'')),
	FOREIGN KEY(attempt_id,task_id,project_id,channel_id,task_revision)
		REFERENCES attempts(id,task_id,project_id,channel_id,task_revision) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS idx_worktree_sync_attempt ON worktree_syncs(attempt_id,seq);
CREATE UNIQUE INDEX IF NOT EXISTS idx_worktree_sync_previous ON worktree_syncs(previous_tree_id) WHERE status<>'pending';
CREATE UNIQUE INDEX IF NOT EXISTS idx_worktree_sync_pending ON worktree_syncs(attempt_id,repository_id)
	WHERE status='pending' AND worktree_state='active';
CREATE UNIQUE INDEX IF NOT EXISTS idx_worktree_sync_current ON worktree_syncs(attempt_id,repository_id)
	WHERE status='current';
`

const worktreeSyncColumn = `(SELECT NULLIF(json_group_array(json_object(
	'attempt_id',w.attempt_id,'repository_id',w.repository_id,'previous_tree_id',w.previous_tree_id,'tree_id',w.tree_id,
	'target_commit',w.target_commit,'revision',w.revision,'status',w.status,
	'worktree',json_object('path',w.path,'base_commit',w.target_commit,'state',w.worktree_state)) ORDER BY w.seq),'[]')
	FROM worktree_syncs w WHERE w.attempt_id=a.id)`

func (r repository) WorktreeSync(project, tree domain.ID) (domain.WorktreeSyncRecord, error) {
	return readOne(r, func(row scanner) (x domain.WorktreeSyncRecord, err error) {
		err = row.Scan(&x.ProjectID, &x.ChannelID, &x.TaskID, &x.TaskRevision, &x.AttemptID, &x.RepositoryID, &x.OriginalTreeID,
			&x.PreviousTreeID, &x.PreviousRevision, &x.OriginalKey, &x.PreviousKey, &x.SourceKey, &x.Merge.Repository,
			&x.Merge.Version, &x.TargetCommit, &x.Merge.Tree, &x.Worktree.Path, &x.RootKey, &x.Revision, &x.Status, &x.Worktree.State)
		x.TreeID, x.Worktree.BaseCommit, x.Merge.Parent = tree, x.TargetCommit, x.TargetCommit
		return
	}, `SELECT project_id,channel_id,task_id,task_revision,attempt_id,repository_id,original_tree_id,
		previous_tree_id,previous_revision,original_key,previous_key,source_key,repository_key,
		merge_version,target_commit,result_tree,path,root_key,revision,status,worktree_state
		FROM worktree_syncs WHERE tree_id=? AND project_id=?`, tree, project)
}

func (r repository) InsertWorktreeSync(x domain.WorktreeSyncRecord) error {
	if x.PreviousTreeID == x.OriginalTreeID && x.OriginalKey != x.PreviousKey ||
		x.Merge.Parent != x.TargetCommit || x.Worktree.BaseCommit != x.TargetCommit {
		return domain.Conflict
	}
	return r.change(`INSERT INTO worktree_syncs(tree_id,project_id,channel_id,task_id,task_revision,attempt_id,repository_id,
		original_tree_id,previous_tree_id,previous_revision,original_key,previous_key,source_key,
		repository_key,merge_version,target_commit,result_tree,path)
		SELECT ?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18
		WHERE NOT EXISTS(SELECT 1 FROM attempts WHERE id=?1) AND NOT EXISTS(SELECT 1 FROM repository_worktrees WHERE tree_id=?1)
		AND (EXISTS(SELECT 1 FROM repository_worktrees w WHERE w.tree_id=?8 AND w.owner_attempt_id=?6
				AND w.repository_id=?7 AND (?8<>?9 OR w.state='active'))
			OR (?8=?6 AND ?7=?2 AND NOT EXISTS(SELECT 1 FROM task_repositories WHERE task_id=?4)
				AND EXISTS(SELECT 1 FROM attempts WHERE id=?6 AND worktree_state IS NOT NULL AND (?8<>?9 OR worktree_state='active'))))
		AND ((?8=?9 AND NOT EXISTS(SELECT 1 FROM worktree_syncs WHERE attempt_id=?6 AND repository_id=?7 AND status='current'))
			OR EXISTS(SELECT 1 FROM worktree_syncs WHERE tree_id=?9 AND attempt_id=?6 AND repository_id=?7
				AND original_tree_id=?8 AND revision=?10 AND original_key=?11 AND root_key=?12 AND source_key=?13
				AND repository_key=?14 AND status='current' AND worktree_state='active'))
		ON CONFLICT DO NOTHING`, domain.Conflict, x.TreeID, x.ProjectID, x.ChannelID, x.TaskID, x.TaskRevision, x.AttemptID, x.RepositoryID,
		x.OriginalTreeID, x.PreviousTreeID, x.PreviousRevision, x.OriginalKey, x.PreviousKey, x.SourceKey, x.Merge.Repository,
		x.Merge.Version, x.TargetCommit, x.Merge.Tree, x.Worktree.Path)
}

func (r repository) BindWorktreeSync(project, tree domain.ID, key string) error {
	return r.change(`UPDATE worktree_syncs SET root_key=?1 WHERE project_id=?2 AND tree_id=?3
		AND status='pending' AND worktree_state='active' AND root_key='' AND ?1<>''`, domain.Conflict, key, project, tree)
}

func (r repository) ActivateWorktreeSync(x domain.WorktreeSyncRecord, revision string) error {
	if x.RootKey == "" || revision == "" || x.Status != domain.WorktreeSyncPending || x.Worktree.State != domain.WorktreeActive {
		return domain.Conflict
	}
	current, err := r.WorktreeSync(x.ProjectID, x.TreeID)
	if err != nil {
		return err
	}
	if current != x {
		return domain.Conflict
	}
	if x.PreviousTreeID != x.OriginalTreeID {
		if err := r.change(`UPDATE worktree_syncs SET status='superseded' WHERE tree_id=? AND attempt_id=? AND repository_id=?
			AND revision=? AND root_key=? AND status='current' AND worktree_state='active'`, domain.Conflict,
			x.PreviousTreeID, x.AttemptID, x.RepositoryID, x.PreviousRevision, x.PreviousKey); err != nil {
			return err
		}
	}
	return r.change(`UPDATE worktree_syncs SET status='current',revision=? WHERE tree_id=? AND status='pending' AND worktree_state='active'`,
		domain.Conflict, revision, x.TreeID)
}

func (r repository) ReleaseWorktreeSync(project, tree domain.ID) error {
	return r.change(`UPDATE worktree_syncs SET worktree_state='released' WHERE project_id=? AND tree_id=? AND worktree_state='active'`,
		domain.Conflict, project, tree)
}
