package store

import "agentworkspace/internal/domain"

func (r repository) RetiringMemberCount(s domain.Scope) (int, error) {
	return readOne(r, func(row scanner) (count int, err error) {
		err = row.Scan(&count)
		return
	}, `SELECT COUNT(*) FROM channel_members m
 WHERE m.project_id=? AND m.channel_id=? AND m.lifecycle='temporary' AND m.status='left'
 AND (EXISTS(SELECT 1 FROM turns t WHERE t.member_id=m.id AND t.state IN `+activeRunStates+`)
 OR EXISTS(SELECT 1 FROM resource_claims c WHERE c.holder_member_id=m.id)
 OR EXISTS(SELECT 1 FROM tasks t WHERE t.project_id=m.project_id AND t.channel_id=m.channel_id
  AND t.assignee_member_id=m.id AND t.status='handover_pending')
 OR EXISTS(SELECT 1 FROM workspace_operations w WHERE w.project_id=m.project_id AND w.channel_id=m.channel_id AND w.member_id=m.id
  AND w.outcome IN ('pending','unknown','applied_sync_error'))
 OR EXISTS(SELECT 1 FROM wakeups w WHERE w.member_id=m.id AND w.state IN ('pending','claimed') AND w.reason LIKE 'delegation%'))`, s.ProjectID, s.ChannelID)
}

func (r repository) SettledTeamMembers(s domain.Scope, task domain.ID) ([]domain.Member, error) {
	return readList(r, scanMember, memberSelect+`
 AND task_id=? AND lifecycle='temporary' AND status='active' AND join_kind='create'
 AND EXISTS(SELECT 1 FROM tasks t WHERE t.id=channel_members.task_id AND t.status IN ('accepted','cancelled'))
 AND NOT EXISTS(SELECT 1 FROM turns t WHERE t.task_id=channel_members.task_id AND t.state IN `+activeRunStates+`)
 AND NOT EXISTS(SELECT 1 FROM attempts a WHERE a.task_id=channel_members.task_id AND a.state IN `+activeRunStates+`)
 AND NOT EXISTS(SELECT 1 FROM assignments a WHERE a.task_id=channel_members.task_id AND a.status='active')
 AND NOT EXISTS(SELECT 1 FROM workspace_operations w WHERE w.project_id=channel_members.project_id AND w.channel_id=channel_members.channel_id
  AND w.task_id=channel_members.task_id AND w.outcome IN ('pending','unknown','applied_sync_error'))`, s.ProjectID, s.ChannelID, task)
}

func (r repository) PendingMemberDelegations(s domain.Scope, member domain.ID) ([]domain.Wakeup, error) {
	return readList(r, scanWakeup, wakeupSelect+` WHERE project_id=? AND channel_id=? AND member_id=? AND state='pending'
 AND (reason LIKE 'delegation:%' OR reason LIKE 'delegation_report:%' OR reason='delegation_report')`, s.ProjectID, s.ChannelID, member)
}
