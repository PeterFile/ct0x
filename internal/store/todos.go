package store

import "agentworkspace/internal/domain"

const todoSelect = `SELECT c.id,c.title,COALESCE(c.task_id,''),c.done,c.created_at,
	CASE WHEN t.id IS NULL THEN '' ELSE ` + taskPhase + ` END
	FROM channel_todos c LEFT JOIN tasks t ON t.id=c.task_id
	WHERE c.project_id=? AND c.channel_id=?`

func scanTodo(row scanner) (item domain.ChannelTodo, err error) {
	err = row.Scan(&item.ID, &item.Title, &item.TaskID, &item.Done, when(&item.CreatedAt), &item.Status)
	if item.TaskID != "" {
		item.Done = item.Status == domain.TaskCompleted
	}
	return
}

func (r repository) ChannelTodo(s domain.Scope, id domain.ID) (domain.ChannelTodo, error) {
	return readOne(r, scanTodo, todoSelect+" AND c.id=?", nowUTC(), s.ProjectID, s.ChannelID, id)
}

func (r repository) ChannelTodos(s domain.Scope, q domain.PageQuery) (domain.Page[domain.ChannelTodo], error) {
	return readPage(r, scanTodo, q, func(t domain.ChannelTodo) []string { return timeKey(t.CreatedAt, t.ID) },
		todoSelect, "c.created_at, c.id", nowUTC(), s.ProjectID, s.ChannelID)
}

func (r repository) SaveChannelTodo(s domain.Scope, item domain.ChannelTodo) error {
	return r.change(`INSERT INTO channel_todos(id,project_id,channel_id,title,task_id,done,created_at)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET title=excluded.title,task_id=excluded.task_id,done=excluded.done
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id`, domain.Conflict,
		item.ID, s.ProjectID, s.ChannelID, item.Title, nullZero(item.TaskID), item.TaskID == "" && item.Done, stamp(item.CreatedAt))
}
