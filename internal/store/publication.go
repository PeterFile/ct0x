package store

import (
	"encoding/json"

	"agentworkspace/internal/domain"
)

const publicationSchema = `
CREATE TABLE IF NOT EXISTS worktree_publications (
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	repository_key TEXT NOT NULL,
	repository_id TEXT NOT NULL,
	pull_request INTEGER NOT NULL,
	version INTEGER NOT NULL CHECK (version>0),
	record_json TEXT NOT NULL CHECK (json_valid(record_json)),
	PRIMARY KEY(project_id,channel_id,task_id,repository_key),
	FOREIGN KEY(task_id,project_id,channel_id) REFERENCES tasks(id,project_id,channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS idx_worktree_pull_request
	ON worktree_publications(repository_id,pull_request) WHERE pull_request>0;
CREATE TABLE IF NOT EXISTS worktree_review_comments (
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	repository_key TEXT NOT NULL,
	repository_id TEXT NOT NULL,
	pull_request INTEGER NOT NULL,
	thread_id TEXT NOT NULL,
	comment_id TEXT NOT NULL,
	message_id TEXT NOT NULL,
	PRIMARY KEY(repository_id,pull_request,comment_id),
	FOREIGN KEY(project_id,channel_id,task_id,repository_key)
		REFERENCES worktree_publications(project_id,channel_id,task_id,repository_key) ON DELETE CASCADE,
	FOREIGN KEY(message_id,project_id,channel_id) REFERENCES messages(id,project_id,channel_id)
		ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;`

func (r repository) WorktreePublication(s domain.Scope, task domain.ID, repositoryKey string) (domain.WorktreePublication, error) {
	p, err := readOne(r, scanPublication, `SELECT record_json FROM worktree_publications
		WHERE project_id=? AND channel_id=? AND task_id=? AND repository_key=?`,
		s.ProjectID, s.ChannelID, task, repositoryKey)
	if err == nil && (p.Status == "pending" || p.Status == "uncertain") &&
		(p.Action == domain.PublicationRefresh || p.Action == domain.PublicationImport) {
		return r.recoverPublicationAction(p)
	}
	return p, err
}

func (r repository) recoverPublicationAction(p domain.WorktreePublication) (domain.WorktreePublication, error) {
	operation := "publish_worktree:" + string(p.AttemptID)
	rows, err := r.tx.QueryContext(r.ctx, `SELECT record_id, result_json, count(*) OVER (PARTITION BY result_json->>'version')
		FROM idempotency_keys WHERE operation IN (?,?) AND actor_id=? AND scope_id=? AND erased_by IS NULL
		ORDER BY result_json->>'version' DESC NULLS FIRST`,
		operation, "prompt_"+operation, domain.LocalUser, p.ProjectID)
	if err != nil {
		return p, dbError(err)
	}
	defer rows.Close()
	version := p.Version
	for rows.Next() {
		var receipt domain.WorktreePublication
		var record domain.ID
		var copies int
		if err := rows.Scan(&record, jsonInto(&receipt), &copies); err != nil {
			return p, dbError(err)
		}
		if copies != 1 || receipt.Version != version || !samePublicationReceipt(p, receipt) {
			return p, nil
		}
		switch receipt.Action {
		case domain.PublicationRefresh, domain.PublicationImport:
			if record != "" {
				return p, nil
			}
			version--
		case domain.PublicationPush, domain.PublicationCreate, domain.PublicationMerge:
			if record != "" && receipt.Status == "uncertain" {
				p.Action = receipt.Action
			}
			return p, nil
		default:
			return p, nil
		}
	}
	return p, dbError(rows.Err())
}

func samePublicationReceipt(p, receipt domain.WorktreePublication) bool {
	if receipt.Version == p.Version && receipt.Action != p.Action {
		return false
	}
	receipt.Action, receipt.Version, receipt.UpdatedAt = p.Action, p.Version, p.UpdatedAt
	if p.PublishedTree != nil && receipt.PublishedTree != nil && *p.PublishedTree == *receipt.PublishedTree {
		receipt.PublishedTree = p.PublishedTree
	}
	return receipt == p
}

func (r repository) ContinuationPublications(s domain.Scope, task domain.ID) ([]domain.WorktreePublication, error) {
	return readList(r, scanPublication, `SELECT record_json FROM worktree_publications
		WHERE project_id=? AND channel_id=? AND task_id=?
		AND COALESCE(record_json->>'preflight_only',0)=0
		AND COALESCE(record_json->>'pr_state','') NOT IN ('CLOSED','MERGED')
		AND (pull_request>0 OR record_json->>'published_head'<>'' OR record_json->>'status' IN ('pending','uncertain'))`,
		s.ProjectID, s.ChannelID, task)
}

func scanPublication(row scanner) (p domain.WorktreePublication, err error) {
	err = row.Scan(jsonInto(&p))
	return
}

func (r repository) SaveWorktreePublication(p domain.WorktreePublication) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if p.Version == 1 {
		return r.change(`INSERT INTO worktree_publications
			(project_id,channel_id,task_id,repository_key,repository_id,pull_request,version,record_json)
			VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, domain.Conflict,
			p.ProjectID, p.ChannelID, p.TaskID, p.RepositoryKey, p.RepositoryID, p.PullRequest, p.Version, string(raw))
	}
	return r.change(`UPDATE worktree_publications SET repository_id=?,pull_request=?,version=?,record_json=?
		WHERE project_id=? AND channel_id=? AND task_id=? AND repository_key=? AND version=?
		AND (repository_id='' OR repository_id=?) AND (pull_request=0 OR pull_request=?)`, domain.Conflict,
		p.RepositoryID, p.PullRequest, p.Version, string(raw), p.ProjectID, p.ChannelID, p.TaskID,
		p.RepositoryKey, p.Version-1, p.RepositoryID, p.PullRequest)
}

func (r repository) ReserveReviewComment(p domain.WorktreePublication, thread, comment string, message domain.ID) (bool, error) {
	result, err := r.tx.ExecContext(r.ctx, `INSERT INTO worktree_review_comments
		(project_id,channel_id,task_id,repository_key,repository_id,pull_request,thread_id,comment_id,message_id)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(repository_id,pull_request,comment_id) DO NOTHING`,
		p.ProjectID, p.ChannelID, p.TaskID, p.RepositoryKey, p.RepositoryID, p.PullRequest, thread, comment, message)
	if err != nil {
		return false, dbError(err)
	}
	n, err := result.RowsAffected()
	return n == 1, dbError(err)
}
