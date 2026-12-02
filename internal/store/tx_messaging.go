package store

import (
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/coordination"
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
	return r.change(`INSERT INTO threads(id,project_id,channel_id,topic_key,title,issue_id,status,origin_message_id,created_at)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET topic_key=excluded.topic_key,title=excluded.title,
		issue_id=excluded.issue_id,status=excluded.status WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id`,
		domain.NotFound, t.ID, t.ProjectID, t.ChannelID, t.TopicKey, t.Title, t.IssueID, t.Status, nullZero(t.OriginMessageID), stamp(t.CreatedAt))
}

func (r repository) ThreadState(s domain.Scope, task domain.ID) ([]domain.ThreadFact, error) {
	return readList(r, func(row scanner) (f domain.ThreadFact, err error) {
		err = row.Scan(&f.ProjectID, &f.ChannelID, &f.ThreadID, &f.TaskID, &f.TaskRevision, &f.Revision, &f.Kind, &f.Content,
			&f.SourceMessageID, &f.SourceSequence, &f.CoveredThroughMessageID, &f.CoveredThroughSequence, when(&f.ConfirmedAt), &f.Slot)
		return
	}, `SELECT project_id,channel_id,thread_id,task_id,task_revision,revision,kind,content,COALESCE(source_message_id,''),
		source_sequence,COALESCE(covered_through_message_id,''),COALESCE(covered_through_sequence,0),confirmed_at,slot
		FROM thread_state_revisions WHERE project_id=? AND channel_id=? AND thread_id=? AND task_id=? AND is_head=1
		AND task_revision=(SELECT MAX(h.task_revision) FROM thread_state_revisions h
			WHERE h.project_id=? AND h.channel_id=? AND h.thread_id=? AND h.task_id=? AND h.is_head=1)
		ORDER BY revision DESC`, s.ProjectID, s.ChannelID, s.ThreadID, task, s.ProjectID, s.ChannelID, s.ThreadID, task)
}

func (r repository) InsertThreadFact(f domain.ThreadFact) error {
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

const messageSelect = `SELECT m.id,m.sequence,m.project_id,m.channel_id,m.thread_id,m.sender_id,m.source_kind,m.content,
	COALESCE(m.reply_to_message_id,''),m.quote_excerpt,m.quoted_source_kind,` + effectiveThread + `,m.created_at FROM messages m`

func scanMessage(s scanner) (m domain.Message, err error) {
	err = s.Scan(&m.ID, &m.Sequence, &m.ProjectID, &m.ChannelID, &m.ThreadID, &m.SenderID, &m.SourceKind, &m.Content,
		&m.ReplyToMessageID, &m.QuoteExcerpt, &m.QuotedSourceKind, &m.EffectiveThreadID, when(&m.CreatedAt))
	return
}

func (r repository) Message(s domain.Scope, id domain.ID) (domain.Message, error) {
	query, args := scopedRead(messageSelect+` WHERE m.project_id=? AND m.channel_id=? AND m.id=?`, s, effectiveThread, s.ProjectID, s.ChannelID, id)
	return readOne(r, scanMessage, query, args...)
}

func (r repository) History(s domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	query := messageSelect + ` WHERE m.project_id=? AND m.channel_id=?`
	args := []any{s.ProjectID, s.ChannelID}
	if s.ThreadID != "" {
		query += ` AND (m.thread_id=? OR m.id IN (SELECT target_message_id FROM thread_corrections
			WHERE project_id=? AND channel_id=? AND effective_thread_id=? AND previous_thread_id<>effective_thread_id))
			AND ` + effectiveThread + `=?`
		args = append(args, s.ThreadID, s.ProjectID, s.ChannelID, s.ThreadID, s.ThreadID)
	}
	query, args = optionalFilter(query, "m.id", q.MessageID, args)
	if q.Text != "" {
		query += ` AND instr(lower(m.content), lower(?))>0`
		args = append(args, q.Text)
	}
	if q.Before != "" {
		before, err := strconv.ParseInt(q.Before, 10, 64)
		if err != nil || before <= 0 {
			return domain.Page[domain.Message]{}, domain.Invalid
		}
		query += ` AND m.sequence<?`
		args = append(args, before)
	}
	order := " DESC"
	if q.AfterSequence > 0 {
		query += ` AND m.sequence>?`
		args = append(args, q.AfterSequence)
		order = " ASC"
	}
	n := limit(q.Limit)
	items, err := readList(r, scanMessage, query+` ORDER BY m.sequence`+order+` LIMIT ?`, append(args, n+1)...)
	page := domain.Page[domain.Message]{Items: items}
	if len(items) > n {
		page.Items = items[:n]
		page.NextCursor = strconv.FormatInt(items[n-1].Sequence, 10)
	}
	return page, err
}

const workHoldSourcePrefix = "hold_work:"

func (r repository) InsertMessage(m domain.Message) (domain.Message, error) {
	var commandSourceID string
	if m.WorkHold {
		commandSourceID = workHoldSourcePrefix + string(m.ID)
	}
	err := r.tx.QueryRowContext(r.ctx, `INSERT INTO messages(sequence,id,project_id,channel_id,thread_id,sender_id,source_kind,
		command_source_id,content,reply_to_message_id,quote_excerpt,quoted_source_kind,created_at)
		VALUES((SELECT COALESCE(MAX(sequence),0)+1 FROM messages),?,?,?,?,?,?,?,?,?,?,?,?) RETURNING sequence`,
		m.ID, m.ProjectID, m.ChannelID, m.ThreadID, m.SenderID, m.SourceKind, commandSourceID, m.Content, nullZero(m.ReplyToMessageID),
		m.QuoteExcerpt, m.QuotedSourceKind, stamp(m.CreatedAt)).Scan(&m.Sequence)
	m.EffectiveThreadID = m.ThreadID
	return m, dbError(err)
}

func (r repository) InvestigationSourceBlocked(s domain.Scope, source domain.ID, trigger domain.Message) (bool, error) {
	const laterUserMessages = `FROM messages m WHERE m.project_id=? AND m.channel_id=? AND m.sequence>?
		AND m.source_kind=? AND m.sender_id=?`
	args := []any{s.ProjectID, s.ChannelID, trigger.Sequence, domain.SourceUser, domain.LocalUser}
	blocked, err := readOne(r, func(row scanner) (blocked bool, err error) {
		err = row.Scan(&blocked)
		return
	}, `SELECT EXISTS(SELECT 1 `+laterUserMessages+` AND m.command_source_id=?||m.id
		AND `+effectiveThread+`=?)
		OR EXISTS(SELECT 1 FROM thread_corrections WHERE project_id=? AND channel_id=? AND target_message_id IN (?,?)
		AND previous_thread_id<>effective_thread_id)`,
		append(args, workHoldSourcePrefix, s.ThreadID, s.ProjectID, s.ChannelID, source, trigger.ID)...)
	if err != nil || blocked {
		return blocked, err
	}

	rows, err := r.tx.QueryContext(r.ctx, `SELECT m.content `+laterUserMessages+`
		AND m.command_source_id='' AND instr(m.content,?)>0 AND `+effectiveThread+`=?
		AND NOT EXISTS(SELECT 1 FROM task_work_inputs w WHERE w.source_id=m.id AND w.source_message_id=m.id
			AND w.project_id=m.project_id AND w.channel_id=m.channel_id)`,
		append(args, coordination.DiscussionDirectiveKeyword, s.ThreadID)...)
	if err != nil {
		return false, dbError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return false, dbError(err)
		}
		intent := coordination.ParseIntent(content)
		if intent.Action == coordination.DiscussOnly && intent.WorkHold {
			return true, nil
		}
	}
	return false, dbError(rows.Err())
}

func (r repository) InsertCorrection(c domain.ThreadCorrection, command domain.ID) (domain.ThreadCorrection, error) {
	err := r.tx.QueryRowContext(r.ctx, `INSERT INTO thread_corrections(id,project_id,channel_id,command_message_id,target_message_id,
		original_thread_id,previous_thread_id,effective_thread_id,question,created_at)
		SELECT ?,m.project_id,m.channel_id,?,m.id,m.thread_id,`+effectiveThread+`,?,'',?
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

func (r repository) SaveWakeup(w domain.Wakeup) error {
	return r.change(`INSERT INTO wakeups(id,project_id,channel_id,thread_id,delivery_id,member_id,task_id,assignment_id,attempt_id,
		use_worktree,worktree_base_commit,reason,state,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state,attempt_id=excluded.attempt_id,assignment_id=excluded.assignment_id,
		updated_at=excluded.updated_at WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id
		AND thread_id=excluded.thread_id AND member_id=excluded.member_id AND delivery_id=excluded.delivery_id
		AND (state IN ('pending','claimed') OR state=excluded.state)`, domain.PreconditionFailed,
		w.ID, w.ProjectID, w.ChannelID, w.ThreadID, w.DeliveryID, w.MemberID, nullZero(w.TaskID), nullZero(w.AssignmentID), nullZero(w.AttemptID),
		w.UseWorktree, w.BaseCommit, w.Reason, w.State, stamp(w.CreatedAt), stamp(w.UpdatedAt))
}

const investigationDispatchPrefix = "investigation:"

func investigationDispatchKey(i *domain.InvestigationDispatch) string {
	return investigationDispatchPrefix + string(i.PolicyID) + ":" + strconv.Itoa(i.KeywordIndex) + ":"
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
			if err != nil || index < 0 {
				return d, domain.Invalid
			}
			d.SourceID = d.MessageID
			d.Investigation = &domain.InvestigationDispatch{PolicyID: domain.ID(parts[0]), TurnID: domain.ID(parts[2]), KeywordIndex: index}
		}
		return
	}, `SELECT sequence,source_id,message_id,project_id,channel_id,thread_id,state,COALESCE(delivery_id,''),COALESCE(recipient_member_id,''),
		COALESCE(route_kind,''),COALESCE(join_notice_message_id,''),completed_at,created_at FROM channel_dispatch_intents
		WHERE state='pending' AND sequence>? ORDER BY sequence LIMIT ?`, after, limit(n))
}

func (r repository) EarlierInvestigations(d domain.DispatchIntent) (bool, bool, error) {
	type earlier struct{ pending, sameKeyword bool }
	const matching = `SELECT 1 FROM channel_dispatch_intents WHERE project_id=? AND channel_id=? AND thread_id=?
		AND state='pending' AND sequence<? AND source_id GLOB ?`
	result, err := readOne(r, func(row scanner) (found earlier, err error) {
		err = row.Scan(&found.pending, &found.sameKeyword)
		return
	}, `SELECT EXISTS(`+matching+`), EXISTS(`+matching+`)`,
		d.ProjectID, d.ChannelID, d.ThreadID, d.Sequence, investigationDispatchPrefix+"*",
		d.ProjectID, d.ChannelID, d.ThreadID, d.Sequence, investigationDispatchKey(d.Investigation)+"*")
	return result.pending, result.sameKeyword, err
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

func (r repository) RouteInvestigation(d domain.DispatchIntent, notice, member domain.ID, at time.Time) error {
	return r.change(`UPDATE channel_dispatch_intents AS i SET state='routed',delivery_id=dl.id,
		recipient_member_id=dl.recipient_member_id,route_kind='existing',completed_at=?
		FROM deliveries dl WHERE i.sequence=? AND i.source_id=? AND i.state='pending'
		AND dl.project_id=i.project_id AND dl.channel_id=i.channel_id AND dl.thread_id=i.thread_id
		AND dl.message_id=? AND dl.recipient_member_id=?`, domain.PreconditionFailed,
		stamp(at), d.Sequence, dispatchSourceKey(d), notice, member)
}
