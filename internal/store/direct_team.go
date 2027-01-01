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
CREATE TABLE IF NOT EXISTS direct_team_groups (
	turn_id TEXT PRIMARY KEY REFERENCES direct_team_plans(turn_id) ON DELETE CASCADE,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL UNIQUE
) STRICT, WITHOUT ROWID;
`

func (r repository) RecordDirectInput(id domain.ID, origin domain.DirectInputOrigin, taskKey string) error {
	return r.exec(`INSERT INTO direct_input_origins(turn_id,origin,task_key) VALUES(?,?,?)`, id, origin, taskKey)
}

func (r repository) RepeatedDirectTask(turn domain.DirectTurn, since time.Time) (bool, error) {
	if turn.BrowserRead != nil || turn.Origin != domain.DirectLocalInput {
		return false, nil
	}
	rows, err := r.tx.QueryContext(r.ctx, `SELECT t.id,m.content,(p.turn_id IS NOT NULL OR a.turn_id IS NOT NULL)
        FROM direct_input_origins o JOIN direct_turns t ON o.turn_id=t.id
        JOIN direct_messages m ON m.chat_id=t.chat_id AND m.sequence=t.input_sequence
        LEFT JOIN direct_team_plans p ON p.turn_id=t.id
        LEFT JOIN direct_routines a ON a.turn_id=t.id
        WHERE o.origin='local' AND o.task_key<>'' AND o.task_key=(
            SELECT i.task_key FROM direct_input_origins i WHERE i.turn_id=?1 AND i.origin='local'
            AND NOT EXISTS(SELECT 1 FROM direct_browser_reads b WHERE b.turn_id=i.turn_id))
        AND NOT EXISTS(SELECT 1 FROM direct_browser_reads b WHERE b.turn_id=t.id)
        AND t.chat_id=?2 AND m.sender_id=?4 AND m.source_kind='local_user_chat' AND m.reply_to IS NULL
        AND NOT EXISTS(SELECT 1 FROM direct_inherited_messages i WHERE i.chat_id=t.chat_id AND i.message_id=m.id)
        AND NOT EXISTS(SELECT 1 FROM direct_attachments f WHERE f.chat_id=t.chat_id AND f.source_message_id=m.id)
        AND ((t.id=?1 AND t.input_sequence=?3 AND m.id=?5)
        OR (t.input_sequence<?3 AND t.state='succeeded' AND (
            p.turn_id IS NOT NULL OR a.turn_id IS NOT NULL OR (
            t.created_at>=?6 AND t.receipt_json->>'$.provider.outcome'='model_response'
            AND COALESCE(t.receipt_json->>'$.interruption','')=''
            AND COALESCE(t.receipt_json->>'$.write_evidence','')<>'input_not_sent'))))`,
		turn.ID, turn.ChatID, turn.ContextThrough, domain.LocalUser, turn.MessageID, stamp(since))
	if err != nil {
		return false, dbError(err)
	}
	defer rows.Close()
	seen := false
	prior := 0
	for rows.Next() {
		var id domain.ID
		var content string
		var proposed bool
		if err := rows.Scan(&id, &content, &proposed); err != nil {
			return false, dbError(err)
		}
		if domain.ReportedBotRequest(content) {
			continue
		}
		if id == turn.ID {
			seen = true
			continue
		}
		if proposed {
			return false, nil
		}
		prior++
		if prior >= 3 {
			return false, nil
		}
	}
	return seen && prior == 2, dbError(rows.Err())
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
		var group domain.DirectTeamGroup
		err = row.Scan(&plan.SourceTurnID, when(&plan.SourceVersion), &plan.State, when(&plan.ExpiresAt),
			jsonInto(&plan.Model), jsonInto(&plan.Bots), &group.ProjectID, &group.ChannelID, &group.Name)
		if group.ChannelID != "" {
			if group.Name == "" {
				group.Scope = domain.Scope{}
			}
			plan.Group = &group
		}
		return
	}, `SELECT t.turn_id,t.bot_version,t.state,t.expires_at,t.model_json,t.bots_json,
		COALESCE(g.project_id,''),COALESCE(g.channel_id,''),COALESCE(c.name,'')
		FROM direct_team_plans t LEFT JOIN direct_team_groups g ON g.turn_id=t.turn_id
		LEFT JOIN projects p ON p.id=g.project_id AND p.archived_at IS NULL AND p.workspace_id=?
		LEFT JOIN bot_groups b ON b.channel_id=g.channel_id
		LEFT JOIN channels c ON c.id=b.channel_id AND c.project_id=p.id AND c.archived_at IS NULL
		WHERE t.chat_id=? AND t.reply_id=?
		AND NOT EXISTS(SELECT 1 FROM direct_browser_reads br WHERE br.turn_id=t.turn_id)`, defaultWorkspaceID, chat, message)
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

func (r repository) LinkDirectTeamGroup(turn domain.ID, scope domain.Scope) error {
	return r.change(`INSERT INTO direct_team_groups(turn_id,project_id,channel_id)
		SELECT t.turn_id,c.project_id,c.id FROM direct_team_plans t
		JOIN channels c ON c.id=? AND c.project_id=? JOIN bot_groups b ON b.channel_id=c.id
		WHERE t.turn_id=? AND t.state='created'`, domain.Conflict, scope.ChannelID, scope.ProjectID, turn)
}
