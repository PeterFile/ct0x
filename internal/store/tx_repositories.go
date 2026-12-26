package store

import (
	"errors"

	"agentworkspace/internal/domain"
)

const repositorySchema = `
CREATE TABLE IF NOT EXISTS project_repositories (
	id TEXT PRIMARY KEY CHECK(id <> ''),
	project_id TEXT NOT NULL,
	node_id TEXT NOT NULL,
	name TEXT NOT NULL CHECK(trim(name) <> ''),
	root_path TEXT NOT NULL CHECK(root_path <> ''),
	resource_key TEXT NOT NULL CHECK(resource_key <> ''),
	git_common_path TEXT NOT NULL CHECK(git_common_path <> ''),
	git_common_key TEXT NOT NULL CHECK(git_common_key <> ''),
	setup_path TEXT NOT NULL CHECK(setup_path <> ''),
	setup_trust TEXT NOT NULL DEFAULT '',
	revision INTEGER NOT NULL CHECK(revision > 0),
	removed INTEGER NOT NULL DEFAULT 0 CHECK(removed=0 OR (removed=1 AND id<>project_id)),
	UNIQUE(project_id,id),
	FOREIGN KEY(project_id,node_id) REFERENCES projects(id,node_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_repositories_name ON project_repositories(project_id,name COLLATE NOCASE) WHERE removed=0 AND id<>project_id;
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_repositories_root ON project_repositories(node_id,resource_key) WHERE removed=0 AND id<>project_id;
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_repositories_common ON project_repositories(node_id,git_common_key) WHERE removed=0 AND id<>project_id;
`

const repositorySelect = `SELECT id,project_id,node_id,name,root_path,resource_key,git_common_path,git_common_key,setup_path,setup_trust,revision
	FROM project_repositories WHERE removed=0`

func scanRepository(s scanner) (repo domain.ProjectRepository, err error) {
	err = s.Scan(&repo.ID, &repo.ProjectID, &repo.NodeID, &repo.Name, &repo.RootPath, &repo.ResourceKey, &repo.GitCommonPath, &repo.GitCommonKey, &repo.SetupPath, &repo.SetupTrust, &repo.Revision)
	repo.Primary = repo.ID == repo.ProjectID
	repo.HasTrust = repo.SetupTrust != ""
	return
}

func (r repository) ProjectRepositories(project domain.ID) ([]domain.ProjectRepository, error) {
	return readList(r, scanRepository, repositorySelect+` AND project_id=? ORDER BY id<>project_id,name,id`, project)
}

func (r repository) ProjectRepository(project, id domain.ID) (domain.ProjectRepository, error) {
	repo, err := readOne(r, scanRepository, repositorySelect+` AND project_id=? AND id=?`, project, id)
	if project == id && errors.Is(err, domain.NotFound) {
		p, readErr := r.Project(project)
		if readErr != nil {
			return repo, readErr
		}
		if p.RootPath != "" {
			return p.PrimaryRepository(), nil
		}
	}
	return repo, err
}

func (r repository) RepositoryBindings(node domain.ExecutionNodeID) ([]domain.ProjectRepository, error) {
	return readList(r, scanRepository, repositorySelect+` AND node_id=? AND id<>project_id`, node)
}

func (r repository) SaveProjectRepository(repo domain.ProjectRepository) error {
	return r.change(`INSERT INTO project_repositories(id,project_id,node_id,name,root_path,resource_key,git_common_path,git_common_key,setup_path,setup_trust,revision)
	VALUES(?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET name=excluded.name,setup_path=excluded.setup_path,setup_trust=excluded.setup_trust,revision=excluded.revision
	WHERE removed=0 AND project_id=excluded.project_id AND revision=excluded.revision-1`, domain.PreconditionFailed,
		repo.ID, repo.ProjectID, repo.NodeID, repo.Name, repo.RootPath, repo.ResourceKey, repo.GitCommonPath, repo.GitCommonKey, repo.SetupPath, repo.SetupTrust, repo.Revision)
}

func (r repository) RemoveProjectRepository(project, id domain.ID) error {
	inUse, err := readOne(r, scanBool, `SELECT EXISTS(
		SELECT 1 FROM task_repositories s JOIN tasks t ON t.id=s.task_id
		WHERE s.project_id=? AND s.repository_id=? AND (t.status IN ('open','handover_pending')
			OR EXISTS(SELECT 1 FROM worktree_syncs w WHERE w.task_id=s.task_id AND w.repository_id=s.repository_id AND w.worktree_state='active')
			OR EXISTS(SELECT 1 FROM repository_worktrees w WHERE w.task_id=s.task_id
				AND w.repository_id=s.repository_id AND w.state='active')))`, project, id)
	if err != nil {
		return err
	}
	if inUse {
		return domain.Problem{Code: domain.Conflict, Message: "仍有任务使用此仓库，请先结束任务并清理对应工作树"}
	}
	return r.change(`UPDATE project_repositories SET removed=1,setup_trust='',revision=revision+1
	 WHERE project_id=? AND id=? AND id<>project_id AND removed=0`, domain.NotFound, project, id)
}
