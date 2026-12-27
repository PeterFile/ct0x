package store

import (
	"time"

	"agentworkspace/internal/domain"
)

const directQuestionSchema = `
CREATE UNIQUE INDEX IF NOT EXISTS direct_turn_identity ON direct_turns(chat_id,id);
CREATE TABLE IF NOT EXISTS direct_questions (
	id TEXT PRIMARY KEY,
	chat_id TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	source_message_id TEXT NOT NULL UNIQUE,
	version INTEGER NOT NULL CHECK(version>0),
	question_json TEXT NOT NULL CHECK(json_valid(question_json) AND question_json->>'action' IS 'native_reply'
		AND json_type(question_json,'$.facts') IS NULL),
	created_at TEXT NOT NULL,
	expires_at TEXT CHECK(expires_at IS NULL OR expires_at>created_at),
	status TEXT NOT NULL DEFAULT 'open' CHECK(status IN ('open','answered','withdrawn')),
	answer_id TEXT UNIQUE,
	answer_message_id TEXT UNIQUE,
	answer_text TEXT,
	answer_option_index INTEGER CHECK(answer_option_index IN (0,1)),
	answers_json TEXT CHECK(answers_json IS NULL OR json_valid(answers_json) AND json_type(answers_json)='array'),
	answered_at TEXT,
	withdrawn_at TEXT,
	native_reply_state TEXT NOT NULL DEFAULT '' CHECK(native_reply_state IN ('','sending','received','resumed')),
	CHECK((status='answered' AND answer_id IS NOT NULL AND answer_message_id IS NOT NULL AND answer_text IS NOT NULL
		AND answered_at IS NOT NULL AND withdrawn_at IS NULL AND (answer_option_index IS NOT NULL)=COALESCE(question_json->>'permission',0))
		OR (status<>'answered' AND answer_id IS NULL AND answer_message_id IS NULL AND answer_text IS NULL
		AND answer_option_index IS NULL AND answers_json IS NULL AND answered_at IS NULL AND native_reply_state=''
		AND (status='withdrawn')=(withdrawn_at IS NOT NULL))),
	FOREIGN KEY(chat_id,turn_id) REFERENCES direct_turns(chat_id,id) ON DELETE CASCADE,
	FOREIGN KEY(chat_id,source_message_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE,
	FOREIGN KEY(chat_id,answer_message_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS direct_question_history ON direct_questions(chat_id,created_at,id);
CREATE INDEX IF NOT EXISTS direct_question_open ON direct_questions(created_at,id) WHERE status='open';
CREATE INDEX IF NOT EXISTS direct_question_answers ON direct_questions(answered_at,id) WHERE status='answered';
CREATE INDEX IF NOT EXISTS direct_question_turn ON direct_questions(turn_id) WHERE status='open';
CREATE TRIGGER IF NOT EXISTS withdraw_retired_direct_questions AFTER INSERT ON retired_direct_chats BEGIN
	UPDATE direct_questions SET status='withdrawn',withdrawn_at=strftime('%Y-%m-%dT%H:%M:%f000000Z','now')
		WHERE chat_id=NEW.chat_id AND status='open';
END;
`

const directDecisionSelect = `SELECT d.id,COALESCE(c.project_id,''),'',COALESCE(h.project_name,p.name,''),'','',
	CASE WHEN d.status='answered' THEN 'saved' ELSE '' END,
	b.name,'',0,'','',0,'','decision','direct_chat',d.status,d.source_message_id,'',d.turn_id,
	d.version,d.question_json,COALESCE(d.answer_id,''),COALESCE(d.answer_text,''),d.answer_option_index,COALESCE(d.answer_message_id,''),
	d.created_at,d.expires_at,d.answered_at,d.withdrawn_at,d.native_reply_state,d.answers_json,NULL,c.id,c.title,c.bot_id
	FROM direct_questions d JOIN direct_chats c ON c.id=d.chat_id` + directChatVisibility

func (r repository) DirectDecision(id domain.ID) (domain.Decision, error) {
	return readOne(r, scanDecision, directDecisionSelect+` AND d.id=?`, defaultWorkspaceID, domain.LocalUser, id)
}

func (r repository) DirectDecisions(chat domain.ID, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	return readPage(r, scanDecision, q, func(d domain.Decision) []string { return timeKey(d.CreatedAt, d.ID) },
		directDecisionSelect+` AND d.chat_id=?`, "d.created_at, d.id", defaultWorkspaceID, domain.LocalUser, chat)
}

func (r repository) InsertDirectQuestion(d domain.Decision) error {
	return r.change(`INSERT INTO direct_questions(id,chat_id,turn_id,source_message_id,version,question_json,created_at,expires_at)
		SELECT ?,?,?,?,?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=?)`,
		domain.PreconditionFailed, d.ID, d.DirectChatID, d.AuthorTurnID, d.SourceMessageID, d.Version, asJSON(d.Question),
		stamp(d.CreatedAt), optionalTime(d.ExpiresAt), d.DirectChatID)
}

func (r repository) AnswerDirectQuestion(d domain.Decision) error {
	var answers any
	if len(d.Answers) > 0 {
		answers = asJSON(d.Answers)
	}
	return r.change(`UPDATE direct_questions SET status='answered',answer_id=?,answer_message_id=?,answer_text=?,
		answer_option_index=?,answers_json=?,answered_at=?
		WHERE id=? AND chat_id=? AND turn_id=? AND source_message_id=? AND version=? AND status='open'
		AND (expires_at IS NULL OR expires_at>?) AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=direct_questions.chat_id)`,
		domain.PreconditionFailed, d.AnswerID, d.AnswerMessageID, d.AnswerText, d.AnswerOptionIndex, answers, optionalTime(d.AnsweredAt),
		d.ID, d.DirectChatID, d.AuthorTurnID, d.SourceMessageID, d.Version, nowUTC())
}

func (r repository) RecordDirectReply(d domain.Decision, next domain.NativeReplyState) error {
	return r.change(`UPDATE direct_questions SET native_reply_state=?
		WHERE id=? AND chat_id=? AND turn_id=? AND answer_id=? AND status='answered' AND native_reply_state=?
		AND (?<>'sending' OR expires_at IS NULL OR expires_at>?)
		AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=direct_questions.chat_id)`,
		domain.PreconditionFailed, next, d.ID, d.DirectChatID, d.AuthorTurnID, d.AnswerID, d.NativeReplyState, next, nowUTC())
}

func (r repository) WithdrawDirectQuestions(turn, id domain.ID, at time.Time) ([]domain.ID, error) {
	query, args := optionalFilter(`UPDATE direct_questions SET status='withdrawn',withdrawn_at=?
		WHERE turn_id=? AND status='open'`, "id", id, []any{stamp(at), turn})
	return readList(r, func(s scanner) (id domain.ID, err error) {
		err = s.Scan(&id)
		return
	}, query+` RETURNING id`, args...)
}
