package store

import "agentworkspace/internal/domain"

func (r repository) TaskWorkPending(a domain.Attempt) (bool, error) {
	return readOne(r, func(row scanner) (pending bool, err error) {
		err = row.Scan(&pending)
		return
	}, `SELECT EXISTS(SELECT 1 FROM turns WHERE task_id=?1 AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM attempts WHERE task_id=?1 AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM resource_claims c JOIN turns t ON t.id=c.turn_id WHERE t.task_id=?1)
		OR EXISTS(SELECT 1 FROM workspace_operations WHERE task_id=?1 AND project_id=?2 AND channel_id=?3
			AND outcome IN ('pending','unknown','applied_sync_error'))
		OR EXISTS(SELECT 1 FROM wakeups WHERE task_id=?1 AND assignment_id=?4 AND state IN ('pending','claimed'))
		OR EXISTS(SELECT 1 FROM channel_dispatch_intents WHERE state='pending' AND project_id=?2 AND channel_id=?3
			AND input_json->>'task_id'=?1)
		OR EXISTS(SELECT 1 FROM task_work_inputs WHERE task_id=?1 AND assignment_id=?4 AND task_revision=?5 AND status='pending')
		OR EXISTS(SELECT 1 FROM decisions d WHERE d.author_turn_id=?6 AND d.task_id=?1 AND d.status='answered'
			AND d.question_json->>'action'='native_reply' AND `+nativeAnswerProgress+`<>'resumed')
		OR EXISTS(SELECT 1 `+decisionFrom+` WHERE d.project_id=?2 AND d.channel_id=?3 AND d.task_id=?1
			AND COALESCE(d.question_json->>'action','')<>'review_submission' AND `+pendingDecisionFilter+`)`,
		a.TaskID, a.ProjectID, a.ChannelID, a.AssignmentID, a.TaskRevision, a.TurnID, nowUTC())
}
