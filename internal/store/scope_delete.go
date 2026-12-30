package store

import (
	"database/sql"
	"errors"

	"agentworkspace/internal/domain"
)

const purgeScope = `project_id=?1 AND (?2='' OR channel_id=?2)`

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
				state IN ('running','cancel_requested','unknown') OR (state='starting' AND turn_id IS NOT NULL)))`, scope.ProjectID, scope.ChannelID)
		if err != nil {
			return err
		}
	}
	if busy {
		return domain.Problem{Code: domain.Conflict, Message: "仍有活跃运行、未释放资源或未完成对账，处理后才能永久删除"}
	}
	hasWorktree, err := readOne(r, scanBool, `SELECT EXISTS(
		SELECT 1 FROM attempts WHERE `+purgeScope+` AND worktree_state='active')
		OR EXISTS(SELECT 1 FROM worktree_syncs WHERE `+purgeScope+` AND worktree_state='active')
		OR EXISTS(SELECT 1 FROM repository_worktrees WHERE `+purgeScope+` AND state='active')`, scope.ProjectID, scope.ChannelID)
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
		UNION ALL SELECT id FROM direct_chats WHERE project_id=?1 AND ?2=''
		UNION ALL SELECT id FROM schedules WHERE project_id=?1 AND (?2='' OR target_json->>'$.channel_id'=?2)
		UNION ALL SELECT r.id FROM schedule_runs r JOIN schedules s ON r.schedule_id=s.id
			WHERE s.project_id=?1 AND (?2='' OR s.target_json->>'$.channel_id'=?2)
		UNION ALL SELECT b.run_id FROM scheduled_deliveries b JOIN deliveries d ON d.id=b.delivery_id WHERE `+purgeScope+`

		UNION ALL SELECT id FROM turns WHERE `+purgeScope+`
		UNION ALL SELECT id FROM decisions WHERE `+purgeScope+`
		UNION ALL SELECT ?1 WHERE ?2=''
	)
	UPDATE idempotency_keys SET result_json='null',erased_by=?3
	WHERE erased_by IS NULL AND instr(operation,'hard_delete_scope:')<>1 AND (
		scope_id IN (SELECT id FROM scoped_ids)
		OR (operation IN ('create_schedule','run_schedule') AND json_extract(result_json,'$') IN (SELECT id FROM scoped_ids))
		OR (scope_id='workspace' AND operation='create_project' AND ?2='' AND json_extract(result_json,'$.id')=?1)
		OR (operation='dismiss_bot_checkin' AND (
			(result_json->>'kind'='channel' AND result_json->>'id' IN (SELECT id FROM decisions WHERE `+purgeScope+`))
			OR (?2='' AND result_json->>'kind'='direct' AND result_json->>'id' IN (
				SELECT d.id FROM direct_questions d JOIN direct_chats c ON c.id=d.chat_id WHERE c.project_id=?1))))
		OR (operation='create_quick_channel' AND json_extract(result_json,'$.id') IN (SELECT id FROM scoped_ids))
		OR (scope_id=?1 AND operation='create_channel' AND json_extract(result_json,'$.id')=?2)
		OR (scope_id=?1 AND substr(operation,1,instr(operation,':')-1) IN
			('cancel_attempt','apply_worktree','release_worktree','discard_worktree','sync_worktree','publish_worktree','reconcile_attempt')
			AND substr(operation,instr(operation,':')+1) IN (SELECT id FROM attempts WHERE `+purgeScope+`
				UNION ALL SELECT tree_id FROM worktree_syncs WHERE `+purgeScope+`
				UNION ALL SELECT tree_id FROM repository_worktrees WHERE `+purgeScope+`))
		OR (json_extract(result_json,'$.project_id')=?1 AND (?2='' OR json_extract(result_json,'$.channel_id')=?2))
		OR (json_extract(result_json,'$.scope.project_id')=?1 AND (?2='' OR json_extract(result_json,'$.scope.channel_id')=?2))
		OR (json_extract(result_json,'$.message.project_id')=?1 AND (?2='' OR json_extract(result_json,'$.message.channel_id')=?2))
	)`, scope.ProjectID, scope.ChannelID, receipt)
}

func (r repository) deleteScopeRows(scope domain.Scope) error {
	for _, statement := range []string{
		`DELETE FROM schedules WHERE project_id=?1 AND (?2='' OR target_json->>'$.channel_id'=?2)`,
		`DELETE FROM schedule_runs WHERE id IN (SELECT b.run_id FROM scheduled_deliveries b
			JOIN deliveries d ON d.id=b.delivery_id WHERE ` + purgeScope + `)`,
		`DELETE FROM search_pending_messages WHERE sequence IN (SELECT sequence FROM messages WHERE ` + purgeScope + `)`,
		`DELETE FROM search_message_trigram WHERE rowid IN (SELECT sequence FROM messages WHERE ` + purgeScope + `)`,
		`DELETE FROM search_message_short WHERE rowid IN (SELECT sequence FROM messages WHERE ` + purgeScope + `)`,
		`DELETE FROM decision_reporters WHERE decision_id IN (SELECT id FROM decisions WHERE ` + purgeScope + `)`,
		`DELETE FROM turn_skill_bindings WHERE turn_id IN (SELECT id FROM turns WHERE ` + purgeScope + `)`,
	} {
		if err := r.exec(statement, scope.ProjectID, scope.ChannelID); err != nil {
			return err
		}
	}
	for _, table := range []string{
		"bot_memory_candidates", "message_steers", "turn_execution_roots",
		"project_experiences", "decisions",
		"task_message_links", "task_work_inputs", "task_constraint_impacts",
		"task_work_delegations", "task_work_reports", "task_work_handbacks", "task_owner_reports", "run_explanations",
		"channel_dispatch_intents", "channel_discussions", "channel_discussion_events",
		"context_facts", "skill_snapshots",
		"attempts", "assignments", "mandates", "tasks",
		"terminal_runs", "turns", "wakeups", "deliveries", "messages", "sessions", "channel_members",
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
