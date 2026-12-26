package store

import (
	"errors"
	"time"

	"agentworkspace/internal/domain"
)

const botMemoryCandidateSchema = `
CREATE TABLE IF NOT EXISTS bot_memory_candidates (
	candidate_id TEXT PRIMARY KEY CHECK(candidate_id <> ''),
	bot_id TEXT NOT NULL REFERENCES bots(id),
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	message_id TEXT,
	source TEXT NOT NULL,
	content TEXT NOT NULL,
	created_at TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	reviewed_at TEXT,
	memory_id TEXT UNIQUE,
	CHECK((status='pending' AND reviewed_at IS NULL AND memory_id IS NULL)
		OR (status='rejected' AND reviewed_at IS NOT NULL AND memory_id IS NULL)
		OR (status='approved' AND reviewed_at IS NOT NULL AND memory_id IS NOT NULL AND memory_id<>'')),
	FOREIGN KEY(turn_id,project_id,channel_id,member_id) REFERENCES turns(id,project_id,channel_id,member_id),
	FOREIGN KEY(message_id,project_id,channel_id) REFERENCES messages(id,project_id,channel_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_bot_memory_candidates ON bot_memory_candidates(bot_id,status,created_at,candidate_id);
`

func (r repository) InsertMemoryCandidate(c domain.MemoryCandidate) error {
	if c.Status != domain.MemoryCandidatePending || c.ReviewedAt != nil || c.MemoryID != "" || c.CreatedAt.IsZero() {
		return domain.Invalid
	}
	if err := domain.ValidateMemoryCandidate(c.Content, c.Source); err != nil {
		return err
	}
	if sensitiveHistory.MatchString(c.Content) || sensitiveHistory.MatchString(c.Source) {
		return domain.Problem{Code: domain.Invalid, Message: "候选记忆和出处不能含有凭据或带有敏感参数的链接"}
	}
	return r.change(`INSERT INTO bot_memory_candidates
		(candidate_id,bot_id,project_id,channel_id,member_id,turn_id,message_id,source,content,created_at)
		SELECT ?,bm.bot_id,t.project_id,t.channel_id,t.member_id,t.id,?,?,?,?
		FROM turns t JOIN bot_members bm ON bm.member_id=t.member_id JOIN deliveries d ON d.id=t.delivery_id
		WHERE t.id=? AND bm.bot_id=? AND t.project_id=? AND t.channel_id=? AND t.member_id=?
		AND (?='' OR d.message_id=?)`, domain.Invalid,
		c.CandidateID, nullZero(c.MessageID), c.Source, c.Content, stamp(c.CreatedAt),
		c.TurnID, c.BotID, c.ProjectID, c.ChannelID, c.MemberID, c.MessageID, c.MessageID)
}

const memoryCandidateSelect = `SELECT candidate_id,bot_id,project_id,channel_id,member_id,turn_id,
	COALESCE(message_id,''),source,content,created_at,status,reviewed_at,COALESCE(memory_id,'')
	FROM bot_memory_candidates WHERE bot_id=?`

func scanMemoryCandidate(s scanner) (c domain.MemoryCandidate, err error) {
	err = s.Scan(&c.CandidateID, &c.BotID, &c.ProjectID, &c.ChannelID, &c.MemberID, &c.TurnID, &c.MessageID,
		&c.Source, &c.Content, when(&c.CreatedAt), &c.Status, maybeWhen(&c.ReviewedAt), &c.MemoryID)
	return
}

func (r repository) MemoryCandidate(bot, candidate domain.ID) (domain.MemoryCandidate, error) {
	return readOne(r, scanMemoryCandidate, memoryCandidateSelect+` AND candidate_id=?`, bot, candidate)
}

func (r repository) ApprovedMemorySource(bot, memory domain.ID) (*domain.MemorySource, error) {
	c, err := readOne(r, scanMemoryCandidate, memoryCandidateSelect+` AND memory_id=?`, bot, memory)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	return &c.MemorySource, err
}

func (r repository) MemoryCandidates(bot domain.ID, status string, q domain.PageQuery) (domain.MemoryCandidatePage, error) {
	var out domain.MemoryCandidatePage
	page, err := readPage(r, scanMemoryCandidate, q, func(c domain.MemoryCandidate) []string {
		return timeKey(c.CreatedAt, c.CandidateID)
	}, memoryCandidateSelect+` AND status=?`, "created_at, candidate_id", bot, status)
	if err != nil {
		return out, err
	}
	out.Page = page
	err = r.tx.QueryRowContext(r.ctx, `SELECT count(*) FROM bot_memory_candidates WHERE bot_id=? AND status='pending'`, bot).Scan(&out.PendingCount)
	return out, dbError(err)
}

func (r repository) ReviewMemoryCandidate(bot, candidate, memory domain.ID, at time.Time) error {
	status := domain.MemoryCandidateRejected
	if memory != "" {
		status = domain.MemoryCandidateApproved
	}
	return r.change(`UPDATE bot_memory_candidates SET status=?,reviewed_at=?,memory_id=?
		WHERE bot_id=? AND candidate_id=? AND status='pending'`, domain.Conflict,
		status, stamp(at), nullZero(memory), bot, candidate)
}
