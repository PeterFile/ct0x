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

const botSelect = `SELECT id,workspace_id,COALESCE(template_profile_id,''),name,defaults_json,created_at,updated_at
	FROM bots WHERE workspace_id=?`

func scanBot(s scanner) (b domain.Bot, err error) {
	err = s.Scan(&b.ID, &b.WorkspaceID, &b.TemplateProfileID, &b.Name, jsonInto(&b.BotDefaults), when(&b.CreatedAt), when(&b.UpdatedAt))
	return
}

func (r repository) Bots(q domain.PageQuery) (domain.Page[domain.Bot], error) {
	return readPage(r, scanBot, q, func(b domain.Bot) []string { return []string{b.Name, string(b.ID)} },
		botSelect, "name, id", defaultWorkspaceID)
}

func (r repository) Bot(id domain.ID) (domain.Bot, error) {
	return readOne(r, scanBot, botSelect+` AND id=?`, defaultWorkspaceID, id)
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
