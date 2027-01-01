package store

import "agentworkspace/internal/domain"

const botSchema = `
CREATE TABLE IF NOT EXISTS bots (
	id TEXT PRIMARY KEY CHECK(id <> ''),
	workspace_id TEXT NOT NULL REFERENCES workspaces(id),
	template_profile_id TEXT REFERENCES agent_profiles(id),
	name TEXT NOT NULL CHECK(trim(name) <> ''),
	defaults_json TEXT NOT NULL CHECK(json_valid(defaults_json) AND json_type(defaults_json)='object'),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(workspace_id,name)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS bot_members (
	member_id TEXT PRIMARY KEY REFERENCES channel_members(id) ON DELETE CASCADE,
	bot_id TEXT NOT NULL REFERENCES bots(id),
	overrides_json TEXT NOT NULL CHECK(json_valid(overrides_json) AND json_type(overrides_json)='object'),
	avatar_json TEXT NOT NULL CHECK(json_valid(avatar_json) AND json_type(avatar_json)='object')
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_bot_members_bot ON bot_members(bot_id);
CREATE INDEX IF NOT EXISTS idx_wakeups_member ON wakeups(member_id);
CREATE INDEX IF NOT EXISTS idx_turns_wakeup ON turns(wakeup_id);
`

const primaryBotSchema = `
CREATE UNIQUE INDEX IF NOT EXISTS bot_workspace_identity ON bots(workspace_id,id);
CREATE TABLE IF NOT EXISTS workspace_primary_bots (
	workspace_id TEXT PRIMARY KEY,
	bot_id TEXT NOT NULL,
	FOREIGN KEY(workspace_id,bot_id) REFERENCES bots(workspace_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
INSERT INTO workspace_primary_bots(workspace_id,bot_id)
	SELECT w.id,b.id FROM workspaces w JOIN bots b ON b.id=(
		SELECT id FROM bots WHERE workspace_id=w.id ORDER BY created_at,id LIMIT 1)
	WHERE NOT EXISTS (SELECT 1 FROM workspace_primary_bots p WHERE p.workspace_id=w.id);
CREATE TRIGGER IF NOT EXISTS choose_first_bot AFTER INSERT ON bots
WHEN NOT EXISTS(SELECT 1 FROM workspace_primary_bots WHERE workspace_id=NEW.workspace_id) BEGIN
	INSERT INTO workspace_primary_bots VALUES(NEW.workspace_id,NEW.id);
END;
CREATE TRIGGER IF NOT EXISTS replace_primary_bot AFTER DELETE ON bots
WHEN NOT EXISTS(SELECT 1 FROM workspace_primary_bots WHERE workspace_id=OLD.workspace_id) BEGIN
	INSERT INTO workspace_primary_bots
		SELECT workspace_id,id FROM bots WHERE workspace_id=OLD.workspace_id ORDER BY created_at,id LIMIT 1;
END;
`

const botSelect = `SELECT b.id,b.workspace_id,COALESCE(b.template_profile_id,''),b.name,b.defaults_json,b.created_at,b.updated_at,p.bot_id IS NOT NULL
	FROM bots b LEFT JOIN workspace_primary_bots p ON p.workspace_id=b.workspace_id AND p.bot_id=b.id
	WHERE b.workspace_id=?`

func scanBot(s scanner) (b domain.Bot, err error) {
	err = s.Scan(&b.ID, &b.WorkspaceID, &b.TemplateProfileID, &b.Name, jsonInto(&b.BotDefaults), when(&b.CreatedAt), when(&b.UpdatedAt), &b.Primary)
	return
}

func (r repository) Bots(q domain.PageQuery) (domain.Page[domain.Bot], error) {
	return readPage(r, scanBot, q, func(b domain.Bot) []string { return []string{b.Name, string(b.ID)} },
		botSelect, "name, id", defaultWorkspaceID)
}

func (r repository) Bot(id domain.ID) (domain.Bot, error) {
	return readOne(r, scanBot, botSelect+` AND id=?`, defaultWorkspaceID, id)
}

const botRosterSelect = `SELECT b.id,b.name,COALESCE(b.defaults_json->>'$.public_role',''),p.bot_id IS NOT NULL,b.id=?1
	FROM bots caller JOIN bots b ON b.workspace_id=caller.workspace_id
	LEFT JOIN workspace_primary_bots p ON p.workspace_id=b.workspace_id AND p.bot_id=b.id
	WHERE caller.id=?1 AND caller.workspace_id=?2`

func scanBotRosterEntry(row scanner) (entry domain.BotRosterEntry, err error) {
	err = row.Scan(&entry.ID, &entry.Name, &entry.Role, &entry.Primary, &entry.Self)
	return
}

func (r repository) BotRoster(self domain.ID, message string) ([]domain.BotRosterEntry, error) {
	return readList(r, scanBotRosterEntry, botRosterSelect+`
		ORDER BY b.id=?1 DESC,p.bot_id IS NOT NULL DESC,
			CASE WHEN instr(lower(?3),lower(b.name))>0 THEN length(b.name) ELSE 0 END DESC,b.name,b.id LIMIT 64`,
		self, defaultWorkspaceID, message)
}

func (r repository) BotRosterByID(self domain.ID, ids []domain.ID) ([]domain.BotRosterEntry, error) {
	return readList(r, scanBotRosterEntry, botRosterSelect+` AND b.id IN (SELECT value FROM json_each(?3))`,
		self, defaultWorkspaceID, asJSON(ids))
}

func (r repository) ChannelBotPeers(scope domain.Scope, self domain.ID) ([]domain.ChannelBotPeer, error) {
	return readList(r, func(row scanner) (p domain.ChannelBotPeer, err error) {
		err = row.Scan(&p.MemberID, &p.Name, &p.Role, &p.Former)
		return
	}, `SELECT DISTINCT CASE WHEN m.status='active' THEN m.id ELSE '' END AS peer_id,
		CASE WHEN m.status='active' THEN m.name ELSE '' END,
		CASE WHEN m.status='active' THEN COALESCE(b.defaults_json->>'$.public_role','') ELSE '' END, m.status='left'
		FROM channel_members m JOIN bot_members bm ON bm.member_id=m.id JOIN bots b ON b.id=bm.bot_id
		WHERE m.project_id=? AND m.channel_id=? AND bm.bot_id<>? ORDER BY peer_id`, scope.ProjectID, scope.ChannelID, self)
}

func (r repository) PrimaryBot() (domain.Bot, error) {
	return readOne(r, scanBot, botSelect+` AND p.bot_id IS NOT NULL`, defaultWorkspaceID)
}

func (r repository) SetPrimaryBot(id domain.ID) error {
	return r.change(`UPDATE workspace_primary_bots SET bot_id=? WHERE workspace_id=?
		AND EXISTS(SELECT 1 FROM bots WHERE workspace_id=? AND id=?)`, domain.NotFound,
		id, defaultWorkspaceID, defaultWorkspaceID, id)
}

func (r repository) SaveBot(b domain.Bot) error {
	return r.change(`INSERT INTO bots(id,workspace_id,template_profile_id,name,defaults_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
		name=excluded.name,defaults_json=excluded.defaults_json,updated_at=excluded.updated_at
		WHERE workspace_id=excluded.workspace_id`, domain.NotFound,
		b.ID, b.WorkspaceID, nullZero(b.TemplateProfileID), b.Name, asJSON(b.BotDefaults), stamp(b.CreatedAt), stamp(b.UpdatedAt))
}

func (r repository) ActiveBotMembers(scope domain.Scope, id domain.ID) ([]domain.Member, error) {
	query := memberRows + ` WHERE bot_id IS NOT NULL AND status='active'`
	query, args := optionalFilter(query, "bot_id", id, nil)
	query, args = optionalFilter(query, "project_id", scope.ProjectID, args)
	query, args = optionalFilter(query, "channel_id", scope.ChannelID, args)
	return readList(r, scanMember, query+" ORDER BY bot_id", args...)
}

func (r repository) bindBot(m domain.Member) error {
	return r.change(`INSERT INTO bot_members(member_id,bot_id,overrides_json,avatar_json)
		SELECT ?,b.id,?,? FROM bots b JOIN projects p ON p.workspace_id=b.workspace_id
		WHERE p.id=? AND b.id=? AND NOT EXISTS (
			SELECT 1 FROM bot_members bm JOIN channel_members cm ON cm.id=bm.member_id
			WHERE bm.bot_id=b.id AND cm.project_id=p.id AND cm.channel_id=? AND cm.status='active' AND cm.id<>?
		)
		ON CONFLICT(member_id) DO UPDATE SET overrides_json=excluded.overrides_json,avatar_json=excluded.avatar_json
		WHERE bot_id=excluded.bot_id`, domain.Conflict,
		m.ID, asJSON(m.BotOverrides), asJSON(m.Avatar), m.ProjectID, m.BotID, m.ChannelID, m.ID)
}
