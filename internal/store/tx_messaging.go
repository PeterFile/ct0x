package store

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const contextFactScope = `f.project_id=?1 AND f.channel_id=?2 AND f.task_id=?3`

const contextFactSource = `JOIN messages m ON m.sequence=f.source_sequence AND m.project_id=f.project_id AND m.channel_id=f.channel_id
	AND (f.source_message_id IS NULL OR m.id=f.source_message_id)`

func (r repository) ContextFacts(s domain.Scope, task domain.ID) ([]domain.ContextFact, error) {
	return readList(r, func(row scanner) (f domain.ContextFact, err error) {
		err = row.Scan(&f.ProjectID, &f.ChannelID, &f.TaskID, &f.TaskRevision, &f.Revision, &f.Kind, &f.Content,
			&f.SourceMessageID, &f.SourceSequence, &f.CoveredThroughMessageID, &f.CoveredThroughSequence, when(&f.ConfirmedAt), &f.Slot)
		return
	}, `WITH current_version(task_revision) AS MATERIALIZED (
		SELECT 0 WHERE ?3=''
		UNION ALL
		SELECT t.revision FROM tasks t
		WHERE t.project_id=?1 AND t.channel_id=?2 AND t.id=?3
	), heads AS MATERIALIZED (
		SELECT f.task_revision,f.revision,f.slot,f.kind FROM context_facts f INDEXED BY idx_context_fact_head
		WHERE `+contextFactScope+` AND f.is_head=1 AND f.task_revision<=(SELECT task_revision FROM current_version)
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
		SELECT f.task_revision,f.revision FROM active_constraints b CROSS JOIN context_facts f ON `+contextFactScope+`
		AND f.task_revision=CASE WHEN ?3='' THEN 0 ELSE 1 END AND f.revision>b.replacement AND f.revision<=b.initial_addition
		WHERE f.slot=4 AND f.kind='constraint'
	)
	SELECT f.project_id,f.channel_id,f.task_id,(SELECT task_revision FROM current_version),f.revision,f.kind,f.content,COALESCE(f.source_message_id,''),
		f.source_sequence,COALESCE(f.covered_through_message_id,''),COALESCE(f.covered_through_sequence,0),f.confirmed_at,f.slot
	FROM current_facts k CROSS JOIN context_facts f ON `+contextFactScope+` AND f.task_revision=k.task_revision AND f.revision=k.revision
	`+contextFactSource+` ORDER BY f.revision DESC`,
		s.ProjectID, s.ChannelID, task)
}

func (r repository) TaskFactHead(s domain.Scope, task domain.ID) (domain.TaskFactHead, error) {
	return readOne(r, func(row scanner) (h domain.TaskFactHead, err error) {
		err = row.Scan(&h.TaskRevision, &h.Revision, &h.ConstraintRevision, &h.Constraint)
		return
	}, `WITH latest AS MATERIALIZED (
		SELECT f.task_revision,f.revision,f.kind,f.is_head FROM context_facts f WHERE `+contextFactScope+`
		ORDER BY f.task_revision DESC,f.revision DESC LIMIT 1
	), prior_constraint AS MATERIALIZED (
		SELECT f.revision,f.content
		FROM context_facts f `+contextFactSource+`
		WHERE `+contextFactScope+` AND f.kind='constraint'
		ORDER BY f.task_revision DESC,f.revision DESC LIMIT 1
	)
	SELECT COALESCE((SELECT task_revision FROM latest WHERE kind='constraint' AND is_head=1),0),COALESCE((SELECT revision FROM latest),0),
		COALESCE((SELECT revision FROM prior_constraint WHERE content IS NOT NULL),0),COALESCE((SELECT content FROM prior_constraint),'')`,
		s.ProjectID, s.ChannelID, task)
}

func (r repository) InsertContextFact(f domain.ContextFact) error {
	if f.TaskID == "" && f.Revision > 0 {
		err := r.tx.QueryRowContext(r.ctx, `SELECT MAX(?4,COALESCE((SELECT f.revision FROM context_facts f
			WHERE `+contextFactScope+` AND f.task_revision=0 ORDER BY f.revision DESC LIMIT 1),0)+1)`,
			f.ProjectID, f.ChannelID, f.TaskID, f.Revision).Scan(&f.Revision)
		if err != nil {
			return dbError(err)
		}
	}
	if err := r.exec(`UPDATE context_facts SET is_head=0
		WHERE project_id=? AND channel_id=? AND task_id=? AND task_revision=? AND slot=? AND is_head=1 AND revision<?`,
		f.ProjectID, f.ChannelID, f.TaskID, f.TaskRevision, f.Slot, f.Revision); err != nil {
		return err
	}
	return r.change(`INSERT INTO context_facts(project_id,channel_id,task_id,task_revision,revision,is_head,slot,
		kind,content,source_id,source_message_id,source_sequence,confirmed_at,covered_through_message_id,covered_through_sequence)
		SELECT ?,?,?, ?,?,1,?, ?,?,m.id,?,?,?, ?,?
		FROM messages m WHERE m.sequence=? AND m.project_id=? AND m.channel_id=? AND (? IS NULL OR m.id=?)
		AND (? IS NULL OR EXISTS(SELECT 1 FROM messages covered WHERE covered.sequence=? AND covered.id=?
		AND covered.project_id=m.project_id AND covered.channel_id=m.channel_id))`,
		domain.Invalid, f.ProjectID, f.ChannelID, f.TaskID, f.TaskRevision, f.Revision, f.Slot, f.Kind, f.Content,
		nullZero(f.SourceMessageID), f.SourceSequence, stamp(f.ConfirmedAt), nullZero(f.CoveredThroughMessageID),
		nullZero(f.CoveredThroughSequence), f.SourceSequence, f.ProjectID, f.ChannelID, nullZero(f.SourceMessageID), f.SourceMessageID,
		nullZero(f.CoveredThroughSequence), f.CoveredThroughSequence, f.CoveredThroughMessageID)
}

const messageRecipientIDs = `json((SELECT json_group_array(recipients.recipient_member_id)
	FROM (SELECT DISTINCT d.recipient_member_id FROM deliveries d WHERE d.message_id=m.id ORDER BY d.recipient_member_id) recipients))`

const messageQueueState = `COALESCE((SELECT CASE MAX(CASE
	WHEN t.state='unknown' AND w.state IN ('pending','claimed') THEN 5
	WHEN w.state='claimed' THEN 4
	WHEN w.state='pending' THEN 3
	WHEN w.state='suppressed' AND NOT EXISTS (SELECT 1 FROM delivery_recovery_actions a
		WHERE a.project_id=d.project_id AND a.channel_id=d.channel_id AND a.message_id=d.message_id
		AND a.delivery_id=d.id AND a.state='replayed' AND a.targets->>0<>d.recipient_member_id) THEN 2
	WHEN w.state='settled' THEN 1 END)
	WHEN 5 THEN 'awaiting_reconciliation'
	WHEN 4 THEN 'processing'
	WHEN 3 THEN 'queued'
	WHEN 2 THEN 'suppressed'
	WHEN 1 THEN 'settled' END
	FROM deliveries d JOIN wakeups w ON w.delivery_id=d.id
	LEFT JOIN turns t ON t.project_id=w.project_id AND t.channel_id=w.channel_id AND t.member_id=w.member_id
		AND t.task_id IS w.task_id AND t.state IN ('starting','running','cancel_requested','unknown')
	WHERE d.message_id=m.id),'')`

const queuedDeliveryOutcome = `json_object('recipient_member_id',d.recipient_member_id,'delivery_id',d.id,
	'status',CASE WHEN w.state='suppressed' THEN 'suppressed'
		WHEN d.state='accepted' THEN 'delivered'
		WHEN d.state='failed' OR w.state='settled' THEN 'failed'
		ELSE 'queued' END,
	'reason',CASE WHEN w.state='suppressed' THEN '投递已停止，成员未继续处理此消息'
		WHEN d.state='accepted' THEN ''
		WHEN d.state='failed' OR w.state='settled' THEN '原执行已结束，成员未确认接收此消息'
		ELSE '已排队，等待成员接收' END)`

const dispatchWithReceipt = `SELECT i.source_id,i.message_id,i.state,i.detail,i.delivery_id,i.created_at,i.completed_at,
	(SELECT a.payload_json FROM audit_events a
		WHERE i.state<>'pending' AND a.entity_type='message_route' AND a.entity_id=i.message_id
			AND a.project_id=i.project_id AND a.channel_id=i.channel_id AND a.event_type='chat_route_receipt'
		ORDER BY a.seq DESC LIMIT 1) AS receipt
	FROM channel_dispatch_intents i WHERE i.input_json IS NOT NULL`

const messageDeliveryOutcomes = `json((SELECT json_group_array(json(CASE
	WHEN d.id IS NOT NULL AND (o.value->>'status'='queued' OR
		(w.state='settled' AND d.state<>'accepted' AND d.acked_at IS NULL AND o.value->>'status'='delivered')) THEN ` + queuedDeliveryOutcome + `
	WHEN w.state='suppressed' THEN json_set(o.value,'$.status','suppressed','$.reason','投递已停止，成员未继续处理此消息')
	WHEN o.value->>'status'='collecting' AND EXISTS (
		SELECT 1 FROM wakeups inviter WHERE inviter.delivery_id=i.delivery_id
			AND inviter.project_id=m.project_id AND inviter.channel_id=m.channel_id
			AND inviter.state IN ('settled','suppressed')
	) THEN json_set(o.value,'$.status','failed','$.reason','发起人的执行已结束，未转交私下讨论邀请')
	ELSE o.value END))
	FROM json_each(i.receipt,'$.route.delivery_outcomes') o
	LEFT JOIN deliveries d ON d.id=COALESCE(o.value->>'delivery_id',
		(SELECT task_input.id FROM deliveries task_input WHERE task_input.message_id=m.id
			AND task_input.recipient_member_id=o.value->>'recipient_member_id' AND task_input.task_input=1
			AND o.value->>'status'='queued'))
		AND d.recipient_member_id=o.value->>'recipient_member_id' AND d.project_id=m.project_id AND d.channel_id=m.channel_id
	LEFT JOIN wakeups w ON w.delivery_id=d.id AND w.member_id=d.recipient_member_id
		AND w.project_id=d.project_id AND w.channel_id=d.channel_id))`

const steerRecipient = `COALESCE((SELECT a.targets->>0 FROM delivery_recovery_actions a
	WHERE s.state='rejected' AND a.project_id=m.project_id AND a.channel_id=m.channel_id AND a.message_id=m.id
		AND a.state='replayed' AND a.targets->>0 IS NOT NULL
	ORDER BY a.created_at DESC LIMIT 1),s.member_id)`

const steerDeliveryOutcomes = `json(CASE
	WHEN s.state='accepted' THEN json_array(json_object('recipient_member_id',s.member_id,'status','steered',
		'delivery_id',(SELECT id FROM deliveries WHERE message_id=m.id AND recipient_member_id=s.member_id AND task_input=0)))
	WHEN s.state='rejected' THEN COALESCE(
		(SELECT json_array(` + queuedDeliveryOutcome + `) FROM deliveries d JOIN wakeups w ON w.delivery_id=d.id
			AND w.member_id=d.recipient_member_id AND w.project_id=d.project_id AND w.channel_id=d.channel_id
			WHERE d.message_id=m.id AND d.recipient_member_id=` + steerRecipient + `
			AND d.project_id=m.project_id AND d.channel_id=m.channel_id ORDER BY d.task_input LIMIT 1),
		json_array(json_object('recipient_member_id',s.member_id,
			'status',CASE WHEN m.task_id IS NULL THEN 'recipient_unavailable' ELSE 'task_state_disallowed' END,
			'reason','当前运行未接受插话，未能转入队列')))
	END)`

const workInputState = `(SELECT CASE WHEN i.status='consumed' THEN 'processed'
	WHEN EXISTS(SELECT 1 FROM turns t JOIN attempts a ON a.turn_id=t.id
		JOIN idempotency_keys k ON k.operation='delivered_context_v2' AND k.actor_id='platform'
			AND k.scope_id=t.channel_id AND k.idempotency_key=t.id AND k.record_id=t.session_id
		JOIN json_each(k.result_json,'$.work_input_ids') delivered ON delivered.value=i.id
		WHERE t.task_id=i.task_id AND t.project_id=i.project_id AND t.channel_id=i.channel_id
			AND t.member_id=i.worker_member_id AND t.accepted_at IS NOT NULL
			AND a.assignment_id=i.assignment_id AND a.task_revision=i.task_revision) THEN 'received'
	ELSE 'queued' END FROM task_work_inputs i WHERE i.source_id=m.id AND i.source_message_id=m.id)`

const messageBaseColumns = `m.id,m.sequence,m.project_id,m.channel_id,m.sender_id,m.source_kind,m.content,`

const messageContextColumns = `COALESCE(m.task_id,''),COALESCE(m.subarea_id,''),m.background,(m.command_source_id='subarea_entry:'||m.id),
	m.recipient_member_ids_json,m.references_json,m.created_at,(m.command_source_id='hold_work:'||m.id),
	COALESCE((SELECT json_object(
		'status',CASE
			WHEN s.state IN ('pending','sending','unknown') THEN 'pending'
			WHEN s.state='rejected' AND NOT EXISTS(SELECT 1 FROM deliveries d WHERE d.message_id=m.id) THEN 'unavailable'
			ELSE 'resolved' END,
		'recipient_member_ids',json_array(` + steerRecipient + `),'steer_state',s.state,
		'delivery_outcomes',` + steerDeliveryOutcomes + `,'queue_state',` + messageQueueState + `)
		FROM message_steers s WHERE s.message_id=m.id),
	(SELECT json_object(
		'status',CASE i.state WHEN 'routed' THEN 'resolved' ELSE i.state END,
		'failure_id',CASE WHEN i.state='unavailable' THEN 'route:'||i.source_id END,
		'archived',json(CASE WHEN i.state='unavailable' AND EXISTS(
			SELECT 1 FROM delivery_recovery_actions a WHERE a.id='route:'||i.source_id AND a.state='archived')
			THEN 'true' ELSE 'false' END),
		'work_input_state',` + workInputState + `,
		'detail',CASE WHEN i.detail<>'' AND i.receipt->>'$.recovered' THEN COALESCE(i.receipt->>'$.route.detail','') ELSE i.detail END,
		'recipient_member_ids',CASE WHEN i.receipt->>'$.recovered' THEN json(i.receipt->'$.route.recipient_member_ids')
			ELSE ` + messageRecipientIDs + ` END,
		'delivery_outcomes',` + messageDeliveryOutcomes + `,'queue_state',` + messageQueueState + `)
		FROM (` + dispatchWithReceipt + ` AND i.message_id=m.id ORDER BY i.created_at DESC,i.source_id DESC LIMIT 1) i),
	(SELECT json_object('status','resolved','work_input_state',` + workInputState + `,'recipient_member_ids',` + messageRecipientIDs + `)
		FROM task_work_inputs w WHERE w.source_id=m.id AND w.source_message_id=m.id),'null')`

const messageColumns = messageBaseColumns + `COALESCE(m.reply_to_message_id,''),m.quote_excerpt,m.quoted_source_kind,` + messageContextColumns

const taskMessageColumns = messageBaseColumns + `
	COALESCE(quote_link.message_id,''),
	CASE WHEN quote_link.message_id IS NULL THEN '' ELSE m.quote_excerpt END,
	CASE WHEN quote_link.message_id IS NULL THEN '' ELSE m.quoted_source_kind END,` + messageContextColumns

const taskQuoteLink = ` LEFT JOIN task_message_links quote_link
	ON quote_link.task_id=l.task_id AND quote_link.message_id=m.reply_to_message_id
	AND quote_link.project_id=l.project_id AND quote_link.channel_id=l.channel_id`

const messageSelect = `SELECT ` + messageColumns + ` FROM messages m`

func scanMessage(row scanner) (domain.Message, error) {
	return scanMessageFields(row, nil)
}

func scanMessageFields(row scanner, fields []any) (m domain.Message, err error) {
	err = row.Scan(append(fields, &m.ID, &m.Sequence, &m.ProjectID, &m.ChannelID, &m.SenderID, &m.SourceKind, &m.Content,
		&m.ReplyToMessageID, &m.QuoteExcerpt, &m.QuotedSourceKind, &m.TaskID, &m.SubareaID, &m.Background, &m.SubareaEntry,
		jsonInto(&m.RecipientMemberIDs), jsonInto(&m.References), when(&m.CreatedAt), &m.WorkHold, jsonInto(&m.Route))...)
	return
}

func (r repository) Message(s domain.Scope, id domain.ID) (domain.Message, error) {
	return readOne(r, scanMessage, messageSelect+` WHERE m.project_id=? AND m.channel_id=? AND m.id=?`, s.ProjectID, s.ChannelID, id)
}

func (r repository) MessagesByID(s domain.Scope, ids []domain.ID) (map[domain.ID]domain.Message, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := readList(r, scanMessage, `SELECT `+messageColumns+`
		FROM json_each(?) requested CROSS JOIN messages m ON m.id=requested.value
		WHERE m.project_id=? AND m.channel_id=?`, jsonArray(ids), s.ProjectID, s.ChannelID)
	if err != nil {
		return nil, err
	}
	messages := make(map[domain.ID]domain.Message, len(rows))
	for _, message := range rows {
		messages[message.ID] = message
	}
	return messages, nil
}

func (r repository) PrivateDiscussionReplies(scope domain.Scope, invitation domain.ID) ([]domain.Message, error) {
	return readList(r, scanMessage, messageSelect+` JOIN channel_discussion_events e
		ON e.message_id=m.id AND e.project_id=m.project_id AND e.channel_id=m.channel_id
		WHERE m.project_id=? AND m.channel_id=? AND m.background=1 AND m.reply_to_message_id=?
		AND e.origin_message_id=? ORDER BY m.sequence`, scope.ProjectID, scope.ChannelID, invitation, invitation)
}

func (r repository) History(s domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	return r.history(s, "", q)
}

func (r repository) TaskHistory(s domain.Scope, task domain.ID, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	if task == "" {
		return domain.Page[domain.Message]{}, domain.Invalid
	}
	return r.history(s, task, q)
}

func (r repository) history(s domain.Scope, task domain.ID, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	if q.Fuzzy && q.Text != "" && q.MessageID == "" {
		terms := strings.Fields(q.Text)
		if len(terms) > 0 {
			if len(terms) > 16 {
				terms = terms[:16]
			}
			return r.fuzzyHistory(s, task, q, terms)
		}
		q.Text = ""
		q.Fuzzy = false
	}
	query, args, err := historyStatement(s, q, task)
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
	if err == nil && q.IncludeReplySteps && task == "" {
		err = r.attachReplySteps(s, page.Items)
	}
	return page, err
}

func (r repository) fuzzyHistory(s domain.Scope, task domain.ID, q domain.HistoryQuery, terms []string) (domain.Page[domain.Message], error) {
	if q.Before != "" {
		before, err := strconv.ParseInt(q.Before, 10, 64)
		if err != nil || before <= 0 {
			return domain.Page[domain.Message]{}, domain.Invalid
		}
	}
	if err := r.syncSearchIndex(); err != nil {
		return domain.Page[domain.Message]{}, err
	}
	n := limit(q.Limit)
	batch := max(n*4, 100)
	table, match := fuzzySearchMatch(s, terms)
	cur := q
	matched := make([]domain.Message, 0)
	for {
		query, args, err := historyQuery(s, task, cur, table, match, "", batch+1)
		if err != nil {
			return domain.Page[domain.Message]{}, err
		}
		rows, err := readList(r, scanMessage, query, args...)
		if err != nil {
			return domain.Page[domain.Message]{}, err
		}
		for _, msg := range rows[:min(len(rows), batch)] {
			if matchesFuzzyTerms(msg.Content, terms) {
				matched = append(matched, msg)
				if len(matched) > n {
					break
				}
			}
		}
		if len(matched) > n || len(rows) <= batch {
			break
		}
		last := rows[batch-1].Sequence
		if q.AfterSequence > 0 {
			cur.AfterSequence = last
		} else {
			cur.Before = strconv.FormatInt(last, 10)
		}
	}
	page := domain.Page[domain.Message]{Items: matched}
	if len(matched) > n {
		page.Items = matched[:n]
		page.NextCursor = strconv.FormatInt(matched[n-1].Sequence, 10)
	}
	var err error
	if q.IncludeReplySteps && task == "" {
		err = r.attachReplySteps(s, page.Items)
	}
	return page, err
}

func historyStatement(s domain.Scope, q domain.HistoryQuery, tasks ...domain.ID) (string, []any, error) {
	table, match := historySearchMatch(s, q)
	var task domain.ID
	if len(tasks) != 0 {
		task = tasks[0]
	}
	return historyQuery(s, task, q, table, match, q.Text, limit(q.Limit)+1)
}

func historyQuery(s domain.Scope, task domain.ID, q domain.HistoryQuery, table, match, literalText string, rowLimit int) (string, []any, error) {
	from, sequence := ` FROM messages m`, `m.sequence`
	if table != "" {
		sequence = table + ".rowid"
		from = ` FROM ` + table + ` CROSS JOIN messages m ON m.sequence=` + sequence
	}
	columns := messageColumns
	var args []any
	if task != "" {
		columns = taskMessageColumns
		from += ` JOIN task_message_links l ON l.task_id=? AND l.message_id=m.id
			AND l.project_id=m.project_id AND l.channel_id=m.channel_id` + taskQuoteLink
		args = append(args, task)
	}
	query := `SELECT ` + columns + from + ` WHERE m.project_id=? AND m.channel_id=?`
	args = append(args, s.ProjectID, s.ChannelID)
	query += " AND m.background=0"
	if q.SubareaID != nil {
		query += " AND m.subarea_id IS ?"
		args = append(args, nullZero(*q.SubareaID))
	}
	if table != "" {
		query += ` AND ` + table + ` MATCH ?`
		args = append(args, match)
	}
	if q.ThroughSequence > 0 {
		query += ` AND ` + sequence + `<=?`
		args = append(args, q.ThroughSequence)
	}
	if len(q.SourceKinds) != 0 {
		query += ` AND m.source_kind IN (` + placeholders(len(q.SourceKinds)) + `)`
		for _, kind := range q.SourceKinds {
			args = append(args, kind)
		}
	}
	query, args = optionalFilter(query, "m.id", q.MessageID, args)
	if literalText != "" {
		query += ` AND instr(lower(m.content),lower(?))>0`
		args = append(args, literalText)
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
	return query + ` ORDER BY ` + sequence + order + ` LIMIT ?`, append(args, rowLimit), nil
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

const workHoldSourcePrefix = "hold_work:"

func (r repository) InsertMessage(m domain.Message) (domain.Message, error) {
	var commandSourceID string
	if m.WorkHold {
		commandSourceID = workHoldSourcePrefix + string(m.ID)
	} else if m.SubareaEntry {
		commandSourceID = "subarea_entry:" + string(m.ID)
	}
	err := r.tx.QueryRowContext(r.ctx, `INSERT INTO messages(sequence,id,project_id,channel_id,task_id,subarea_id,background,recipient_member_ids_json,sender_id,source_kind,
		command_source_id,content,reply_to_message_id,quote_excerpt,quoted_source_kind,created_at,references_json)
		VALUES((SELECT value+1 FROM sequence_high_water WHERE name='messages'),?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING sequence`,
		m.ID, m.ProjectID, m.ChannelID, nullZero(m.TaskID), nullZero(m.SubareaID), m.Background, jsonArray(m.RecipientMemberIDs), m.SenderID, m.SourceKind, commandSourceID, m.Content, nullZero(m.ReplyToMessageID),
		m.QuoteExcerpt, m.QuotedSourceKind, stamp(m.CreatedAt), jsonArray(m.References)).Scan(&m.Sequence)
	if err == nil {
		*r.searchDirty = true
	}
	return m, dbError(err)
}

func (r repository) Delivery(s domain.Scope, id domain.ID) (domain.Delivery, error) {
	return readOne(r, func(row scanner) (d domain.Delivery, err error) {
		err = row.Scan(&d.ID, &d.ProjectID, &d.ChannelID, &d.MessageID, &d.RecipientMemberID, &d.TaskInput, &d.State, &d.Error,
			when(&d.CreatedAt), maybeWhen(&d.AckedAt))
		return
	}, `SELECT id,project_id,channel_id,message_id,recipient_member_id,task_input,state,error,created_at,acked_at
		FROM deliveries WHERE project_id=? AND channel_id=? AND id=?`, s.ProjectID, s.ChannelID, id)
}

func (r repository) InsertDelivery(d domain.Delivery) error {
	return r.exec(`INSERT INTO deliveries(id,project_id,channel_id,message_id,recipient_member_id,task_input,state,error,created_at,acked_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, d.ID, d.ProjectID, d.ChannelID, d.MessageID, d.RecipientMemberID, d.TaskInput,
		d.State, d.Error, stamp(d.CreatedAt), optionalTime(d.AckedAt))
}

func (r repository) AcceptDelivery(id domain.ID, at time.Time) error {
	return r.change(`UPDATE deliveries SET state='accepted',acked_at=COALESCE(acked_at,?) WHERE id=? AND state IN ('queued','accepted')`,
		domain.PreconditionFailed, stamp(at), id)
}

const wakeupSelect = `SELECT id,project_id,channel_id,delivery_id,member_id,COALESCE(task_id,''),
	COALESCE(assignment_id,''),COALESCE(attempt_id,''),use_worktree,worktree_base_commit,reason,state,created_at,updated_at,retry_count,not_before,COALESCE(retry_of_turn_id,'') FROM wakeups`

func scanWakeup(s scanner) (w domain.Wakeup, err error) {
	err = s.Scan(&w.ID, &w.ProjectID, &w.ChannelID, &w.DeliveryID, &w.MemberID, &w.TaskID, &w.AssignmentID, &w.AttemptID,
		&w.UseWorktree, &w.BaseCommit, &w.Reason, &w.State, when(&w.CreatedAt), when(&w.UpdatedAt), &w.RetryCount, maybeWhen(&w.NotBefore), &w.RetryOfTurnID)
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
	return r.change(`INSERT INTO wakeups(id,project_id,channel_id,delivery_id,member_id,task_id,assignment_id,attempt_id,
		use_worktree,worktree_base_commit,reason,state,created_at,updated_at,retry_count,not_before,retry_of_turn_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state,attempt_id=excluded.attempt_id,assignment_id=excluded.assignment_id,
		use_worktree=excluded.use_worktree,worktree_base_commit=excluded.worktree_base_commit,
		updated_at=excluded.updated_at,retry_count=excluded.retry_count,not_before=excluded.not_before,retry_of_turn_id=excluded.retry_of_turn_id WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id
		AND task_id IS excluded.task_id AND member_id=excluded.member_id AND delivery_id=excluded.delivery_id
		AND (worktree_base_commit='' OR worktree_base_commit=excluded.worktree_base_commit)
		AND (state IN ('pending','claimed') OR state=excluded.state)`, domain.PreconditionFailed,
		w.ID, w.ProjectID, w.ChannelID, w.DeliveryID, w.MemberID, nullZero(w.TaskID), nullZero(w.AssignmentID), nullZero(w.AttemptID),
		w.UseWorktree, w.BaseCommit, w.Reason, w.State, stamp(w.CreatedAt), stamp(w.UpdatedAt), w.RetryCount, optionalTime(w.NotBefore), nullZero(w.RetryOfTurnID))
}

const dispatchSelect = `SELECT sequence,source_id,message_id,project_id,channel_id,state,COALESCE(delivery_id,''),COALESCE(recipient_member_id,''),
	COALESCE(route_kind,''),COALESCE(join_notice_message_id,''),completed_at,created_at,COALESCE(input_json,'null'),
	COALESCE(snapshot_json,'null'),COALESCE(proposal_json,'null'),detail,attempts FROM channel_dispatch_intents`

func scanDispatch(row scanner) (d domain.DispatchIntent, err error) {
	var snapshot, proposal string
	err = row.Scan(&d.Sequence, &d.SourceID, &d.MessageID, &d.ProjectID, &d.ChannelID, &d.State, &d.DeliveryID, &d.MemberID,
		&d.RouteKind, &d.JoinNoticeID, maybeWhen(&d.CompletedAt), when(&d.CreatedAt), jsonInto(&d.Input),
		&snapshot, &proposal, &d.Detail, &d.Attempts)
	if snapshot != "null" {
		d.Snapshot = json.RawMessage(snapshot)
	}
	if proposal != "null" {
		d.Proposal = json.RawMessage(proposal)
	}

	return
}

func (r repository) PendingChannelRoutes(n int) ([]domain.DispatchIntent, error) {
	return readList(r, scanDispatch, dispatchSelect+` AS d
		WHERE d.state='pending' AND d.input_json IS NOT NULL AND NOT EXISTS(
			SELECT 1 FROM channel_dispatch_intents p WHERE p.project_id=d.project_id AND p.channel_id=d.channel_id
			AND p.state='pending' AND p.input_json IS NOT NULL AND (p.sequence,p.source_id)<(d.sequence,d.source_id))
		ORDER BY sequence,source_id LIMIT ?`, limit(n))
}

func (r repository) LatestMessageDispatch(s domain.Scope, id domain.ID) (domain.DispatchIntent, error) {
	return readOne(r, scanDispatch, dispatchSelect+` WHERE project_id=? AND channel_id=? AND message_id=? AND input_json IS NOT NULL
		ORDER BY created_at DESC,source_id DESC LIMIT 1`, s.ProjectID, s.ChannelID, id)
}

func (r repository) InterruptedAdministrator(s domain.Scope) (domain.ID, error) {
	return readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT COALESCE((
		SELECT json_extract(d.snapshot_json,'$.DefaultMember')
		FROM messages m JOIN channel_dispatch_intents d ON d.message_id=m.id
		WHERE m.project_id=? AND m.channel_id=? AND m.subarea_id IS NULL AND m.background=0
		AND d.input_json IS NOT NULL AND d.state='unavailable' AND json_extract(d.snapshot_json,'$.DefaultMember')<>''
		ORDER BY m.sequence DESC,d.created_at DESC,d.source_id DESC LIMIT 1
	),'')`, s.ProjectID, s.ChannelID)
}

func (r repository) RecentChatContributions(s domain.Scope, through int64) ([]domain.HistoryRecord, error) {
	return readList(r, func(row scanner) (h domain.HistoryRecord, err error) {
		err = row.Scan(&h.ID, &h.SenderID, when(&h.CreatedAt), &h.Content)
		h.Content = publicHistory(h.Content)
		return
	}, `WITH recent AS (
		SELECT sequence,sender_id,source_kind FROM messages
		WHERE project_id=? AND channel_id=? AND subarea_id IS NULL AND background=0 AND sequence<=?
		ORDER BY sequence DESC LIMIT 100
	)
	SELECT id,sender_id,created_at,substr(content,1,512) FROM messages
	WHERE sequence IN (SELECT MAX(sequence) FROM recent WHERE source_kind='member' GROUP BY sender_id)`,
		s.ProjectID, s.ChannelID, through)
}

func (r repository) RecentChatResponders(s domain.Scope, n int) ([]domain.ID, error) {
	return readList(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT t.member_id FROM turns t
		JOIN messages reply ON reply.id=t.reply_message_id
		JOIN turn_wakeups tw ON tw.turn_id=t.id
		JOIN wakeups w ON w.id=tw.wakeup_id
		JOIN deliveries d ON d.id=w.delivery_id
		JOIN messages source ON source.id=d.message_id AND source.source_kind='local_user_chat'
		WHERE t.project_id=? AND t.channel_id=? AND t.task_id IS NULL GROUP BY t.member_id
		ORDER BY MAX(reply.sequence) DESC,t.member_id LIMIT ?`, s.ProjectID, s.ChannelID, limit(n))
}

func (r repository) SaveDispatch(d domain.DispatchIntent) error {
	return r.change(`INSERT INTO channel_dispatch_intents(sequence,source_id,message_id,project_id,channel_id,
		state,delivery_id,recipient_member_id,route_kind,join_notice_message_id,completed_at,created_at,
		input_json,snapshot_json,proposal_json,detail,attempts)
		SELECT m.sequence,?,m.id,m.project_id,m.channel_id,?,?,?,?,?,?,?,?,?,?,?,?
		FROM messages m WHERE m.id=? AND m.project_id=? AND m.channel_id=? AND (m.sequence=? OR ?=0)
		ON CONFLICT(source_id) DO UPDATE SET state=excluded.state,delivery_id=excluded.delivery_id,
		recipient_member_id=excluded.recipient_member_id,route_kind=excluded.route_kind,join_notice_message_id=excluded.join_notice_message_id,
		completed_at=excluded.completed_at,snapshot_json=excluded.snapshot_json,proposal_json=excluded.proposal_json,
		detail=excluded.detail,attempts=excluded.attempts WHERE sequence=excluded.sequence AND message_id=excluded.message_id
		AND project_id=excluded.project_id AND channel_id=excluded.channel_id AND state='pending' AND attempts<=excluded.attempts`, domain.PreconditionFailed,
		d.SourceID, d.State, nullZero(d.DeliveryID), nullZero(d.MemberID), nullZero(d.RouteKind), nullZero(d.JoinNoticeID),
		optionalTime(d.CompletedAt), stamp(d.CreatedAt), nullableJSON(d.Input), nullZero(string(d.Snapshot)),
		nullZero(string(d.Proposal)), d.Detail, d.Attempts, d.MessageID, d.ProjectID, d.ChannelID, d.Sequence, d.Sequence)
}

func nullableJSON[T any](v *T) any {
	if v == nil {
		return nil
	}
	return asJSON(v)
}
