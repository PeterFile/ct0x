package store

import (
	"time"

	"agentworkspace/internal/domain"
)

const scheduleSchema = `
CREATE TABLE IF NOT EXISTS schedules (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id),
	owner_id TEXT NOT NULL,
	title TEXT NOT NULL,
	rule_json TEXT NOT NULL CHECK(json_valid(rule_json)),
	target_json TEXT NOT NULL CHECK(json_valid(target_json)),
	project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
	version INTEGER NOT NULL,
	state TEXT NOT NULL CHECK(state IN ('active','paused','auto_paused','completed','disabled')),
	next_at TEXT,
	last_slot TEXT,
	consecutive_failures INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	CHECK((state='active')=(next_at IS NOT NULL)),
	CHECK(project_id IS json_extract(target_json,'$.project_id'))
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS schedule_order ON schedules(workspace_id,owner_id,created_at,id);
CREATE INDEX IF NOT EXISTS schedule_due ON schedules(workspace_id,owner_id,next_at,id) WHERE state='active';
CREATE INDEX IF NOT EXISTS schedule_project ON schedules(project_id);
CREATE TRIGGER IF NOT EXISTS pause_inspection_schedules AFTER UPDATE OF revoked_at ON inspection_grants
WHEN OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL BEGIN
	UPDATE schedules SET state='paused',version=version+1,next_at=NULL,updated_at=NEW.revoked_at
	WHERE project_id=NEW.project_id AND target_json->>'$.grant_id'=NEW.id AND state='active';
END;
CREATE TABLE IF NOT EXISTS schedule_runs (
	id TEXT PRIMARY KEY,
	schedule_id TEXT NOT NULL REFERENCES schedules(id) ON DELETE CASCADE,
	version INTEGER NOT NULL,
	slot TEXT NOT NULL,
	trigger_kind TEXT NOT NULL CHECK(trigger_kind IN ('scheduled','manual')),
	state TEXT NOT NULL CHECK(state IN ('running','unknown','succeeded','failed','skipped')),
	scheduled_at TEXT NOT NULL,
	started_at TEXT NOT NULL,
	finished_at TEXT,
	missed INTEGER NOT NULL,
	reason TEXT NOT NULL,
	direct_chat_id TEXT,
	message_id TEXT,
	turn_id TEXT REFERENCES direct_turns(id),
	removed_count INTEGER NOT NULL DEFAULT 0,
	dead_letter INTEGER NOT NULL DEFAULT 0,
	archived_at TEXT,
	UNIQUE(schedule_id,slot),
	FOREIGN KEY(direct_chat_id,message_id) REFERENCES direct_messages(chat_id,id),
	CHECK((state IN ('running','unknown'))=(finished_at IS NULL)),
	CHECK((direct_chat_id IS NULL)=(turn_id IS NULL) AND (message_id IS NULL)=(turn_id IS NULL))
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS schedule_direct_turn ON schedule_runs(turn_id) WHERE turn_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS schedule_busy ON schedule_runs(schedule_id) WHERE state IN ('running','unknown');
CREATE INDEX IF NOT EXISTS schedule_pending ON schedule_runs(started_at,id) WHERE state='running' AND turn_id IS NULL;
CREATE INDEX IF NOT EXISTS schedule_history ON schedule_runs(schedule_id,started_at,id);
CREATE INDEX IF NOT EXISTS schedule_failures ON schedule_runs(started_at,id) WHERE dead_letter=1;
CREATE TABLE IF NOT EXISTS scheduled_deliveries (
	run_id TEXT PRIMARY KEY REFERENCES schedule_runs(id) ON DELETE CASCADE,
	delivery_id TEXT NOT NULL UNIQUE REFERENCES deliveries(id),
	turn_id TEXT REFERENCES turns(id)
) STRICT, WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS pause_channel_schedules AFTER UPDATE OF archived_at ON channels
WHEN OLD.archived_at IS NULL AND NEW.archived_at IS NOT NULL BEGIN
	UPDATE schedules SET state='paused',version=version+1,next_at=NULL,updated_at=NEW.archived_at
	WHERE project_id=NEW.project_id AND target_json->>'$.channel_id'=NEW.id AND state='active';
END;
CREATE TRIGGER IF NOT EXISTS pause_project_schedules AFTER UPDATE OF archived_at ON projects
WHEN OLD.archived_at IS NULL AND NEW.archived_at IS NOT NULL BEGIN
	UPDATE schedules SET state='paused',version=version+1,next_at=NULL,updated_at=NEW.archived_at
	WHERE project_id=NEW.id AND state='active';
END;
`

const scheduleExecutor = `COALESCE(NULLIF(s.target_json->>'$.bot_id',''),(SELECT bot_id FROM bot_members WHERE member_id=s.target_json->>'$.member_id'),'')`

const scheduleColumns = `SELECT s.id,s.title,s.rule_json,s.target_json,s.version,s.state,s.next_at,s.last_slot,s.consecutive_failures,s.created_at,s.updated_at,` + scheduleExecutor + `,
	COALESCE((SELECT id FROM schedule_runs WHERE schedule_id=s.id AND state IN ('running','unknown')),''),`

const scheduleFrom = ` FROM schedules s WHERE s.workspace_id=? AND s.owner_id=?`
const scheduleSelect = scheduleColumns + `''` + scheduleFrom
const scheduleListSelect = scheduleColumns + `COALESCE((SELECT state FROM schedule_runs WHERE schedule_id=s.id
    ORDER BY started_at DESC,id DESC LIMIT 1),'')` + scheduleFrom

func scanSchedule(row scanner) (s domain.Schedule, err error) {
	err = row.Scan(&s.ID, &s.Title, jsonInto(&s.Rule), jsonInto(&s.Target),
		&s.Version, &s.State, maybeWhen(&s.NextAt), maybeWhen(&s.LastSlot), &s.ConsecutiveFailures, when(&s.CreatedAt), when(&s.UpdatedAt), &s.ExecutorBotID, &s.ActiveRunID, &s.LastRunState)
	return
}

func (r repository) Schedules(q domain.PageQuery) (domain.Page[domain.Schedule], error) {
	return readPage(r, scanSchedule, q, func(s domain.Schedule) []string { return timeKey(s.CreatedAt, s.ID) },
		scheduleListSelect, "s.created_at, s.id", defaultWorkspaceID, domain.LocalUser)
}

const botScheduleFilter = ` AND ` + scheduleExecutor + `=? AND (s.state IN ('active','paused','auto_paused')
	OR (s.state='completed' AND EXISTS(SELECT 1 FROM schedule_runs WHERE schedule_id=s.id AND state IN ('running','unknown') AND trigger_kind='scheduled')))`

func (r repository) BotSchedules(bot domain.ID, q domain.PageQuery) (domain.Page[domain.Schedule], error) {
	return readPage(r, scanSchedule, q, func(s domain.Schedule) []string { return timeKey(s.CreatedAt, s.ID) },
		scheduleSelect+botScheduleFilter, "s.created_at, s.id", defaultWorkspaceID, domain.LocalUser, bot)
}

func (r repository) BotScheduleCount(bot domain.ID) (int, error) {
	return readOne(r, func(row scanner) (count int, err error) {
		err = row.Scan(&count)
		return
	}, `SELECT COUNT(*) FROM schedules s WHERE s.workspace_id=? AND s.owner_id=?`+botScheduleFilter, defaultWorkspaceID, domain.LocalUser, bot)
}

func (r repository) Schedule(id domain.ID) (domain.Schedule, error) {
	return readOne(r, scanSchedule, scheduleSelect+` AND s.id=?`, defaultWorkspaceID, domain.LocalUser, id)
}

func (r repository) NextSchedule() (id domain.ID, at time.Time, err error) {
	err = dbError(r.tx.QueryRowContext(r.ctx, `SELECT id,next_at FROM schedules WHERE workspace_id=? AND owner_id=? AND state='active'
		ORDER BY next_at,id LIMIT 1`, defaultWorkspaceID, domain.LocalUser).Scan(&id, when(&at)))
	return
}

func (r repository) InsertSchedule(s domain.Schedule) error {
	return r.exec(`INSERT INTO schedules(id,workspace_id,owner_id,title,rule_json,target_json,project_id,
		version,state,next_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.ID, defaultWorkspaceID, domain.LocalUser, s.Title, asJSON(s.Rule), asJSON(s.Target), nullZero(s.Target.ProjectID),
		s.Version, s.State, optionalTime(s.NextAt), stamp(s.CreatedAt), stamp(s.UpdatedAt))
}

func (r repository) UpdateSchedule(s domain.Schedule) error {
	return r.change(`UPDATE schedules SET version=?,state=?,next_at=?,last_slot=?,consecutive_failures=?,updated_at=?
		WHERE id=? AND workspace_id=? AND owner_id=?`, domain.NotFound,
		s.Version, s.State, optionalTime(s.NextAt), optionalTime(s.LastSlot), s.ConsecutiveFailures, stamp(s.UpdatedAt), s.ID, defaultWorkspaceID, domain.LocalUser)
}

func (r repository) EditSchedule(s domain.Schedule) error {
	return r.change(`UPDATE schedules SET title=?,rule_json=?,target_json=?,version=?,state=?,next_at=?,updated_at=?
		WHERE id=? AND workspace_id=? AND owner_id=? AND version=?`, domain.PreconditionFailed,
		s.Title, asJSON(s.Rule), asJSON(s.Target), s.Version, s.State, optionalTime(s.NextAt), stamp(s.UpdatedAt),
		s.ID, defaultWorkspaceID, domain.LocalUser, s.Version-1)
}

const scheduleRunSelect = `SELECT r.id,r.schedule_id,r.version,r.trigger_kind,r.state,r.scheduled_at,r.started_at,r.finished_at,COALESCE(i.id,''),
	r.missed,r.reason,COALESCE(r.direct_chat_id,''),COALESCE(r.message_id,''),COALESCE(r.turn_id,''),r.removed_count,r.dead_letter,r.archived_at,
	(SELECT json_object('project_id',d.project_id,'channel_id',d.channel_id,'member_id',d.recipient_member_id,
		'message_id',d.message_id,'delivery_id',d.id,'task_id',w.task_id,'turn_id',b.turn_id,'reply_message_id',t.reply_message_id)
	FROM deliveries d JOIN wakeups w ON w.delivery_id=d.id LEFT JOIN turns t ON t.id=b.turn_id
	WHERE d.id=b.delivery_id)
	FROM schedule_runs r CROSS JOIN schedules s ON s.id=r.schedule_id
	LEFT JOIN scheduled_deliveries b ON b.run_id=r.id
	LEFT JOIN inspections i ON i.id=r.id AND i.project_id=s.project_id AND i.grant_id=s.target_json->>'$.grant_id'
	WHERE s.workspace_id=? AND s.owner_id=?`

func scanScheduleRun(row scanner) (x domain.ScheduleRun, err error) {
	err = row.Scan(&x.ID, &x.ScheduleID, &x.Version, &x.Trigger, &x.State, when(&x.ScheduledAt), when(&x.StartedAt), maybeWhen(&x.FinishedAt), &x.InspectionID,
		&x.Missed, &x.Reason, &x.DirectChatID, &x.MessageID, &x.TurnID, &x.RemovedCount, &x.DeadLetter, maybeWhen(&x.ArchivedAt), jsonInto(&x.ChannelResult))
	return
}

func (r repository) ScheduleRun(id domain.ID) (domain.ScheduleRun, error) {
	return readOne(r, scanScheduleRun, scheduleRunSelect+` AND r.id=?`, defaultWorkspaceID, domain.LocalUser, id)
}

func (r repository) ScheduledDirectTurn(id domain.ID) (domain.ScheduleRun, error) {
	return readOne(r, scanScheduleRun, scheduleRunSelect+` AND r.turn_id=?`, defaultWorkspaceID, domain.LocalUser, id)
}

func (r repository) PendingScheduleRuns() ([]domain.ScheduleRun, error) {
	return readList(r, scanScheduleRun, scheduleRunSelect+` AND r.state='running' AND r.turn_id IS NULL AND b.run_id IS NULL AND i.id IS NULL
		AND (r.version<>s.version OR s.target_json->>'$.grant_id' IS NULL OR NOT `+inspectionSlotsFull+`
			OR s.target_json->>'$.grant_id' IN (`+inspectingGrants+`))
		ORDER BY r.started_at,r.id LIMIT 16`, defaultWorkspaceID, domain.LocalUser)
}

func (r repository) RunningScheduledInspections() ([]domain.ScheduleRun, error) {
	return readList(r, scanScheduleRun, scheduleRunSelect+` AND r.state='running' AND r.turn_id IS NULL AND i.id IS NOT NULL`,
		defaultWorkspaceID, domain.LocalUser)
}

func scheduleRunCursor(run domain.ScheduleRun) []string { return timeKey(run.StartedAt, run.ID) }

func (r repository) ScheduleRuns(plan domain.Schedule, q domain.PageQuery) (domain.Page[domain.ScheduleRun], error) {
	query := scheduleRunSelect + ` AND r.schedule_id=?`
	if plan.ExecutorBotID != "" {
		query = scheduleRunSelect + ` AND r.id IN (SELECT id FROM schedule_runs WHERE schedule_id=? ORDER BY started_at DESC,id DESC LIMIT 20)`
	}
	return readPage(r, scanScheduleRun, q, scheduleRunCursor, query, "r.started_at, r.id", defaultWorkspaceID, domain.LocalUser, plan.ID)
}

func (r repository) ScheduleFailures(archived bool, q domain.PageQuery) (domain.Page[domain.ScheduleRun], error) {
	return readPage(r, scanScheduleRun, q, scheduleRunCursor, scheduleRunSelect+` AND r.dead_letter=1 AND (r.archived_at IS NOT NULL)=?`,
		"r.started_at, r.id", defaultWorkspaceID, domain.LocalUser, archived)
}

func (r repository) InsertScheduleRun(run domain.ScheduleRun, slot string) error {
	return r.exec(`INSERT INTO schedule_runs(id,schedule_id,version,slot,trigger_kind,state,scheduled_at,started_at,finished_at,
		missed,reason) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, run.ID, run.ScheduleID, run.Version, slot, run.Trigger, run.State,
		stamp(run.ScheduledAt), stamp(run.StartedAt), optionalTime(run.FinishedAt), run.Missed, run.Reason)
}

func (r repository) CoalesceScheduledInspection(run domain.ScheduleRun, slot string) error {
	return r.change(`UPDATE schedule_runs SET slot=?,scheduled_at=?,missed=?
		WHERE id=? AND schedule_id=? AND version=? AND state='running' AND trigger_kind='scheduled'
		AND NOT EXISTS(SELECT 1 FROM inspections i WHERE i.id=schedule_runs.id)
		AND EXISTS(SELECT 1 FROM schedules s WHERE s.id=schedule_runs.schedule_id AND s.target_json->>'$.kind'='inspection')`,
		domain.PreconditionFailed, slot, stamp(run.ScheduledAt), run.Missed, run.ID, run.ScheduleID, run.Version)
}

func (r repository) UpdateScheduleRun(run domain.ScheduleRun) error {
	if c := run.ChannelResult; c != nil && c.TurnID != "" {
		if err := r.change(`UPDATE scheduled_deliveries SET turn_id=?
			WHERE run_id=? AND delivery_id=? AND (turn_id IS NULL OR turn_id=?)`, domain.PreconditionFailed,
			c.TurnID, run.ID, c.DeliveryID, c.TurnID); err != nil {
			return err
		}
	}
	return r.change(`UPDATE schedule_runs SET state=?,finished_at=?,reason=?,direct_chat_id=?,message_id=?,turn_id=?,
		removed_count=?,dead_letter=?,archived_at=? WHERE id=? AND schedule_id=? AND version=?`, domain.PreconditionFailed,
		run.State, optionalTime(run.FinishedAt), run.Reason, nullZero(run.DirectChatID), nullZero(run.MessageID),
		nullZero(run.TurnID), run.RemovedCount, run.DeadLetter, optionalTime(run.ArchivedAt), run.ID, run.ScheduleID, run.Version)
}

func (r repository) BindScheduledDelivery(id domain.ID, c domain.ScheduleChannelResult) error {
	return r.change(`INSERT INTO scheduled_deliveries(run_id,delivery_id)
		SELECT r.id,d.id FROM schedule_runs r JOIN schedules s ON s.id=r.schedule_id
		JOIN deliveries d ON d.project_id=s.project_id JOIN wakeups w ON w.delivery_id=d.id
		WHERE r.id=? AND r.state='running' AND r.turn_id IS NULL AND s.version=r.version
		AND d.project_id=? AND d.channel_id=? AND d.message_id=? AND d.recipient_member_id=?
		AND COALESCE(w.task_id,'')=? AND d.task_input=(s.target_json->>'$.kind'='subarea')
		AND (?='' OR d.id=?)`, domain.PreconditionFailed,
		id, c.ProjectID, c.ChannelID, c.MessageID, c.MemberID, c.TaskID, c.DeliveryID, c.DeliveryID)
}

func (r repository) ScheduledDeliveries(id domain.ID) ([]domain.ScheduledDelivery, error) {
	query, args := optionalFilter(`SELECT r.id,r.state,d.project_id,d.channel_id,d.id,d.state,w.state,COALESCE(b.turn_id,''),COALESCE(i.consumed_turn_id,'')
		FROM schedule_runs r CROSS JOIN scheduled_deliveries b ON b.run_id=r.id
		JOIN deliveries d ON d.id=b.delivery_id JOIN wakeups w ON w.delivery_id=d.id
		LEFT JOIN task_work_inputs i ON d.task_input=1 AND i.source_id=d.message_id AND i.task_id=w.task_id
		JOIN schedules s ON s.id=r.schedule_id
		WHERE r.state IN ('running','unknown') AND s.workspace_id=? AND s.owner_id=?`,
		"r.id", id, []any{defaultWorkspaceID, domain.LocalUser})
	return readList(r, func(row scanner) (d domain.ScheduledDelivery, err error) {
		err = row.Scan(&d.RunID, &d.RunState, &d.ProjectID, &d.ChannelID, &d.DeliveryID, &d.DeliveryState, &d.WakeupState, &d.BoundTurnID, &d.ConsumedTurnID)
		return
	}, query, args...)
}
