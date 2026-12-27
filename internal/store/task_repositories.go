package store

import "agentworkspace/internal/domain"

const taskRepositorySchema = `
CREATE TABLE IF NOT EXISTS task_repositories (
	task_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	repository_id TEXT NOT NULL CHECK(repository_id <> ''),
	position INTEGER NOT NULL CHECK(position >= 0),
	node_id TEXT NOT NULL,
	name TEXT NOT NULL,
	root_path TEXT NOT NULL CHECK(root_path <> ''),
	resource_key TEXT NOT NULL CHECK(resource_key <> ''),
	git_common_path TEXT NOT NULL CHECK(git_common_path <> ''),
	git_common_key TEXT NOT NULL CHECK(git_common_key <> ''),
	PRIMARY KEY(task_id, repository_id),
	UNIQUE(task_id, position),
	UNIQUE(task_id, resource_key),
	UNIQUE(task_id, git_common_key),
	FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE CASCADE,
	FOREIGN KEY(project_id, node_id) REFERENCES projects(id, node_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_task_repositories_binding ON task_repositories(project_id, repository_id);
CREATE TRIGGER IF NOT EXISTS task_repositories_immutable BEFORE UPDATE ON task_repositories
BEGIN SELECT RAISE(ABORT, 'task repositories are immutable'); END;
CREATE TRIGGER IF NOT EXISTS task_repositories_retained BEFORE DELETE ON task_repositories
WHEN EXISTS(SELECT 1 FROM tasks WHERE id=OLD.task_id)
BEGIN SELECT RAISE(ABORT, 'task repositories are retained'); END;
CREATE TABLE IF NOT EXISTS repository_worktrees (
	tree_id TEXT PRIMARY KEY CHECK(tree_id <> ''),
	owner_attempt_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	task_revision INTEGER NOT NULL,
	repository_id TEXT NOT NULL,
	path TEXT NOT NULL UNIQUE CHECK(path <> ''),
	base_commit TEXT NOT NULL CHECK(base_commit <> ''),
	state TEXT NOT NULL CHECK(state IN ('active','released')),
	UNIQUE(owner_attempt_id,repository_id),
	FOREIGN KEY(owner_attempt_id,task_id,project_id,channel_id,task_revision)
		REFERENCES attempts(id,task_id,project_id,channel_id,task_revision) ON DELETE CASCADE,
	FOREIGN KEY(task_id,repository_id) REFERENCES task_repositories(task_id,repository_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_repository_worktrees_task ON repository_worktrees(task_id,repository_id,state);
`

const attemptRepositoryTrees = `NULLIF((SELECT json_group_array(json_object(
	'id', w.tree_id, 'repository_id', w.repository_id, 'name', s.name,
	'worktree',json_object('path', w.path, 'base_commit', w.base_commit, 'state', w.state)) ORDER BY s.position)
	FROM repository_worktrees w JOIN task_repositories s ON s.task_id=w.task_id AND s.repository_id=w.repository_id
	WHERE w.owner_attempt_id=a.id),'[]')`

func (r repository) InsertTaskRepositories(task domain.Task, repos []domain.ProjectRepository) error {
	if len(repos) != len(task.RepositoryIDs) || len(repos) == 0 {
		return domain.Invalid
	}
	for i, repo := range repos {
		if repo.ID != task.RepositoryIDs[i] || repo.ProjectID != task.ProjectID {
			return domain.Forbidden
		}
		if err := r.exec(`INSERT INTO task_repositories(task_id,project_id,channel_id,repository_id,position,node_id,
			name,root_path,resource_key,git_common_path,git_common_key) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			task.ID, task.ProjectID, task.ChannelID, repo.ID, i, repo.NodeID, repo.Name, repo.RootPath, repo.ResourceKey, repo.GitCommonPath, repo.GitCommonKey); err != nil {
			return err
		}
	}
	return nil
}

func (r repository) TaskRepositories(scope domain.Scope, task domain.ID) ([]domain.ProjectRepository, error) {
	return readList(r, func(row scanner) (repo domain.ProjectRepository, err error) {
		err = row.Scan(&repo.ID, &repo.ProjectID, &repo.NodeID, &repo.Name, &repo.RootPath, &repo.ResourceKey, &repo.GitCommonPath, &repo.GitCommonKey)
		repo.Primary = repo.ID == repo.ProjectID
		return
	}, `SELECT repository_id,project_id,node_id,name,root_path,resource_key,git_common_path,git_common_key
		FROM task_repositories WHERE task_id=? AND project_id=? AND channel_id=? ORDER BY position`, task, scope.ProjectID, scope.ChannelID)
}

func (r repository) WorktreeOwner(project, tree domain.ID) (domain.Attempt, error) {
	return readOne(r, scanAttempt, `SELECT `+attemptColumns+` FROM attempts a WHERE a.project_id=? AND a.id=COALESCE(
		(SELECT owner_attempt_id FROM repository_worktrees WHERE tree_id=?2 AND project_id=?1),
		(SELECT attempt_id FROM worktree_syncs WHERE tree_id=?2 AND project_id=?1),?2)`, project, tree)
}

func (r repository) InsertRepositoryWorktree(a domain.Attempt, tree domain.RepositoryWorktree) error {
	if tree.Worktree == nil || tree.Worktree.State != domain.WorktreeActive {
		return domain.Invalid
	}
	return r.change(`INSERT INTO repository_worktrees(tree_id,owner_attempt_id,task_id,project_id,channel_id,
		task_revision,repository_id,path,base_commit,state)
		SELECT ?1,a.id,a.task_id,a.project_id,a.channel_id,a.task_revision,s.repository_id,?2,?3,'active'
		FROM attempts a JOIN task_repositories s ON s.task_id=a.task_id
		WHERE a.id=?4 AND a.project_id=?5 AND a.channel_id=?6 AND a.task_revision=?7 AND a.task_id=?8
		AND a.state='starting' AND a.turn_id=?9 AND NOT EXISTS(SELECT 1 FROM worktree_syncs WHERE tree_id=?1)
			AND s.repository_id=?10 AND ((s.position=0 AND a.id=?1
			AND a.worktree_path=?2 AND a.worktree_base_commit=?3 AND a.worktree_state='active')
			OR (s.position>0 AND NOT EXISTS(SELECT 1 FROM attempts WHERE id=?1)))`, domain.PreconditionFailed,
		tree.ID, tree.Worktree.Path, tree.Worktree.BaseCommit, a.ID, a.ProjectID, a.ChannelID, a.TaskRevision, a.TaskID, a.TurnID, tree.RepositoryID)
}

func (r repository) ReleaseRepositoryWorktree(a domain.Attempt, tree domain.ID) error {
	return r.change(`UPDATE repository_worktrees SET state='released' WHERE tree_id=? AND owner_attempt_id=?
		AND task_id=? AND task_revision=? AND project_id=? AND channel_id=? AND path=? AND base_commit=?
		AND EXISTS(SELECT 1 FROM attempts WHERE id=owner_attempt_id AND state NOT IN `+activeRunStates+`)`, domain.PreconditionFailed,
		tree, a.ID, a.TaskID, a.TaskRevision, a.ProjectID, a.ChannelID, a.Worktree.Path, a.Worktree.BaseCommit)
}
