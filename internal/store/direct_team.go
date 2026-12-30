package store

import (
	"time"

	"agentworkspace/internal/domain"
)

const directTeamSchema = `
CREATE TABLE IF NOT EXISTS direct_input_origins (
	turn_id TEXT PRIMARY KEY REFERENCES direct_turns(id) ON DELETE CASCADE,
	origin TEXT NOT NULL CHECK(origin IN ('local','remote','scheduled','unverified')),
	task_key TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS repeated_direct_inputs ON direct_input_origins(task_key) WHERE task_key<>'';

CREATE TABLE IF NOT EXISTS direct_team_plans (
	turn_id TEXT PRIMARY KEY REFERENCES direct_turns(id) ON DELETE CASCADE,
	chat_id TEXT NOT NULL,
	reply_id TEXT NOT NULL UNIQUE,
	bot_version TEXT NOT NULL,
	state TEXT NOT NULL CHECK(state IN ('pending','created','dismissed')),
	expires_at TEXT NOT NULL,
	model_json TEXT NOT NULL CHECK(json_valid(model_json)),
	bots_json TEXT NOT NULL CHECK(json_valid(bots_json)),
	FOREIGN KEY(chat_id,reply_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
`

func (r repository) RecordDirectInput(id domain.ID, origin domain.DirectInputOrigin, taskKey string) error {
	return r.exec(`INSERT INTO direct_input_origins(turn_id,origin,task_key) VALUES(?,?,?)`, id, origin, taskKey)
}

func (r repository) RepeatedDirectTask(turn domain.DirectTurn, since time.Time) (bool, error) {
	return readOne(r, func(row scanner) (match bool, err error) {
		err = row.Scan(&match)
		return
	}, `WITH matching AS (
    SELECT t.id,t.created_at,t.receipt_json
    FROM direct_input_origins o JOIN direct_turns t ON o.turn_id=t.id
    WHERE o.origin='local' AND o.task_key<>'' AND o.task_key=(
        SELECT i.task_key FROM direct_input_origins i WHERE i.turn_id=? AND i.origin='local')
    AND t.chat_id=? AND t.state='succeeded' AND t.input_sequence<?
    )
    SELECT NOT EXISTS(SELECT 1 FROM matching m WHERE EXISTS(SELECT 1 FROM direct_team_plans p WHERE p.turn_id=m.id)
        OR EXISTS(SELECT 1 FROM direct_routines p WHERE p.turn_id=m.id))
    AND (SELECT count(*)=2 FROM (SELECT id FROM matching WHERE created_at>=?
        AND receipt_json->>'$.provider.outcome'='model_response'
        AND COALESCE(receipt_json->>'$.interruption','')=''
        AND COALESCE(receipt_json->>'$.write_evidence','')<>'input_not_sent' LIMIT 3))`, turn.ID, turn.ChatID, turn.ContextThrough, stamp(since))
}

func (r repository) BotNameInUse(name string) (bool, error) {
	return readOne(r, func(row scanner) (used bool, err error) {
		err = row.Scan(&used)
		return
	}, `SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=? AND name=?)`, defaultWorkspaceID, name)
}

func (r repository) DirectTeamPlan(chat, message domain.ID) (domain.DirectTeamPlan, error) {
	return readOne(r, func(row scanner) (plan domain.DirectTeamPlan, err error) {
		plan.ChatID, plan.MessageID = chat, message
		err = row.Scan(&plan.SourceTurnID, when(&plan.SourceVersion), &plan.State, when(&plan.ExpiresAt),
			jsonInto(&plan.Model), jsonInto(&plan.Bots))
		return
	}, `SELECT turn_id,bot_version,state,expires_at,model_json,bots_json FROM direct_team_plans
		WHERE chat_id=? AND reply_id=?`, chat, message)
}

func (r repository) InsertDirectTeamPlan(p domain.DirectTeamPlan) error {
	return r.exec(`INSERT INTO direct_team_plans(turn_id,chat_id,reply_id,bot_version,state,expires_at,model_json,bots_json)
		VALUES(?,?,?,?,?,?,?,?)`, p.SourceTurnID, p.ChatID, p.MessageID, stamp(p.SourceVersion),
		p.State, stamp(p.ExpiresAt), asJSON(p.Model), asJSON(p.Bots))
}

func (r repository) ResolveDirectTeamPlan(p domain.DirectTeamPlan) error {
	return r.change(`UPDATE direct_team_plans SET state=?,bots_json=? WHERE turn_id=? AND chat_id=? AND reply_id=? AND state='pending'`,
		domain.PreconditionFailed, p.State, asJSON(p.Bots), p.SourceTurnID, p.ChatID, p.MessageID)
}
