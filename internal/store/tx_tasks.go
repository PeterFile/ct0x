package store

import (
	"errors"
	"slices"
	"time"

	"agentworkspace/internal/domain"
)

const taskBeforeStatus = `SELECT t.id,t.project_id,t.channel_id,t.title,t.description,t.requirement,t.kind,
	COALESCE(t.assignee_member_id,''),`
const taskAfterStatus = `,t.revision,COALESCE(t.active_attempt_id,''),COALESCE(t.completed_attempt_id,''),t.completed_at,
	t.cancelled_at,t.cancel_reason,t.created_at,` + taskPauseStatus + `,NULLIF((SELECT json_group_array(repository_id ORDER BY position)
	FROM task_repositories WHERE task_id=t.id),'[]')`
const taskPauseStatus = `CASE WHEN t.status='open' AND (` + taskPauseEvent + `)='pause_requested' THEN
		CASE WHEN EXISTS(SELECT 1 FROM turns x WHERE x.task_id=t.id AND x.state IN ` + activeRunStates + `)
			OR EXISTS(SELECT 1 FROM resource_claims c JOIN turns x ON x.id=c.turn_id WHERE x.task_id=t.id)
			THEN 'requested' ELSE 'paused' END
		ELSE '' END`
const taskOriginMessage = `COALESCE((SELECT m.origin_message_id FROM mandates m
	WHERE m.project_id=t.project_id AND m.channel_id=t.channel_id AND m.task_id=t.id AND COALESCE(m.origin_message_id,'')<>''
	ORDER BY CASE WHEN m.status='active' THEN 0 ELSE 1 END, m.authority_generation DESC LIMIT 1),'')`
const taskFrom = ` FROM tasks t WHERE t.project_id=? AND t.channel_id=?`

const taskSelect = taskBeforeStatus + "t.status" + taskAfterStatus + `,''` + taskFrom
const taskViewSelect = taskBeforeStatus + taskPhase + taskAfterStatus + `,` + taskOriginMessage + taskFrom

func scanTask(row scanner) (t domain.Task, err error) {
	err = row.Scan(&t.ID, &t.ProjectID, &t.ChannelID, &t.Title, &t.Description, &t.Requirement, &t.Kind,
		&t.AssigneeMemberID, &t.Status, &t.Revision, &t.ActiveAttemptID,
		&t.CompletedAttemptID, maybeWhen(&t.CompletedAt),
		maybeWhen(&t.CancelledAt), &t.CancelReason, when(&t.CreatedAt), &t.PauseState, jsonInto(&t.RepositoryIDs), &t.OriginMessageID)
	return
}

func (r repository) Tasks(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Task], error) {
	query, args := taskViewSelect, []any{nowUTC(), s.ProjectID, s.ChannelID}
	return readPage(r, scanTask, q, func(t domain.Task) []string { return timeKey(t.CreatedAt, t.ID) }, query, "t.created_at, t.id", args...)
}

func (r repository) SubareaPreviews(s domain.Scope, ids []domain.ID) (map[domain.ID]*domain.SubareaPreview, error) {
	type entry struct {
		id, sender domain.ID
		excerpt    string
		at         time.Time
	}
	rows, err := readList(r, func(row scanner) (e entry, err error) {
		err = row.Scan(&e.id, &e.sender, &e.excerpt, when(&e.at))
		return
	}, `SELECT m.subarea_id,m.sender_id,substr(m.content,1,120),m.created_at
		FROM json_each(?) area CROSS JOIN messages m ON m.sequence IN (
			SELECT sequence FROM messages WHERE project_id=? AND channel_id=? AND subarea_id=area.value
				AND background=0 AND source_kind IN ('member','local_user_chat')
			ORDER BY sequence DESC LIMIT 6)
		ORDER BY m.sequence DESC`, jsonArray(ids), s.ProjectID, s.ChannelID)
	if err != nil {
		return nil, err
	}
	previews := make(map[domain.ID]*domain.SubareaPreview)
	for _, e := range rows {
		p := previews[e.id]
		if p == nil {
			p = &domain.SubareaPreview{SenderID: e.sender, Excerpt: e.excerpt, CreatedAt: e.at}
			previews[e.id] = p
		}
		if !slices.Contains(p.RecentSenders, e.sender) {
			p.RecentSenders = append(p.RecentSenders, e.sender)
		}
	}
	return previews, nil
}

func (r repository) ActiveTasks(s domain.Scope) ([]domain.Task, error) {
	query, args := taskSelect+` AND (t.status IN ('open','handover_pending') OR EXISTS(
		SELECT 1 FROM turns run
		WHERE run.project_id=t.project_id AND run.channel_id=t.channel_id AND run.state IN `+activeRunStates+`
		AND run.task_id=t.id))`, []any{s.ProjectID, s.ChannelID}
	return readList(r, scanTask, query, args...)
}

func (r repository) TasksByAssignee(s domain.Scope, id domain.ID) ([]domain.Task, error) {
	query, args := taskSelect+` AND t.assignee_member_id=?`, []any{s.ProjectID, s.ChannelID, id}
	return readList(r, scanTask, query+` ORDER BY t.created_at DESC,t.id DESC`, args...)
}

func (r repository) Task(s domain.Scope, id domain.ID) (domain.TaskDetails, error) {
	query, args := taskSelect+` AND t.id=?`, []any{s.ProjectID, s.ChannelID, id}
	task, err := readOne(r, scanTask, query, args...)
	out := domain.TaskDetails{Task: task}
	if err != nil {
		return out, err
	}
	mandate, err := readOne(r, scanMandate, mandateSelect+` WHERE project_id=? AND channel_id=? AND task_id=?
		AND status='active' ORDER BY authority_generation DESC LIMIT 1`, s.ProjectID, s.ChannelID, id)
	if err == nil {
		out.Mandate = &mandate
	} else if !errors.Is(err, domain.NotFound) {
		return out, err
	}
	assignment, err := readOne(r, scanAssignment, `SELECT id,project_id,channel_id,task_id,COALESCE(mandate_id,''),worker_member_id,
		status,created_at,ended_at FROM assignments WHERE project_id=? AND channel_id=? AND task_id=? AND status='active'`,
		s.ProjectID, s.ChannelID, id)
	if err == nil {
		out.Assignment = &assignment
	} else if !errors.Is(err, domain.NotFound) {
		return out, err
	}
	out.Impacts, err = readList(r, scanImpact, `SELECT id,input_id,task_id,task_revision,kind,ref_id,COALESCE(notice_message_id,''),
		created_at FROM task_constraint_impacts WHERE project_id=? AND channel_id=? AND task_id=?
		ORDER BY created_at,id`, s.ProjectID, s.ChannelID, id)
	return out, err
}

func (r repository) SaveTask(t domain.Task) error {
	return r.change(`INSERT INTO tasks(id,project_id,channel_id,title,description,requirement,kind,
		assignee_member_id,status,revision,active_attempt_id,completed_attempt_id,completed_at,cancelled_at,cancel_reason,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET title=excluded.title,description=excluded.description,
		requirement=excluded.requirement,kind=excluded.kind,
		assignee_member_id=excluded.assignee_member_id,status=excluded.status,revision=excluded.revision,
		active_attempt_id=excluded.active_attempt_id,completed_attempt_id=excluded.completed_attempt_id,completed_at=excluded.completed_at,
		cancelled_at=excluded.cancelled_at,cancel_reason=excluded.cancel_reason WHERE project_id=excluded.project_id
		AND channel_id=excluded.channel_id AND excluded.revision>=revision AND status NOT IN ('completed','cancelled')`,
		domain.PreconditionFailed, t.ID, t.ProjectID, t.ChannelID, t.Title, t.Description, t.Requirement, t.Kind,
		nullZero(t.AssigneeMemberID), t.Status, t.Revision, nullZero(t.ActiveAttemptID), nullZero(t.CompletedAttemptID), optionalTime(t.CompletedAt), optionalTime(t.CancelledAt),
		t.CancelReason, stamp(t.CreatedAt))
}

func (r repository) TaskTextOrigin(s domain.Scope, id domain.ID) (domain.TaskTextOrigin, error) {
	return readOne(r, func(row scanner) (origin domain.TaskTextOrigin, err error) {
		err = row.Scan(&origin.AuthorityKind, &origin.MessageID, &origin.ApprovedDraft,
			jsonInto(&origin.TaskTextSources))
		return
	}, `SELECT m.authority_kind,COALESCE(d.source_message_id,m.origin_message_id,''),COALESCE(d.task_id=m.task_id,0),
		COALESCE(a.payload_json,'{}')
		FROM mandates m
		LEFT JOIN decisions d ON d.answer_reply_message_id=m.origin_message_id AND d.project_id=m.project_id
			AND d.channel_id=m.channel_id AND d.kind='clarification'
			AND d.status='answered' AND d.answer_actor_id='user' AND d.question_json->>'action'='choose_owner'
			AND (d.task_id=m.task_id OR (d.task_id IS NULL AND d.author_member_id='user'))
		LEFT JOIN audit_events a ON a.entity_type='message' AND a.entity_id=COALESCE(d.source_message_id,m.origin_message_id)
			AND a.project_id=m.project_id AND a.channel_id=m.channel_id AND a.event_type=? AND a.actor_id='platform'
		WHERE m.project_id=? AND m.channel_id=? AND m.task_id=? AND m.authority_generation=1`,
		domain.TaskTextSourcesEvent, s.ProjectID, s.ChannelID, id)
}

func (r repository) TaskTextSources(s domain.Scope, message domain.ID) (domain.TaskTextSources, error) {
	return readOne(r, func(row scanner) (sources domain.TaskTextSources, err error) {
		err = row.Scan(jsonInto(&sources))
		return
	}, `SELECT a.payload_json FROM audit_events a
		JOIN messages m ON m.id=a.entity_id AND m.project_id=a.project_id AND m.channel_id=a.channel_id
		WHERE a.entity_type='message' AND a.entity_id=? AND a.project_id=? AND a.channel_id=?
		AND a.event_type=? AND a.actor_id=? ORDER BY a.seq LIMIT 1`,
		message, s.ProjectID, s.ChannelID, domain.TaskTextSourcesEvent, domain.Platform)
}

const mandateSelect = `SELECT id,project_id,channel_id,task_id,task_revision_at_admission,authority_generation,
	authority_kind,CAST(policy_revision AS INTEGER),COALESCE(origin_message_id,''),objective,description,requirement,
	COALESCE(assignee_member_id,''),status,revoked_at,revoke_reason,created_at FROM mandates`

func scanMandate(s scanner) (m domain.Mandate, err error) {
	err = s.Scan(&m.ID, &m.ProjectID, &m.ChannelID, &m.TaskID, &m.TaskRevision, &m.AuthorityGeneration, &m.AuthorityKind,
		&m.PolicyRevision, &m.OriginMessageID, &m.Objective, &m.Description, &m.Requirement, &m.AssigneeMemberID,
		&m.Status, maybeWhen(&m.RevokedAt), &m.RevokeReason, when(&m.CreatedAt))
	return
}

func (r repository) InsertMandate(m domain.Mandate) error {
	return r.exec(`INSERT INTO mandates(id,project_id,channel_id,task_id,task_revision_at_admission,authority_generation,
		authority_kind,policy_revision,origin_message_id,objective,description,requirement,assignee_member_id,
		status,revoked_at,revoked_by,revoke_reason,created_at)
		VALUES(?,?,?,?,?,?,?,
		CAST(? AS TEXT),?,?,?,?,?,?,?,CASE WHEN ?='revoked' THEN 'user' END,?,?)`,
		m.ID, m.ProjectID, m.ChannelID, m.TaskID, m.TaskRevision, m.AuthorityGeneration, m.AuthorityKind,
		m.PolicyRevision, nullZero(m.OriginMessageID), m.Objective, m.Description, m.Requirement, nullZero(m.AssigneeMemberID),
		m.Status, optionalTime(m.RevokedAt), m.Status, m.RevokeReason, stamp(m.CreatedAt))
}

func (r repository) EndMandate(s domain.Scope, id domain.ID, status domain.MandateStatus, reason string, at time.Time) error {
	query, args := `UPDATE mandates SET status=?,revoke_reason=?,revoked_at=CASE WHEN ?='revoked' THEN ? END,
		revoked_by=CASE WHEN ?='revoked' THEN 'user' END WHERE id=? AND project_id=? AND channel_id=? AND status='active' AND ?<>'active'`, []any{status, reason, status, stamp(at), status, id, s.ProjectID, s.ChannelID, status}
	return r.change(query, domain.PreconditionFailed, args...)
}

func scanAssignment(s scanner) (a domain.Assignment, err error) {
	err = s.Scan(&a.ID, &a.ProjectID, &a.ChannelID, &a.TaskID, &a.MandateID, &a.MemberID, &a.Status, when(&a.CreatedAt), maybeWhen(&a.EndedAt))
	return
}

func (r repository) SaveAssignment(a domain.Assignment) error {
	return r.change(`INSERT INTO assignments(id,project_id,channel_id,task_id,mandate_id,worker_member_id,status,created_at,ended_at)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,ended_at=excluded.ended_at
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id AND task_id=excluded.task_id
		AND worker_member_id=excluded.worker_member_id AND status='active'`, domain.PreconditionFailed,
		a.ID, a.ProjectID, a.ChannelID, a.TaskID, nullZero(a.MandateID), a.MemberID, a.Status, stamp(a.CreatedAt), optionalTime(a.EndedAt))
}

const attemptColumns = `a.id,a.project_id,a.channel_id,a.task_id,a.task_revision,COALESCE(a.assignment_id,''),a.actor_id,COALESCE(a.turn_id,''),
	a.state,a.cancel_requested_at,COALESCE(a.worktree_path,''),COALESCE(a.worktree_base_commit,''),COALESCE(a.worktree_state,''),a.created_at,a.updated_at,` + attemptRepositoryTrees + "," + worktreeSyncColumn

func scanAttempt(s scanner) (domain.Attempt, error) {
	var values attemptFields
	err := s.Scan(values.targets()...)
	return values.attempt(), err
}

type attemptFields struct {
	value domain.Attempt
	tree  domain.Worktree
}

func (f *attemptFields) targets() []any {
	a := &f.value
	return []any{&a.ID, &a.ProjectID, &a.ChannelID, &a.TaskID, &a.TaskRevision, &a.AssignmentID, &a.ActorID, &a.TurnID,
		&a.State, maybeWhen(&a.CancelRequestedAt), &f.tree.Path, &f.tree.BaseCommit, &f.tree.State, when(&a.CreatedAt), when(&a.UpdatedAt), jsonInto(&a.RepositoryWorktrees), jsonInto(&a.WorktreeSyncs)}
}

func (f *attemptFields) attempt() domain.Attempt {
	if f.tree.State != "" {
		f.value.Worktree = &f.tree
	}
	return f.value
}

func (r repository) Attempts(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.Attempt], error) {
	query, args := `SELECT `+attemptColumns+` FROM attempts a WHERE a.project_id=? AND a.channel_id=? AND a.task_id=?`, []any{s.ProjectID, s.ChannelID, task}
	return readPage(r, scanAttempt, q, func(a domain.Attempt) []string { return timeKey(a.CreatedAt, a.ID) }, query, "a.created_at, a.id", args...)
}

func (r repository) Attempt(project, id domain.ID) (domain.Attempt, error) {
	return readOne(r, scanAttempt, `SELECT `+attemptColumns+` FROM attempts a WHERE a.project_id=? AND a.id=?`, project, id)
}

func (r repository) TurnAttempt(turn domain.ID) (domain.Attempt, error) {
	return readOne(r, scanAttempt, `SELECT `+attemptColumns+` FROM attempts a WHERE a.turn_id=? ORDER BY a.created_at DESC,a.id DESC LIMIT 1`, turn)
}

func (r repository) UnknownAttempts(s domain.Scope, q domain.PageQuery) (domain.Page[domain.UnknownAttempt], error) {
	query := `WITH unknown_runs(id,project_id,channel_id,task_id,task_revision,assignment_id,actor_id,turn_id,state,
		cancel_requested_at,worktree_path,worktree_base_commit,worktree_state,created_at,updated_at,repository_trees,worktree_syncs,
		external_pid,external_pgid,external_process_started_at,external_boot_id) AS (
		SELECT ` + attemptColumns + `, COALESCE(t.external_pid,0), COALESCE(t.external_pgid,0),
		COALESCE(t.external_process_started_at,''), COALESCE(t.external_boot_id,'')
		FROM attempts a LEFT JOIN turns t ON t.id=a.turn_id WHERE a.state IN ('unknown','cancel_requested')
		UNION ALL
		SELECT t.id,t.project_id,t.channel_id,'',0,'',t.member_id,t.id,t.state,t.cancel_requested_at,
		'','','',t.created_at,t.updated_at,NULL,NULL,t.external_pid,t.external_pgid,t.external_process_started_at,t.external_boot_id
		FROM turns t WHERE t.state IN ('unknown','cancel_requested') AND NOT EXISTS(SELECT 1 FROM attempts a WHERE a.turn_id=t.id)
		) SELECT id,project_id,channel_id,task_id,task_revision,assignment_id,actor_id,turn_id,state,
		cancel_requested_at,worktree_path,worktree_base_commit,worktree_state,created_at,updated_at,repository_trees,worktree_syncs,external_pid,external_pgid,
		external_process_started_at,external_boot_id,
		COALESCE((SELECT d.message_id FROM turns t JOIN deliveries d ON d.id=t.delivery_id
			WHERE t.id=u.turn_id AND t.project_id=u.project_id AND t.channel_id=u.channel_id
			AND t.member_id=u.actor_id AND t.state=u.state AND COALESCE(t.task_id,'')=u.task_id
			AND d.project_id=t.project_id AND d.channel_id=t.channel_id AND d.recipient_member_id=t.member_id),'')
		FROM unknown_runs u WHERE 1=1`
	args := []any{}
	query, args = optionalFilter(query, "project_id", s.ProjectID, args)
	query, args = optionalFilter(query, "channel_id", s.ChannelID, args)

	return readPage(r, func(row scanner) (out domain.UnknownAttempt, err error) {
		var fields attemptFields
		err = row.Scan(append(fields.targets(), &out.Process.PID, &out.Process.PGID, &out.Process.StartedAt, &out.Process.BootID, &out.TriggerMessageID)...)
		out.Attempt = fields.attempt()
		return
	}, q, func(a domain.UnknownAttempt) []string { return timeKey(a.CreatedAt, a.ID) }, query, "created_at, id", args...)
}

func (r repository) SaveAttempt(a domain.Attempt) error {
	var path, base, state any
	if a.Worktree != nil {
		path, base, state = a.Worktree.Path, a.Worktree.BaseCommit, a.Worktree.State
	}
	return r.change(`INSERT INTO attempts(id,project_id,channel_id,task_id,task_revision,assignment_id,actor_id,turn_id,state,
		cancel_requested_at,worktree_path,worktree_base_commit,worktree_state,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state,turn_id=excluded.turn_id,cancel_requested_at=COALESCE(cancel_requested_at,excluded.cancel_requested_at),
		worktree_path=excluded.worktree_path,worktree_base_commit=excluded.worktree_base_commit,
		worktree_state=excluded.worktree_state,updated_at=excluded.updated_at WHERE project_id=excluded.project_id
		AND channel_id=excluded.channel_id AND task_id=excluded.task_id AND task_revision=excluded.task_revision
		AND (turn_id IS NULL OR turn_id=excluded.turn_id) AND (state IN `+activeRunStates+` OR state=excluded.state)
		AND (worktree_state IS NULL OR (worktree_path=excluded.worktree_path AND worktree_base_commit=excluded.worktree_base_commit
		AND (worktree_state='active' OR excluded.worktree_state='released')))
		AND (excluded.worktree_state IS NOT 'released' OR excluded.state NOT IN `+activeRunStates+`)`, domain.PreconditionFailed,
		a.ID, a.ProjectID, a.ChannelID, a.TaskID, a.TaskRevision, nullZero(a.AssignmentID), a.ActorID, nullZero(a.TurnID), a.State,
		optionalTime(a.CancelRequestedAt), path, base, state, stamp(a.CreatedAt), stamp(a.UpdatedAt))
}

func (r repository) RequeueUnstartedAttempt(a domain.Attempt, at time.Time) error {
	return r.change(`UPDATE attempts SET turn_id=NULL,updated_at=?
		WHERE id=? AND project_id=? AND channel_id=? AND turn_id=? AND state='starting' AND actor_id='user'
		AND EXISTS(SELECT 1 FROM turns WHERE id=attempts.turn_id AND state='not_started')`,
		domain.PreconditionFailed, stamp(at), a.ID, a.ProjectID, a.ChannelID, a.TurnID)
}

const workInputSelect = `SELECT id,project_id,channel_id,content,after_constraint,task_id,task_revision,assignment_id,
	mandate_id,worker_member_id,COALESCE(source_message_id,''),before_revision,before_constraint,after_revision,status,created_at
	FROM task_work_inputs WHERE project_id=? AND channel_id=? AND task_id=?`

func (r repository) WorkInputs(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.TaskWorkInput], error) {
	query, args := workInputSelect, []any{s.ProjectID, s.ChannelID, task}
	return readPage(r, func(row scanner) (w domain.TaskWorkInput, err error) {
		err = row.Scan(&w.ID, &w.ProjectID, &w.ChannelID, &w.Content, &w.Constraint, &w.TaskID, &w.TaskRevision, &w.AssignmentID,
			&w.MandateID, &w.WorkerMemberID, &w.SourceMessageID, &w.BeforeRevision, &w.BeforeConstraint, &w.AfterRevision, &w.Status, when(&w.CreatedAt))
		return
	}, q, func(w domain.TaskWorkInput) []string { return timeKey(w.CreatedAt, w.ID) }, query, "created_at, id", args...)
}

func (r repository) InsertWorkInput(w domain.TaskWorkInput) error {
	return r.exec(`INSERT INTO task_work_inputs(id,source_id,source_message_id,project_id,channel_id,content,after_constraint,
		task_id,task_revision,assignment_id,mandate_id,worker_member_id,before_revision,before_constraint,after_revision,status,created_at)
		VALUES(?,COALESCE(?,?),?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, w.ID, nullZero(w.SourceMessageID), w.ID, nullZero(w.SourceMessageID),
		w.ProjectID, w.ChannelID, w.Content, w.Constraint, w.TaskID, w.TaskRevision, w.AssignmentID, w.MandateID, w.WorkerMemberID,
		w.BeforeRevision, w.BeforeConstraint, w.AfterRevision, w.Status, stamp(w.CreatedAt))
}

func scanImpact(row scanner) (x domain.ConstraintImpact, err error) {
	err = row.Scan(&x.ID, &x.InputID, &x.TaskID, &x.TaskRevision, &x.Kind, &x.RefID, &x.NoticeMessageID, when(&x.CreatedAt))
	return
}

func (r repository) InsertConstraintImpact(s domain.Scope, x domain.ConstraintImpact) error {
	return r.exec(`INSERT INTO task_constraint_impacts(id,input_id,project_id,channel_id,task_id,task_revision,
		kind,ref_id,notice_message_id,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		x.ID, x.InputID, s.ProjectID, s.ChannelID, x.TaskID, x.TaskRevision, x.Kind, x.RefID, nullZero(x.NoticeMessageID), stamp(x.CreatedAt))
}

func (r repository) ConsumeWorkInput(scope domain.Scope, inputID, turnID, attemptID domain.ID, at time.Time) error {
	if err := r.change(`UPDATE task_work_inputs SET status='consumed',consumed_turn_id=?,consumed_attempt_id=?,consumed_at=?
		WHERE id=? AND project_id=? AND channel_id=? AND status='pending'
		AND EXISTS(SELECT 1 FROM attempts a JOIN turns t ON t.id=a.turn_id
			WHERE a.id=? AND t.id=? AND a.state='running' AND t.state='running' AND t.accepted_at IS NOT NULL
			AND a.project_id=task_work_inputs.project_id AND a.channel_id=task_work_inputs.channel_id
			AND a.task_id=task_work_inputs.task_id AND a.task_revision=task_work_inputs.task_revision
			AND a.assignment_id=task_work_inputs.assignment_id AND t.member_id=task_work_inputs.worker_member_id
			AND t.task_id=a.task_id AND EXISTS(SELECT 1 FROM assignments g JOIN mandates m ON m.id=g.mandate_id
				WHERE g.id=a.assignment_id AND g.status='active' AND m.status='active' AND m.id=task_work_inputs.mandate_id))`, domain.PreconditionFailed,
		turnID, attemptID, stamp(at), inputID, scope.ProjectID, scope.ChannelID, attemptID, turnID); err != nil {
		return err
	}
	return r.exec(`UPDATE wakeups AS w SET state='suppressed',updated_at=?
		FROM task_work_inputs i
		JOIN deliveries d ON (d.project_id,d.channel_id,d.message_id,d.recipient_member_id)=
			(i.project_id,i.channel_id,i.source_message_id,i.worker_member_id) AND d.task_input=1
		WHERE i.id=? AND i.project_id=? AND i.channel_id=?
		AND (w.delivery_id,w.project_id,w.channel_id,w.member_id,w.task_id,w.assignment_id)=
			(d.id,i.project_id,i.channel_id,i.worker_member_id,i.task_id,i.assignment_id)
		AND w.reason='task_input' AND w.state='pending' AND w.attempt_id IS NULL`,
		stamp(at), inputID, scope.ProjectID, scope.ChannelID)
}
