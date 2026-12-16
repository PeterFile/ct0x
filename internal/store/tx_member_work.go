package store

import "agentworkspace/internal/domain"

const memberWorkSelect = `WITH delegated AS (
	SELECT d.id,d.task_id,d.question,d.created_at,` + delegationStatus + ` AS state,
		a.status AS assignment_status
	FROM task_work_delegations d JOIN assignments a ON a.id=d.assignment_id
	WHERE d.project_id=? AND d.channel_id=? AND d.member_id=?
), work(id,kind,section,task_id,title,state,created_at) AS (
	SELECT r.id,'turn',CASE WHEN r.state IN ` + activeRunStates + ` THEN 'turns' ELSE 'history' END,
		COALESCE(r.task_id,''),substr(COALESCE(t.title,CASE WHEN m.background=1 AND m.sender_id=r.member_id THEN '写入独立文档' WHEN m.background=1 THEN '后台讨论' ELSE m.content END),1,140),r.state,r.created_at
	FROM turns r JOIN deliveries l ON l.id=r.delivery_id JOIN messages m ON m.id=l.message_id
	LEFT JOIN tasks t ON t.id=r.task_id
	WHERE r.project_id=? AND r.channel_id=? AND r.member_id=?
	UNION ALL
	SELECT id,'task',CASE WHEN status IN ('open','handover_pending') THEN 'tasks' ELSE 'history' END,
		id,substr(title,1,140),` + taskPhase + `,created_at
	FROM tasks t WHERE project_id=? AND channel_id=? AND assignee_member_id=?
	UNION ALL
	SELECT id,'delegation',CASE WHEN state='active' AND assignment_status='active' THEN 'tasks' ELSE 'history' END,
		task_id,substr(question,1,140),state,created_at FROM delegated
) SELECT id,kind,section,task_id,title,state,created_at FROM work WHERE 1=1`

func (r repository) MemberWork(s domain.Scope, member domain.ID, q domain.PageQuery) (domain.Page[domain.MemberWorkItem], error) {
	return readPage(r, func(row scanner) (item domain.MemberWorkItem, err error) {
		err = row.Scan(&item.ID, &item.Kind, &item.Section, &item.TaskID, &item.Title, &item.State, when(&item.CreatedAt))
		return
	}, q, func(item domain.MemberWorkItem) []string {
		return []string{item.Section, stamp(item.CreatedAt), item.Kind, string(item.ID)}
	}, memberWorkSelect, "section, created_at, kind, id",
		s.ProjectID, s.ChannelID, member, s.ProjectID, s.ChannelID, member, nowUTC(), s.ProjectID, s.ChannelID, member)
}
