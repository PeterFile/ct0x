package store

import "agentworkspace/internal/domain"

const botCheckinSchema = `
CREATE TABLE IF NOT EXISTS bot_checkins (
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	kind TEXT NOT NULL CHECK(kind IN ('welcome','channel','direct')),
	source_id TEXT NOT NULL,
	dismissed INTEGER NOT NULL DEFAULT 0 CHECK(dismissed IN (0,1)),
	PRIMARY KEY(workspace_id,kind,source_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS bot_checkins_source ON bot_checkins(kind,source_id);
CREATE TRIGGER IF NOT EXISTS checkin_first_bot AFTER INSERT ON workspace_primary_bots BEGIN
	INSERT INTO bot_checkins(workspace_id,kind,source_id) VALUES(NEW.workspace_id,'welcome',NEW.workspace_id) ON CONFLICT DO NOTHING;
END;
CREATE TRIGGER IF NOT EXISTS checkin_channel AFTER INSERT ON decisions WHEN NEW.recipient_id='user' AND NEW.status='open' BEGIN
	INSERT OR IGNORE INTO bot_checkins(workspace_id,kind,source_id)
	SELECT workspace_id,'channel',NEW.id FROM projects WHERE id=NEW.project_id;
END;
CREATE TRIGGER IF NOT EXISTS checkin_direct AFTER INSERT ON direct_questions WHEN NEW.status='open' BEGIN
	INSERT OR IGNORE INTO bot_checkins(workspace_id,kind,source_id)
	SELECT workspace_id,'direct',NEW.id FROM direct_chats WHERE id=NEW.chat_id AND owner_id='user';
END;
CREATE TRIGGER IF NOT EXISTS checkin_remove_channel AFTER DELETE ON decisions BEGIN
	DELETE FROM bot_checkins WHERE kind='channel' AND source_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS checkin_remove_direct AFTER DELETE ON direct_questions BEGIN
	DELETE FROM bot_checkins WHERE kind='direct' AND source_id=OLD.id;
END;
INSERT OR IGNORE INTO bot_checkins(workspace_id,kind,source_id)
	SELECT workspace_id,'welcome',workspace_id FROM workspace_primary_bots
	UNION ALL SELECT p.workspace_id,'channel',d.id FROM decisions d JOIN projects p ON p.id=d.project_id
		WHERE d.recipient_id='user' AND d.status='open'
	UNION ALL SELECT c.workspace_id,'direct',d.id FROM direct_questions d JOIN direct_chats c ON c.id=d.chat_id
		WHERE c.owner_id='user' AND d.status='open';
`

func (r repository) BotCheckinPending(k domain.BotCheckinKey) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM bot_checkins WHERE workspace_id=? AND kind=? AND source_id=? AND dismissed=0)`,
		defaultWorkspaceID, k.Kind, k.ID)
}

func (r repository) DismissBotCheckin(k domain.BotCheckinKey) error {
	return r.change(`UPDATE bot_checkins SET dismissed=1 WHERE workspace_id=? AND kind=? AND source_id=? AND dismissed=0`,
		domain.PreconditionFailed, defaultWorkspaceID, k.Kind, k.ID)
}
