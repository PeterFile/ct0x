package store

import "agentworkspace/internal/domain"

const directLookupSchema = `
CREATE TABLE IF NOT EXISTS direct_bot_lookups (
	chat_id TEXT NOT NULL,
	input_id TEXT NOT NULL UNIQUE,
	reply_id TEXT PRIMARY KEY,
	state TEXT NOT NULL CHECK(state IN ('found','missing','ambiguous')),
	name TEXT NOT NULL CHECK(trim(name)<>''),
	bot_id TEXT,
	CHECK(input_id<>reply_id AND (state='found')=(bot_id IS NOT NULL)),
	FOREIGN KEY(chat_id,input_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE,
	FOREIGN KEY(chat_id,reply_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
`

func (r repository) DirectLookupNames(chat domain.ID) ([]domain.BotRosterEntry, error) {
	return readList(r, func(row scanner) (entry domain.BotRosterEntry, err error) {
		err = row.Scan(&entry.ID, &entry.Name)
		return
	}, `SELECT b.id,b.name FROM direct_chats c
	JOIN workspace_primary_bots p ON p.workspace_id=c.workspace_id AND p.bot_id=c.bot_id
	JOIN bots b ON b.workspace_id=p.workspace_id
	WHERE c.id=? AND c.workspace_id=? AND c.owner_id=?`, chat, defaultWorkspaceID, domain.LocalUser)
}

func (r repository) InsertDirectLookup(input domain.ID, lookup domain.DirectLookup) error {
	return r.exec(`INSERT INTO direct_bot_lookups(chat_id,input_id,reply_id,state,name,bot_id) VALUES(?,?,?,?,?,?)`,
		lookup.ChatID, input, lookup.MessageID, lookup.State, lookup.Name, nullZero(lookup.BotID))
}

func (r repository) DirectLookup(chat, reply domain.ID) (domain.DirectLookup, error) {
	return readOne(r, func(row scanner) (lookup domain.DirectLookup, err error) {
		lookup.ChatID, lookup.MessageID = chat, reply
		err = row.Scan(&lookup.State, &lookup.Name, &lookup.BotID, &lookup.PublicRole)
		if err == nil && lookup.State == domain.LookupFound && lookup.BotID == "" {
			lookup.State = domain.LookupChanged
		}
		return
	}, `SELECT l.state,l.name,COALESCE(b.id,''),COALESCE(b.defaults_json->>'$.public_role','')
	FROM direct_bot_lookups l JOIN direct_chats c ON c.id=l.chat_id
	JOIN workspace_primary_bots p ON p.workspace_id=c.workspace_id AND p.bot_id=c.bot_id
	JOIN direct_messages u ON u.chat_id=c.id AND u.id=l.input_id AND u.sender_id=c.owner_id AND u.source_kind='local_user_chat'
	JOIN direct_messages m ON m.chat_id=c.id AND m.id=l.reply_id AND m.sender_id=? AND m.source_kind='platform'
	LEFT JOIN bots b ON b.id=l.bot_id AND b.name=l.name AND b.workspace_id=c.workspace_id
	WHERE c.id=? AND l.reply_id=? AND c.workspace_id=? AND c.owner_id=?`,
		domain.Platform, chat, reply, defaultWorkspaceID, domain.LocalUser)
}
