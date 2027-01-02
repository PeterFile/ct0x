package store

import "agentworkspace/internal/domain"

const conversationSchema = `
CREATE TABLE IF NOT EXISTS conversation_pins (
	channel_id TEXT UNIQUE REFERENCES channels(id) ON DELETE CASCADE,
	direct_chat_id TEXT UNIQUE REFERENCES direct_chats(id) ON DELETE CASCADE,
	CHECK((channel_id IS NULL) <> (direct_chat_id IS NULL))
) STRICT;
CREATE TABLE IF NOT EXISTS bot_primary_chats (
	bot_id TEXT NOT NULL REFERENCES bots(id),
	owner_id TEXT NOT NULL,
	chat_id TEXT NOT NULL UNIQUE REFERENCES direct_chats(id) ON DELETE CASCADE,
	PRIMARY KEY(bot_id,owner_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS direct_chat_first ON direct_chats(workspace_id,owner_id,bot_id,created_at,id);
CREATE INDEX IF NOT EXISTS direct_message_latest ON direct_messages(chat_id,created_at DESC,sequence DESC);
CREATE INDEX IF NOT EXISTS channel_message_latest ON messages(project_id,channel_id,created_at DESC,sequence DESC)
	WHERE background=0;
CREATE INDEX IF NOT EXISTS channel_user_latest ON messages(project_id,channel_id,created_at DESC,sequence DESC)
	WHERE background=0 AND subarea_id IS NULL AND source_kind='local_user_chat' AND sender_id='user';
INSERT INTO bot_primary_chats(bot_id,owner_id,chat_id)
	SELECT b.id,'user',d.id FROM bots b JOIN direct_chats d ON d.id=(
		SELECT c.id FROM direct_chats c
		WHERE c.workspace_id=b.workspace_id AND c.owner_id='user' AND c.bot_id=b.id
			AND NOT EXISTS(SELECT 1 FROM direct_branches br WHERE br.chat_id=c.id)
			AND NOT EXISTS(SELECT 1 FROM bot_handoffs h WHERE h.delivery_chat_id=c.id)
		ORDER BY c.created_at,c.id LIMIT 1)
	WHERE NOT EXISTS(SELECT 1 FROM bot_primary_chats a WHERE a.bot_id=b.id AND a.owner_id='user')
	ON CONFLICT(bot_id,owner_id) DO NOTHING;
`

const conversationOrder = `
SELECT channel_id,direct_chat_id,pinned,last_message_at,last_user_message_at FROM (
	SELECT c.id AS channel_id,'' AS direct_chat_id,pin.channel_id IS NOT NULL AS pinned,c.created_at,
		(SELECT created_at FROM messages WHERE project_id=c.project_id AND channel_id=c.id AND background=0
			ORDER BY created_at DESC,sequence DESC LIMIT 1) AS last_message_at,
		(SELECT created_at FROM messages WHERE project_id=c.project_id AND channel_id=c.id AND background=0
			AND subarea_id IS NULL AND source_kind='local_user_chat' AND sender_id='user'
			ORDER BY created_at DESC,sequence DESC LIMIT 1) AS last_user_message_at
	FROM projects p JOIN channels c ON c.project_id=p.id
	LEFT JOIN conversation_pins pin ON pin.channel_id=c.id
	WHERE p.workspace_id=?
	UNION ALL
	SELECT '',c.id,pin.direct_chat_id IS NOT NULL,c.created_at,
		(SELECT created_at FROM visible_direct_messages WHERE chat_id=c.id ORDER BY created_at DESC,sequence DESC LIMIT 1),NULL
	FROM direct_chats c LEFT JOIN conversation_pins pin ON pin.direct_chat_id=c.id` + directChatVisibility + `
) ORDER BY COALESCE(last_message_at,created_at) DESC,channel_id,direct_chat_id`

const botConversations = `
SELECT x.id,x.name,COALESCE(x.defaults_json->>'$.role',''),COALESCE(x.defaults_json->>'$.public_role',''),COALESCE(x.defaults_json->>'$.provider_id',''),COALESCE(x.defaults_json->>'$.model',''),x.defaults_json->'$.avatar',p.bot_id IS NOT NULL,COALESCE(d.id,''),a.chat_id IS NOT NULL AND d.id IS NULL,
	COALESCE((SELECT substr(content,1,120) FROM visible_direct_messages WHERE chat_id=d.id ORDER BY created_at DESC,sequence DESC LIMIT 1),'')
FROM bots x LEFT JOIN workspace_primary_bots p ON p.workspace_id=x.workspace_id AND p.bot_id=x.id
LEFT JOIN bot_primary_chats a ON a.bot_id=x.id AND a.owner_id=?
LEFT JOIN direct_chats d ON d.id=(SELECT c.id FROM direct_chats c` + directChatVisibility + `
	AND c.id=a.chat_id AND c.bot_id=x.id)
WHERE x.workspace_id=? ORDER BY p.bot_id IS NOT NULL DESC,x.name,x.id`

func (r repository) Conversations() (domain.Conversations, error) {
	var result domain.Conversations
	channels, err := readList(r, scanChannel, channelList+` WHERE c.project_id IN (SELECT id FROM projects WHERE workspace_id=?)`, defaultWorkspaceID)
	if err != nil {
		return result, err
	}
	byID := make(map[domain.ID]*domain.Channel, len(channels))
	for i := range channels {
		byID[channels[i].ID] = &channels[i]
	}
	result.Items, err = readList(r, func(row scanner) (item domain.Conversation, err error) {
		var channel domain.ID
		err = row.Scan(&channel, &item.DirectChatID, &item.Pinned, maybeWhen(&item.LastMessageAt), maybeWhen(&item.LastUserMessageAt))
		item.Channel = byID[channel]
		return
	}, conversationOrder, defaultWorkspaceID, defaultWorkspaceID, domain.LocalUser)
	if err != nil {
		return result, err
	}
	result.Bots, err = readList(r, func(row scanner) (b domain.BotConversation, err error) {
		err = row.Scan(&b.ID, &b.Name, &b.Role, &b.PublicRole, &b.ProviderID, &b.Model, jsonInto(&b.Avatar), &b.Primary, &b.PrimaryChatID, &b.PrimaryUnavailable, &b.LastMessage)
		return
	}, botConversations, domain.LocalUser, defaultWorkspaceID, domain.LocalUser, defaultWorkspaceID)
	return result, err
}

func (r repository) PrimaryChatID(bot domain.ID) (domain.ID, error) {
	return readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT COALESCE(a.chat_id,'') FROM bots b LEFT JOIN bot_primary_chats a ON a.bot_id=b.id AND a.owner_id=?
		WHERE b.workspace_id=? AND b.id=?`, domain.LocalUser, defaultWorkspaceID, bot)
}

func (r repository) SetConversationPin(pin domain.ConversationPin) (bool, error) {
	q := `INSERT INTO conversation_pins(channel_id,direct_chat_id) VALUES(?,?) ON CONFLICT DO NOTHING`
	if !*pin.Pinned {
		q = `DELETE FROM conversation_pins WHERE channel_id=? OR direct_chat_id=?`
	}
	result, err := r.tx.ExecContext(r.ctx, q, nullZero(pin.ChannelID), nullZero(pin.DirectChatID))
	if err != nil {
		return false, dbError(err)
	}
	n, err := result.RowsAffected()
	return n != 0, dbError(err)
}
