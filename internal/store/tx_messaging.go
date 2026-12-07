package store

import (
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const threadSelect = `SELECT id, project_id, channel_id, topic_key, title, issue_id, status,
	COALESCE(origin_message_id,''), created_at FROM threads WHERE project_id=? AND channel_id=?`

func scanThread(s scanner) (t domain.Thread, err error) {
	err = s.Scan(&t.ID, &t.ProjectID, &t.ChannelID, &t.TopicKey, &t.Title, &t.IssueID,
		&t.Status, &t.OriginMessageID, when(&t.CreatedAt))
	return
}

func (r repository) Threads(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Thread], error) {
	query, args := scopedRead(threadSelect, s, "id", s.ProjectID, s.ChannelID)
	return readPage(r, scanThread, q, func(t domain.Thread) []string { return []string{t.TopicKey, string(t.ID)} },
		query, "topic_key, id", args...)
}

func (r repository) Thread(s domain.Scope, id domain.ID) (domain.Thread, error) {
	query, args := scopedRead(threadSelect+` AND id=?`, s, "id", s.ProjectID, s.ChannelID, id)
	return readOne(r, scanThread, query, args...)
}

func (r repository) ThreadByKey(s domain.Scope, key string) (domain.Thread, error) {
	query, args := scopedRead(threadSelect+` AND topic_key=?`, s, "id", s.ProjectID, s.ChannelID, key)
	return readOne(r, scanThread, query, args...)
}

func (r repository) SaveThread(t domain.Thread) error {
	err := r.change(`INSERT INTO threads(id,project_id,channel_id,topic_key,title,issue_id,status,origin_message_id,created_at)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET topic_key=excluded.topic_key,title=excluded.title,
		issue_id=excluded.issue_id,status=excluded.status WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id`,
		domain.NotFound, t.ID, t.ProjectID, t.ChannelID, t.TopicKey, t.Title, t.IssueID, t.Status, nullZero(t.OriginMessageID), stamp(t.CreatedAt))
	if err == nil {
		*r.searchDirty = true
	}
	return err
}

const threadFactScope = `f.project_id=?1 AND f.channel_id=?2 AND f.thread_id=?3 AND f.task_id=?4`

const threadFactSource = `JOIN messages m ON m.sequence=f.source_sequence AND m.project_id=f.project_id AND m.channel_id=f.channel_id
	AND (f.source_message_id IS NULL OR m.id=f.source_message_id)`

func (r repository) ThreadState(s domain.Scope, task domain.ID) ([]domain.ThreadFact, error) {
	return r.currentThreadFacts(s, task, "f.content", ` WHERE `+effectiveThread+`=?3`)
}

func (r repository) DirectoryConstraintSources(s domain.Scope, task domain.ID) ([]domain.ThreadFact, error) {
	return r.currentThreadFacts(s, task, "''", " WHERE f.kind='constraint'")
}

func (r repository) currentThreadFacts(s domain.Scope, task domain.ID, textField, filter string) ([]domain.ThreadFact, error) {
	return readList(r, func(row scanner) (f domain.ThreadFact, err error) {
		err = row.Scan(&f.ProjectID, &f.ChannelID, &f.ThreadID, &f.TaskID, &f.TaskRevision, &f.Revision, &f.Kind, &f.Content,
			&f.SourceMessageID, &f.SourceSequence, &f.CoveredThroughMessageID, &f.CoveredThroughSequence, when(&f.ConfirmedAt), &f.Slot)
		return
	}, `WITH current_version(task_revision) AS MATERIALIZED (
		SELECT 0 WHERE ?4=''
		UNION ALL
		SELECT t.revision FROM tasks t JOIN task_thread_links l ON l.task_id=t.id AND l.project_id=t.project_id AND l.channel_id=t.channel_id
		WHERE t.project_id=?1 AND t.channel_id=?2 AND l.thread_id=?3 AND t.id=?4
	), heads AS MATERIALIZED (
		SELECT f.task_revision,f.revision,f.slot,f.kind FROM thread_state_revisions f INDEXED BY idx_thread_state_head
		WHERE `+threadFactScope+` AND f.is_head=1 AND f.task_revision<=(SELECT task_revision FROM current_version)
	), active_constraints AS MATERIALIZED (
		SELECT COALESCE(MAX(revision) FILTER (WHERE slot=1 AND kind='constraint'),0) AS replacement,
			MAX(revision) FILTER (WHERE slot=4 AND kind='constraint' AND task_revision<=1) AS initial_addition
		FROM heads
		HAVING MAX(task_revision) FILTER (WHERE kind='constraint')=(SELECT task_revision FROM current_version)
	), latest_slots AS (
		SELECT task_revision,revision,kind,ROW_NUMBER() OVER (PARTITION BY slot ORDER BY task_revision DESC) AS position
		FROM heads WHERE slot<>4 OR kind<>'constraint'
	), current_facts AS MATERIALIZED (
		SELECT task_revision,revision FROM latest_slots WHERE position=1
		AND (kind<>'constraint' OR EXISTS(SELECT 1 FROM active_constraints))
		UNION ALL
		SELECT task_revision,revision FROM heads WHERE slot=4 AND kind='constraint' AND task_revision>1
		AND revision>(SELECT replacement FROM active_constraints)
		UNION ALL
		SELECT f.task_revision,f.revision FROM active_constraints b CROSS JOIN thread_state_revisions f ON `+threadFactScope+`
		AND f.task_revision=CASE WHEN ?4='' THEN 0 ELSE 1 END AND f.revision>b.replacement AND f.revision<=b.initial_addition
		WHERE f.slot=4 AND f.kind='constraint'
	)
	SELECT f.project_id,f.channel_id,f.thread_id,f.task_id,(SELECT task_revision FROM current_version),f.revision,f.kind,`+textField+`,COALESCE(f.source_message_id,''),
		f.source_sequence,COALESCE(f.covered_through_message_id,''),COALESCE(f.covered_through_sequence,0),f.confirmed_at,f.slot
	FROM current_facts k CROSS JOIN thread_state_revisions f ON `+threadFactScope+` AND f.task_revision=k.task_revision AND f.revision=k.revision
	`+threadFactSource+filter+` ORDER BY f.revision DESC`,
		s.ProjectID, s.ChannelID, s.ThreadID, task)
}

func (r repository) TaskFactHead(s domain.Scope, task domain.ID) (domain.TaskFactHead, error) {
	return readOne(r, func(row scanner) (h domain.TaskFactHead, err error) {
		err = row.Scan(&h.TaskRevision, &h.Revision, &h.ConstraintRevision, &h.Constraint)
		return
	}, `WITH latest AS MATERIALIZED (
		SELECT f.task_revision,f.revision,f.kind,f.is_head FROM thread_state_revisions f WHERE `+threadFactScope+`
		ORDER BY f.task_revision DESC,f.revision DESC LIMIT 1
	), prior_constraint AS MATERIALIZED (
		SELECT f.revision,CASE WHEN `+effectiveThread+`=?3 THEN f.content END AS content
		FROM thread_state_revisions f `+threadFactSource+`
		WHERE `+threadFactScope+` AND f.kind='constraint' AND (f.slot=1 OR `+effectiveThread+`=?3)
		ORDER BY f.task_revision DESC,f.revision DESC LIMIT 1
	)
	SELECT COALESCE((SELECT task_revision FROM latest WHERE kind='constraint' AND is_head=1),0),COALESCE((SELECT revision FROM latest),0),
		COALESCE((SELECT revision FROM prior_constraint WHERE content IS NOT NULL),0),COALESCE((SELECT content FROM prior_constraint),'')`,
		s.ProjectID, s.ChannelID, s.ThreadID, task)
}

func (r repository) InsertThreadFact(f domain.ThreadFact) error {
	if f.TaskID == "" && f.Revision > 0 {
		err := r.tx.QueryRowContext(r.ctx, `SELECT MAX(?5,COALESCE((SELECT f.revision FROM thread_state_revisions f
			WHERE `+threadFactScope+` AND f.task_revision=0 ORDER BY f.revision DESC LIMIT 1),0)+1)`,
			f.ProjectID, f.ChannelID, f.ThreadID, f.TaskID, f.Revision).Scan(&f.Revision)
		if err != nil {
			return dbError(err)
		}
	}
	if err := r.exec(`UPDATE thread_state_revisions SET is_head=0
		WHERE project_id=? AND channel_id=? AND thread_id=? AND task_id=? AND task_revision=? AND slot=? AND is_head=1 AND revision<?`,
		f.ProjectID, f.ChannelID, f.ThreadID, f.TaskID, f.TaskRevision, f.Slot, f.Revision); err != nil {
		return err
	}
	return r.change(`INSERT INTO thread_state_revisions(project_id,channel_id,thread_id,task_id,task_revision,revision,is_head,slot,
		kind,content,source_id,source_message_id,source_sequence,confirmed_at,covered_through_message_id,covered_through_sequence,
		confirmed_at_correction_tip)
		SELECT ?,?,?, ?,?,?,1,?, ?,?,m.id,?,?,?, ?,?,
		COALESCE((SELECT MAX(sequence) FROM thread_corrections c WHERE c.project_id=m.project_id AND c.channel_id=m.channel_id),0)
		FROM messages m WHERE m.sequence=? AND m.project_id=? AND m.channel_id=? AND (? IS NULL OR m.id=?)
		AND (? IS NULL OR EXISTS(SELECT 1 FROM messages covered WHERE covered.sequence=? AND covered.id=?
		AND covered.project_id=m.project_id AND covered.channel_id=m.channel_id AND covered.thread_id=?))`,
		domain.Invalid, f.ProjectID, f.ChannelID, f.ThreadID, f.TaskID, f.TaskRevision, f.Revision, f.Slot, f.Kind, f.Content,
		nullZero(f.SourceMessageID), f.SourceSequence, stamp(f.ConfirmedAt), nullZero(f.CoveredThroughMessageID),
		nullZero(f.CoveredThroughSequence), f.SourceSequence, f.ProjectID, f.ChannelID, nullZero(f.SourceMessageID), f.SourceMessageID,
		nullZero(f.CoveredThroughSequence), f.CoveredThroughSequence, f.CoveredThroughMessageID, f.ThreadID)
}

const effectiveThread = `COALESCE((SELECT c.effective_thread_id FROM thread_corrections c
	WHERE c.project_id=m.project_id AND c.channel_id=m.channel_id AND c.target_message_id=m.id
	AND c.previous_thread_id<>c.effective_thread_id ORDER BY c.sequence DESC LIMIT 1),m.thread_id)`

const messageColumns = `m.id,m.sequence,m.project_id,m.channel_id,m.thread_id,m.sender_id,m.source_kind,m.content,
	COALESCE(m.reply_to_message_id,''),m.quote_excerpt,m.quoted_source_kind,` + effectiveThread + `,m.created_at,
    COALESCE((SELECT a.payload_json->'route' FROM audit_events a INDEXED BY idx_audit_events_entity
        WHERE a.entity_type='message_route' AND a.entity_id=m.id AND a.project_id=m.project_id
          AND a.channel_id=m.channel_id AND a.event_type='chat_route_receipt' ORDER BY a.seq DESC LIMIT 1),'null')`

const messageSelect = `SELECT ` + messageColumns + ` FROM messages m`

func scanMessage(s scanner) (m domain.Message, err error) {
	err = s.Scan(&m.ID, &m.Sequence, &m.ProjectID, &m.ChannelID, &m.ThreadID, &m.SenderID, &m.SourceKind, &m.Content,
		&m.ReplyToMessageID, &m.QuoteExcerpt, &m.QuotedSourceKind, &m.EffectiveThreadID, when(&m.CreatedAt), jsonInto(&m.Route))
	return
}

func (r repository) Message(s domain.Scope, id domain.ID) (domain.Message, error) {
	query, args := scopedRead(messageSelect+` WHERE m.project_id=? AND m.channel_id=? AND m.id=?`, s, effectiveThread, s.ProjectID, s.ChannelID, id)
	return readOne(r, scanMessage, query, args...)
}

func (r repository) History(s domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	query, args, err := historyStatement(s, q)
	if err != nil {
		return domain.Page[domain.Message]{}, err
	}
	if q.Text != "" {
		if err := r.syncSearchIndex(); err != nil {
			return domain.Page[domain.Message]{}, err
		}
	}
	n := limit(q.Limit)
	items, err := readList(r, scanMessage, query, args...)
	page := domain.Page[domain.Message]{Items: items}
	if len(items) > n {
		page.Items = items[:n]
		page.NextCursor = strconv.FormatInt(items[n-1].Sequence, 10)
	}
	return page, err
}

func historyStatement(s domain.Scope, q domain.HistoryQuery) (string, []any, error) {
	table, match := historySearchMatch(s, q)
	from, sequence := ` FROM messages m`, `m.sequence`
	if table != "" {
		sequence = table + ".rowid"
		from = ` FROM ` + table + ` CROSS JOIN messages m ON m.sequence=` + sequence
	}
	query := `SELECT ` + messageColumns + from + ` WHERE m.project_id=? AND m.channel_id=?`
	args := []any{s.ProjectID, s.ChannelID}
	if table != "" {
		query += ` AND ` + table + ` MATCH ?`
		args = append(args, match)
	}
	if s.ThreadID != "" {
		query += ` AND (m.thread_id=? OR m.id IN (SELECT target_message_id FROM thread_corrections
			WHERE project_id=? AND channel_id=? AND effective_thread_id=? AND previous_thread_id<>effective_thread_id))
			AND ` + effectiveThread + `=?`
		args = append(args, s.ThreadID, s.ProjectID, s.ChannelID, s.ThreadID, s.ThreadID)
	}
	if len(q.SourceKinds) != 0 {
		query += ` AND m.source_kind IN (` + placeholders(len(q.SourceKinds)) + `)`
		for _, kind := range q.SourceKinds {
			args = append(args, kind)
		}
	}
	query, args = optionalFilter(query, "m.id", q.MessageID, args)
	if q.Text != "" {
		query += ` AND instr(lower(m.content),lower(?))>0`
		args = append(args, q.Text)
	}
	if q.Before != "" {
		before, err := strconv.ParseInt(q.Before, 10, 64)
		if err != nil || before <= 0 {
			return "", nil, domain.Invalid
		}
		query += ` AND ` + sequence + `<?`
		args = append(args, before)
	}
	order := " DESC"
	if q.AfterSequence > 0 {
		query += ` AND ` + sequence + `>?`
		args = append(args, q.AfterSequence)
		order = " ASC"
	}
	return query + ` ORDER BY ` + sequence + order + ` LIMIT ?`, append(args, limit(q.Limit)+1), nil
}

func historySearchMatch(s domain.Scope, q domain.HistoryQuery) (table, match string) {
	if q.Text == "" || q.MessageID != "" {
		return "", ""
	}
	if phrase := trigramPhrase(q.Text); phrase != "" {
		return "search_message_trigram", "body : " + phrase + ` AND scope : "` + trigramScopeTerm(searchScopeHash(s.ProjectID, s.ChannelID)) + `"`
	}
	if term := shortSearchPhrase(q.Text); term != "" {
		return "search_message_short", term + " AND " + shortScopeTerm(searchScopeHash(s.ProjectID, s.ChannelID))
	}
	return "", ""
}

func (r repository) PreparationNotices(s domain.Scope, ids []domain.ID) ([]domain.PreparationNotice, error) {
	return readList(r, func(row scanner) (n domain.PreparationNotice, err error) {
		err = row.Scan(&n.MessageID, &n.EffectiveThreadID, &n.Title, &n.Description, &n.Acceptance)
		return
	}, `SELECT m.id,`+effectiveThread+`,a.objective,COALESCE(src.payload_json->>'preparation_description',''),a.acceptance
		FROM json_each(?) ids
		CROSS JOIN messages m ON m.id=ids.value AND m.project_id=? AND m.channel_id=? AND m.source_kind='member'
		JOIN deliveries d ON d.message_id=m.id AND d.project_id=m.project_id AND d.channel_id=m.channel_id
			AND d.thread_id=m.thread_id AND d.recipient_member_id=m.sender_id
		JOIN wakeups w ON w.delivery_id=d.id AND w.project_id=d.project_id AND w.channel_id=d.channel_id
			AND w.thread_id=d.thread_id AND w.member_id=d.recipient_member_id AND w.reason='authorized_work'
		JOIN mandates a ON a.task_id=w.task_id AND a.project_id=w.project_id AND a.channel_id=w.channel_id
			AND a.thread_id=w.thread_id AND a.origin_message_id=m.id AND a.assignee_member_id=w.member_id
			AND a.routing_reason='task_split' AND a.authority_generation=1 AND a.authority_kind=?
		LEFT JOIN audit_events src INDEXED BY idx_audit_events_entity ON src.entity_type='message' AND src.entity_id=m.id AND src.project_id=m.project_id
			AND src.channel_id=m.channel_id AND src.event_type=? AND src.actor_id=?`,
		jsonArray(ids), s.ProjectID, s.ChannelID, domain.PolicyAuthority, domain.TaskTextSourcesEvent, domain.Platform)
}

const workHoldSourcePrefix = "hold_work:"

func (r repository) InsertMessage(m domain.Message) (domain.Message, error) {
	var commandSourceID string
	if m.WorkHold {
		commandSourceID = workHoldSourcePrefix + string(m.ID)
	}
	err := r.tx.QueryRowContext(r.ctx, `INSERT INTO messages(sequence,id,project_id,channel_id,thread_id,sender_id,source_kind,
		command_source_id,content,reply_to_message_id,quote_excerpt,quoted_source_kind,created_at)
		VALUES((SELECT value+1 FROM sequence_high_water WHERE name='messages'),?,?,?,?,?,?,?,?,?,?,?,?) RETURNING sequence`,
		m.ID, m.ProjectID, m.ChannelID, m.ThreadID, m.SenderID, m.SourceKind, commandSourceID, m.Content, nullZero(m.ReplyToMessageID),
		m.QuoteExcerpt, m.QuotedSourceKind, stamp(m.CreatedAt)).Scan(&m.Sequence)
	m.EffectiveThreadID = m.ThreadID
	if err == nil {
		*r.searchDirty = true
	}
	return m, dbError(err)
}

func (r repository) InvestigationSourceBlocked(s domain.Scope, source domain.ID, trigger domain.Message) (bool, error) {
	return readOne(r, func(row scanner) (blocked bool, err error) {
		err = row.Scan(&blocked)
		return
	}, `SELECT EXISTS(SELECT 1 FROM messages m WHERE m.project_id=? AND m.channel_id=? AND m.sequence>?
		AND m.source_kind=? AND m.sender_id=? AND m.command_source_id=?||m.id
		AND `+effectiveThread+`=?)
		OR EXISTS(SELECT 1 FROM thread_corrections WHERE project_id=? AND channel_id=? AND target_message_id IN (?,?)
		AND previous_thread_id<>effective_thread_id)`,
		s.ProjectID, s.ChannelID, trigger.Sequence, domain.SourceUser, domain.LocalUser, workHoldSourcePrefix, s.ThreadID,
		s.ProjectID, s.ChannelID, source, trigger.ID)
}

func (r repository) InsertCorrection(c domain.ThreadCorrection, command domain.ID) (domain.ThreadCorrection, error) {
	err := r.tx.QueryRowContext(r.ctx, `INSERT INTO thread_corrections(sequence,id,project_id,channel_id,command_message_id,target_message_id,
		original_thread_id,previous_thread_id,effective_thread_id,question,created_at)
		SELECT (SELECT value+1 FROM sequence_high_water WHERE name='thread_corrections'),?,m.project_id,m.channel_id,?,m.id,m.thread_id,`+effectiveThread+`,?,'',?
		FROM messages m WHERE m.id=? AND m.project_id=? AND m.channel_id=?
		RETURNING sequence,previous_thread_id`, command, command, c.ThreadID, stamp(c.CreatedAt),
		c.MessageID, c.ProjectID, c.ChannelID).Scan(&c.ID, &c.PreviousThreadID)
	return c, dbError(err)
}

func (r repository) Delivery(s domain.Scope, id domain.ID) (domain.Delivery, error) {
	query, args := scopedRead(`SELECT id,project_id,channel_id,thread_id,message_id,recipient_member_id,state,error,created_at,acked_at
		FROM deliveries WHERE project_id=? AND channel_id=? AND id=?`, s, "thread_id", s.ProjectID, s.ChannelID, id)
	return readOne(r, func(row scanner) (d domain.Delivery, err error) {
		err = row.Scan(&d.ID, &d.ProjectID, &d.ChannelID, &d.ThreadID, &d.MessageID, &d.RecipientMemberID, &d.State, &d.Error,
			when(&d.CreatedAt), maybeWhen(&d.AckedAt))
		return
	}, query, args...)
}

func (r repository) InsertDelivery(d domain.Delivery) error {
	return r.exec(`INSERT INTO deliveries(id,project_id,channel_id,thread_id,message_id,recipient_member_id,state,error,created_at,acked_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, d.ID, d.ProjectID, d.ChannelID, d.ThreadID, d.MessageID, d.RecipientMemberID,
		d.State, d.Error, stamp(d.CreatedAt), optionalTime(d.AckedAt))
}

func (r repository) AcceptDelivery(id domain.ID, at time.Time) error {
	return r.change(`UPDATE deliveries SET state='accepted',acked_at=COALESCE(acked_at,?) WHERE id=? AND state IN ('queued','accepted')`,
		domain.PreconditionFailed, stamp(at), id)
}

const wakeupSelect = `SELECT id,project_id,channel_id,thread_id,delivery_id,member_id,COALESCE(task_id,''),
	COALESCE(assignment_id,''),COALESCE(attempt_id,''),use_worktree,worktree_base_commit,reason,state,created_at,updated_at FROM wakeups`

func scanWakeup(s scanner) (w domain.Wakeup, err error) {
	err = s.Scan(&w.ID, &w.ProjectID, &w.ChannelID, &w.ThreadID, &w.DeliveryID, &w.MemberID, &w.TaskID, &w.AssignmentID, &w.AttemptID,
		&w.UseWorktree, &w.BaseCommit, &w.Reason, &w.State, when(&w.CreatedAt), when(&w.UpdatedAt))
	return
}

func (r repository) Wakeup(id domain.ID) (domain.Wakeup, error) {
	return readOne(r, scanWakeup, wakeupSelect+` WHERE id=?`, id)
}

func (r repository) PendingAttemptWakeup(a domain.Attempt) (domain.Wakeup, error) {
	return readOne(r, scanWakeup, wakeupSelect+` WHERE project_id=? AND channel_id=? AND attempt_id=? AND state='pending'`,
		a.ProjectID, a.ChannelID, a.ID)
}

func (r repository) PendingAuthorizedWorkWakeups(a domain.Attempt, member domain.ID) ([]domain.Wakeup, error) {
	return readList(r, scanWakeup, wakeupSelect+` WHERE project_id=? AND channel_id=? AND task_id=? AND assignment_id=? AND member_id=?
		AND reason='authorized_work' AND state='pending' AND attempt_id IS NULL`, a.ProjectID, a.ChannelID, a.TaskID, a.AssignmentID, member)
}

func (r repository) HasCanceledUnclaimedAttempt(w domain.Wakeup) (bool, error) {
	return readOne(r, func(row scanner) (canceled bool, err error) {
		err = row.Scan(&canceled)
		return
	}, `SELECT EXISTS(SELECT 1 FROM attempts WHERE project_id=? AND channel_id=? AND task_id=? AND assignment_id=?
		AND turn_id IS NULL AND state='aborted' AND cancel_requested_at>=?)`,
		w.ProjectID, w.ChannelID, w.TaskID, w.AssignmentID, stamp(w.CreatedAt))
}

func (r repository) SaveWakeup(w domain.Wakeup) error {
	return r.change(`INSERT INTO wakeups(id,project_id,channel_id,thread_id,delivery_id,member_id,task_id,assignment_id,attempt_id,
		use_worktree,worktree_base_commit,reason,state,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state,attempt_id=excluded.attempt_id,assignment_id=excluded.assignment_id,
		use_worktree=excluded.use_worktree,worktree_base_commit=excluded.worktree_base_commit,
		updated_at=excluded.updated_at WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id
		AND thread_id=excluded.thread_id AND member_id=excluded.member_id AND delivery_id=excluded.delivery_id
		AND (worktree_base_commit='' OR worktree_base_commit=excluded.worktree_base_commit)
		AND (state IN ('pending','claimed') OR state=excluded.state)`, domain.PreconditionFailed,
		w.ID, w.ProjectID, w.ChannelID, w.ThreadID, w.DeliveryID, w.MemberID, nullZero(w.TaskID), nullZero(w.AssignmentID), nullZero(w.AttemptID),
		w.UseWorktree, w.BaseCommit, w.Reason, w.State, stamp(w.CreatedAt), stamp(w.UpdatedAt))
}

const investigationDispatchPrefix = "investigation:"

func investigationDispatchKey(i *domain.InvestigationDispatch) string {
	return investigationDispatchPrefix + string(i.PolicyID) + ":" + strconv.Itoa(i.Condition) + ":"
}

func dispatchSourceKey(d domain.DispatchIntent) string {
	if d.Investigation == nil {
		return string(d.SourceID)
	}
	return investigationDispatchKey(d.Investigation) + string(d.Investigation.TurnID) + ":" + string(d.SourceID)
}

func (r repository) DispatchQueueTail() (int64, error) {
	return readOne(r, func(row scanner) (sequence int64, err error) {
		err = row.Scan(&sequence)
		return
	}, `SELECT COALESCE(MAX(sequence),0) FROM channel_dispatch_intents WHERE state='pending'`)
}

func (r repository) DispatchQueue(n int, after int64) ([]domain.DispatchIntent, error) {
	return readList(r, func(row scanner) (d domain.DispatchIntent, err error) {
		err = row.Scan(&d.Sequence, &d.SourceID, &d.MessageID, &d.ProjectID, &d.ChannelID, &d.ThreadID, &d.State, &d.DeliveryID, &d.MemberID,
			&d.RouteKind, &d.JoinNoticeID, maybeWhen(&d.CompletedAt), when(&d.CreatedAt))
		if raw, ok := strings.CutPrefix(string(d.SourceID), investigationDispatchPrefix); err == nil && ok {
			parts := strings.SplitN(raw, ":", 4)
			if len(parts) != 4 || parts[0] == "" || parts[2] == "" || domain.ID(parts[3]) != d.MessageID {
				return d, domain.Invalid
			}
			index, err := strconv.Atoi(parts[1])
			if err != nil || index < domain.InvestigationUnclassified {
				return d, domain.Invalid
			}
			d.SourceID = d.MessageID
			d.Investigation = &domain.InvestigationDispatch{PolicyID: domain.ID(parts[0]), TurnID: domain.ID(parts[2]), Condition: index}
		}
		return
	}, `SELECT sequence,source_id,message_id,project_id,channel_id,thread_id,state,COALESCE(delivery_id,''),COALESCE(recipient_member_id,''),
		COALESCE(route_kind,''),COALESCE(join_notice_message_id,''),completed_at,created_at FROM channel_dispatch_intents
		WHERE state='pending' AND sequence>? AND `+activeQueueScope("channel_dispatch_intents")+` ORDER BY sequence LIMIT ?`, after, limit(n))
}

func (r repository) EarlierInvestigations(d domain.DispatchIntent) (bool, bool, error) {
	type earlier struct{ pending, duplicate bool }
	const matching = `SELECT 1 FROM channel_dispatch_intents WHERE project_id=? AND channel_id=? AND thread_id=?
		AND state='pending' AND sequence<? AND source_id GLOB ?`
	const overlapping = `SELECT 1 FROM channel_dispatch_intents i
		JOIN wakeups w ON w.delivery_id=i.delivery_id JOIN tasks t ON t.id=w.task_id
		LEFT JOIN reviews rv ON rv.submission_id=t.current_submission_id AND rv.outcome='accepted'
		WHERE i.project_id=? AND i.channel_id=? AND i.thread_id=?
		AND i.state='routed' AND i.sequence<? AND i.source_id GLOB ?
		AND COALESCE(t.cancelled_at,rv.created_at,i.completed_at)>=?`
	result, err := readOne(r, func(row scanner) (found earlier, err error) {
		err = row.Scan(&found.pending, &found.duplicate)
		return
	}, `SELECT EXISTS(`+matching+`), EXISTS(`+matching+`) OR EXISTS(`+overlapping+`)`,
		d.ProjectID, d.ChannelID, d.ThreadID, d.Sequence, investigationDispatchPrefix+"*",
		d.ProjectID, d.ChannelID, d.ThreadID, d.Sequence, investigationDispatchKey(d.Investigation)+"*",
		d.ProjectID, d.ChannelID, d.ThreadID, d.Sequence, investigationDispatchKey(d.Investigation)+"*", stamp(d.CreatedAt))
	return result.pending, result.duplicate, err
}

func (r repository) SaveDispatch(d domain.DispatchIntent) error {
	return r.change(`INSERT INTO channel_dispatch_intents(sequence,source_id,message_id,project_id,channel_id,thread_id,
		state,delivery_id,recipient_member_id,route_kind,join_notice_message_id,completed_at,created_at)
		SELECT m.sequence,?,m.id,m.project_id,m.channel_id,m.thread_id,?,?,?,?,?,?,?
		FROM messages m WHERE m.id=? AND m.project_id=? AND m.channel_id=? AND m.thread_id=? AND (m.sequence=? OR ?=0)
		ON CONFLICT(sequence) DO UPDATE SET state=excluded.state,delivery_id=excluded.delivery_id,
		recipient_member_id=excluded.recipient_member_id,route_kind=excluded.route_kind,join_notice_message_id=excluded.join_notice_message_id,
		completed_at=excluded.completed_at WHERE source_id=excluded.source_id AND state='pending'`, domain.PreconditionFailed,
		dispatchSourceKey(d), d.State, nullZero(d.DeliveryID), nullZero(d.MemberID), nullZero(d.RouteKind), nullZero(d.JoinNoticeID),
		optionalTime(d.CompletedAt), stamp(d.CreatedAt), d.MessageID, d.ProjectID, d.ChannelID, d.ThreadID, d.Sequence, d.Sequence)
}

func (r repository) BindInvestigationCondition(d domain.DispatchIntent, condition int) error {
	previous := dispatchSourceKey(d)
	investigation := *d.Investigation
	investigation.Condition = condition
	d.Investigation = &investigation
	return r.change(`UPDATE channel_dispatch_intents SET source_id=?
		WHERE sequence=? AND source_id=? AND state='pending'
		AND project_id=? AND channel_id=? AND thread_id=?`, domain.PreconditionFailed,
		dispatchSourceKey(d), d.Sequence, previous, d.ProjectID, d.ChannelID, d.ThreadID)
}

func (r repository) RouteInvestigation(d domain.DispatchIntent, notice, member domain.ID, at time.Time) error {
	return r.change(`UPDATE channel_dispatch_intents AS i SET state='routed',delivery_id=dl.id,
		recipient_member_id=dl.recipient_member_id,route_kind='existing',completed_at=?
		FROM deliveries dl WHERE i.sequence=? AND i.source_id=? AND i.state='pending'
		AND dl.project_id=i.project_id AND dl.channel_id=i.channel_id AND dl.thread_id=i.thread_id
		AND dl.message_id=? AND dl.recipient_member_id=?`, domain.PreconditionFailed,
		stamp(at), d.Sequence, dispatchSourceKey(d), notice, member)
}
