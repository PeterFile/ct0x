package store

import (
	"database/sql"
	"errors"

	"agentworkspace/internal/domain"
)

const purgeScope = `project_id=?1 AND (?2='' OR channel_id=?2)`
const purgeSource = `source_project_id=?1 AND (?2='' OR source_channel_id=?2)`
const foreignScopeReference = purgeSource + ` AND NOT (` + purgeScope + `) AND source_loss_receipt IS NULL`

func (r repository) PurgeScope(event domain.AuditEvent, confirmation string) error {
	scope := event.Scope
	project, err := r.Project(scope.ProjectID)
	if err != nil {
		return err
	}
	name := project.Name
	if scope.ChannelID != "" {
		channel, err := r.Channel(scope)
		if err != nil {
			return err
		}
		name = channel.Name
	}
	if confirmation != name {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "输入的名称与当前删除对象不一致，请重新确认"}
	}
	if err := r.checkScopePurge(scope); err != nil {
		return err
	}
	if err := r.InsertAudit(event); err != nil {
		return err
	}
	if err := r.exec(`INSERT INTO scope_purge_permits(receipt,project_id,channel_id) VALUES(?,?,?)`,
		event.ID, scope.ProjectID, scope.ChannelID); err != nil {
		return err
	}
	if err := r.exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	if err := r.exec(`UPDATE task_dependencies SET source_loss_receipt=?3 WHERE `+foreignScopeReference,
		scope.ProjectID, scope.ChannelID, event.ID); err != nil {
		return err
	}
	if err := r.exec(`UPDATE artifact_read_grants SET source_loss_receipt=?3,status='revoked',
		revoked_at=COALESCE(revoked_at,?4) WHERE `+foreignScopeReference,
		scope.ProjectID, scope.ChannelID, event.ID, stamp(event.CreatedAt)); err != nil {
		return err
	}
	if err := r.eraseScopeReplays(scope, event.ID); err != nil {
		return err
	}
	if err := r.deleteScopeRows(scope); err != nil {
		return err
	}
	if err := r.exec(`DELETE FROM scope_purge_permits WHERE receipt=?`, event.ID); err != nil {
		return err
	}
	var table string
	err = r.tx.QueryRowContext(r.ctx, `SELECT "table" FROM pragma_foreign_key_check LIMIT 1`).Scan(&table)
	if err == nil {
		return domain.Problem{Code: domain.Conflict, Message: "删除对象仍被其他项目或频道引用，未删除"}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dbError(err)
	}
	*r.searchDirty = true
	return nil
}

func (r repository) checkScopePurge(scope domain.Scope) error {
	busy, err := r.ScopeBusy(scope)
	if err != nil {
		return err
	}
	if !busy {
		busy, err = readOne(r, scanBool, `SELECT
			EXISTS(SELECT 1 FROM resource_claims WHERE `+purgeScope+`)
			OR EXISTS(SELECT 1 FROM attempts WHERE `+purgeScope+` AND (
				state IN ('running','cancel_requested','unknown') OR (state='starting' AND turn_id IS NOT NULL)))
			OR EXISTS(SELECT 1 FROM task_dependencies d
				JOIN attempts a ON a.task_id=d.task_id AND a.project_id=d.project_id AND a.channel_id=d.channel_id
				WHERE d.source_project_id=?1 AND (?2='' OR d.source_channel_id=?2)
				AND NOT (d.project_id=?1 AND (?2='' OR d.channel_id=?2))
				AND d.source_loss_receipt IS NULL AND (
					a.state IN ('running','cancel_requested','unknown') OR (a.state='starting' AND a.turn_id IS NOT NULL)))
			OR EXISTS(SELECT 1 FROM artifact_read_grants g
				JOIN turns t ON t.project_id=g.project_id AND t.channel_id=g.channel_id
					AND t.thread_id=g.thread_id AND t.member_id=g.recipient_member_id
					AND (g.delivery_id IS NULL OR g.delivery_id=t.delivery_id)
				WHERE g.source_project_id=?1 AND (?2='' OR g.source_channel_id=?2)
				AND NOT (g.project_id=?1 AND (?2='' OR g.channel_id=?2))
				AND g.source_loss_receipt IS NULL AND t.state IN `+activeRunStates+`)`, scope.ProjectID, scope.ChannelID)
		if err != nil {
			return err
		}
	}
	if busy {
		return domain.Problem{Code: domain.Conflict, Message: "仍有活跃运行、未释放资源或未完成对账，处理后才能永久删除"}
	}
	hasWorktree, err := readOne(r, scanBool, `SELECT EXISTS(
		SELECT 1 FROM attempts WHERE `+purgeScope+` AND worktree_state='active')`, scope.ProjectID, scope.ChannelID)
	if err != nil {
		return err
	}
	if hasWorktree {
		return domain.Problem{Code: domain.Conflict, Message: "仍有登记的任务工作树，请先清理再永久删除"}
	}
	return nil
}

func scanBool(row scanner) (bool, error) {
	var b bool
	err := row.Scan(&b)
	return b, err
}

func (r repository) eraseScopeReplays(scope domain.Scope, receipt domain.ID) error {
	return r.exec(`WITH scoped_ids AS (
		SELECT id FROM channels WHERE project_id=?1 AND (?2='' OR id=?2)
		UNION ALL SELECT id FROM threads WHERE `+purgeScope+`
		UNION ALL SELECT id FROM turns WHERE `+purgeScope+`
		UNION ALL SELECT id FROM decisions WHERE `+purgeScope+`
		UNION ALL SELECT ?1 WHERE ?2=''
	)
	UPDATE idempotency_keys SET result_json='null',erased_by=?3
	WHERE erased_by IS NULL AND instr(operation,'hard_delete_scope:')<>1 AND (
		scope_id IN (SELECT id FROM scoped_ids)
		OR (scope_id='workspace' AND operation='create_project' AND ?2='' AND json_extract(result_json,'$.id')=?1)
		OR (scope_id=?1 AND operation='create_channel' AND json_extract(result_json,'$.id')=?2)
		OR (scope_id=?1 AND substr(operation,1,instr(operation,':')-1) IN
			('cancel_attempt','apply_worktree','release_worktree','discard_worktree','reconcile_attempt')
			AND substr(operation,instr(operation,':')+1) IN (SELECT id FROM attempts WHERE `+purgeScope+`))
		OR (json_extract(result_json,'$.project_id')=?1 AND (?2='' OR json_extract(result_json,'$.channel_id')=?2))
		OR (json_extract(result_json,'$.scope.project_id')=?1 AND (?2='' OR json_extract(result_json,'$.scope.channel_id')=?2))
		OR (json_extract(result_json,'$.message.project_id')=?1 AND (?2='' OR json_extract(result_json,'$.message.channel_id')=?2))
		OR (json_extract(result_json,'$.source_project_id')=?1 AND (?2='' OR json_extract(result_json,'$.source_channel_id')=?2))
	)`, scope.ProjectID, scope.ChannelID, receipt)
}

func (r repository) deleteScopeRows(scope domain.Scope) error {
	for _, statement := range []string{
		`DELETE FROM task_delegation_directory_reads WHERE delegation_id IN (SELECT id FROM task_work_delegations WHERE ` + purgeScope + `) OR grant_id IN (SELECT id FROM workspace_grants WHERE ` + purgeScope + `)`,
		`DELETE FROM search_pending_messages WHERE sequence IN (SELECT sequence FROM messages WHERE ` + purgeScope + `)`,
		`DELETE FROM search_message_trigram WHERE rowid IN (SELECT sequence FROM messages WHERE ` + purgeScope + `)`,
		`DELETE FROM search_message_short WHERE rowid IN (SELECT sequence FROM messages WHERE ` + purgeScope + `)`,
		`DELETE FROM decision_reporters WHERE decision_id IN (SELECT id FROM decisions WHERE ` + purgeScope + `)`,
		`DELETE FROM turn_skill_bindings WHERE turn_id IN (SELECT id FROM turns WHERE ` + purgeScope + `)`,
		`DELETE FROM workspace_operation_effects WHERE operation_id IN (SELECT id FROM workspace_operations WHERE ` + purgeScope + `)`,
	} {
		if err := r.exec(statement, scope.ProjectID, scope.ChannelID); err != nil {
			return err
		}
	}
	for _, table := range []string{
		"turn_execution_roots",
		"automatic_verification_queue",
		"artifact_read_grants", "task_dependencies", "workspace_grants", "workspace_operations",
		"reviews", "verifications", "submission_artifacts", "project_experiences", "decisions",
		"task_lineage", "task_thread_links", "task_work_inputs", "task_constraint_impacts",
		"task_work_delegations", "task_work_reports", "task_work_handbacks", "run_explanations",
		"channel_dispatch_intents", "channel_discussions", "channel_discussion_events",
		"thread_corrections", "thread_state_revisions", "skill_snapshots",
		"artifact_versions", "artifacts", "submissions", "attempts", "assignments", "mandates", "tasks",
		"terminal_runs", "turns", "wakeups", "deliveries", "messages", "sessions", "threads", "channel_members",
		"channel_policies",
	} {
		if err := r.exec(`DELETE FROM `+table+` WHERE `+purgeScope, scope.ProjectID, scope.ChannelID); err != nil {
			return err
		}
	}
	if err := r.exec(`DELETE FROM channels WHERE project_id=?1 AND (?2='' OR id=?2)`, scope.ProjectID, scope.ChannelID); err != nil {
		return err
	}
	if scope.ChannelID == "" {
		return r.change(`DELETE FROM projects WHERE id=? AND workspace_id=?`, domain.NotFound, scope.ProjectID, defaultWorkspaceID)
	}
	return nil
}
