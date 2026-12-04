package store

import "agentworkspace/internal/domain"

func (r repository) TopicCandidates(s domain.Scope, q domain.PageQuery) (domain.Page[domain.TopicCandidate], error) {
	query, args := scopedRead(`SELECT t.id, t.topic_key, t.title, t.issue_id, COALESCE((
		SELECT f.content FROM thread_state_revisions f JOIN messages m ON m.id=f.source_message_id
		WHERE f.project_id=t.project_id AND f.channel_id=t.channel_id AND f.thread_id=t.id
		AND f.task_id='' AND f.task_revision=0 AND f.is_head=1 AND f.kind='goal'
		AND m.source_kind='local_user_chat' AND `+effectiveThread+`=t.id
		ORDER BY f.revision DESC LIMIT 1
	), ''), t.created_at FROM threads t WHERE t.project_id=? AND t.channel_id=? AND t.status='open' AND t.topic_key<>'channel'`,
		s, "t.id", s.ProjectID, s.ChannelID)
	return readPage(r, func(row scanner) (t domain.TopicCandidate, err error) {
		err = row.Scan(&t.ThreadID, &t.TopicKey, &t.Title, &t.IssueID, &t.Goal, when(&t.CreatedAt))
		return
	}, q, func(t domain.TopicCandidate) []string { return timeKey(t.CreatedAt, t.ThreadID) }, query, "t.created_at, t.id", args...)
}
