package store

import (
	"agentworkspace/internal/domain"
)

const directRoutineSchema = `
CREATE TABLE IF NOT EXISTS direct_routine_inputs (
    turn_id TEXT PRIMARY KEY REFERENCES direct_turns(id) ON DELETE CASCADE,
    request_json TEXT NOT NULL CHECK(json_valid(request_json))
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS direct_routines (
    chat_id TEXT NOT NULL,
    reply_id TEXT PRIMARY KEY,
    turn_id TEXT UNIQUE REFERENCES direct_turns(id) ON DELETE CASCADE,
    source_id TEXT NOT NULL,
    bot_version TEXT NOT NULL,
    plan_json TEXT NOT NULL CHECK(json_valid(plan_json)),
    notice_id TEXT UNIQUE,
    FOREIGN KEY(chat_id,reply_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE,
    FOREIGN KEY(chat_id,source_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE,
    FOREIGN KEY(chat_id,notice_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
`

func (r repository) RecordDirectRoutineInput(id domain.ID, input domain.DirectRoutineInput) error {
	return r.exec(`INSERT INTO direct_routine_inputs(turn_id,request_json) VALUES(?,?)`, id, asJSON(input))
}

func (r repository) DirectRoutineInput(id domain.ID) (domain.DirectRoutineInput, error) {
	return readOne(r, func(row scanner) (in domain.DirectRoutineInput, err error) {
		err = row.Scan(jsonInto(&in))
		return
	}, `SELECT COALESCE((SELECT request_json FROM direct_routine_inputs WHERE turn_id=?),'{}')`, id)
}

func (r repository) DirectRoutine(chat, message domain.ID) (domain.DirectRoutine, error) {
	return readOne(r, func(row scanner) (p domain.DirectRoutine, err error) {
		err = row.Scan(jsonInto(&p), when(&p.BotVersion), &p.SourceTurnID)
		return
	}, `SELECT plan_json,bot_version,COALESCE(turn_id,'') FROM direct_routines WHERE chat_id=?
        AND (reply_id=? OR (notice_id=? AND plan_json->>'$.state' IN ('created','updated')))
        AND NOT EXISTS(SELECT 1 FROM direct_browser_reads b WHERE b.turn_id=direct_routines.turn_id)`, chat, message, message)
}

func (r repository) InsertDirectRoutine(p domain.DirectRoutine) error {
	return r.exec(`INSERT INTO direct_routines(chat_id,reply_id,turn_id,source_id,bot_version,plan_json)
        VALUES(?,?,?,?,?,?)`, p.ChatID, p.MessageID, nullZero(p.SourceTurnID), p.SourceID, stamp(p.BotVersion), asJSON(p))
}

func (r repository) ResolveDirectRoutine(p domain.DirectRoutine, review domain.ID) error {
	return r.change(`UPDATE direct_routines SET plan_json=?,notice_id=? WHERE chat_id=? AND reply_id=?
        AND plan_json->>'$.state'='pending' AND plan_json->>'$.review_id'=?`, domain.PreconditionFailed,
		asJSON(p), nullZero(p.NoticeID), p.ChatID, p.MessageID, review)
}
