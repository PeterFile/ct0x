package store

import "agentworkspace/internal/domain"

const directBotPartsSchema = `
CREATE TABLE IF NOT EXISTS direct_bot_parts (
    chat_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    start INTEGER NOT NULL CHECK(start>=0),
    length INTEGER NOT NULL CHECK(length>0),
    bot_id TEXT NOT NULL,
    PRIMARY KEY(chat_id,message_id,start),
    FOREIGN KEY(chat_id,message_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
`

func (r repository) RecordDirectBotParts(m domain.Message, parts []domain.DirectBotSpan) error {
	end := 0
	for _, p := range parts {
		if p.Start < end || p.Length <= 0 || p.Start > len(m.Content) || p.Length > len(m.Content)-p.Start || p.BotID == "" {
			return domain.PreconditionFailed
		}
		err := r.change(`INSERT INTO direct_bot_parts(chat_id,message_id,start,length,bot_id)
            SELECT ?1,?2,?3,?4,?5 FROM direct_messages m JOIN direct_chats c ON c.id=m.chat_id
            JOIN bots b ON b.id=?5 AND b.workspace_id=c.workspace_id
            WHERE m.chat_id=?1 AND m.id=?2 AND m.content=?6 AND m.source_kind=?7 AND m.sender_id=?8
            AND ((m.source_kind='platform' AND m.sender_id=?9) OR (m.source_kind='member' AND m.sender_id=c.bot_id))
            AND length(m.content)>=?3+?4 AND substr(m.content,?3+1,?4)=b.name
            AND NOT EXISTS(SELECT 1 FROM direct_inherited_messages i WHERE i.chat_id=m.chat_id AND i.message_id=m.id)
            AND NOT EXISTS(SELECT 1 FROM direct_bot_parts old WHERE old.chat_id=?1 AND old.message_id=?2 AND old.start+old.length>?3)`,
			domain.PreconditionFailed, m.DirectChatID, m.ID, p.Start, p.Length, p.BotID, m.Content, m.SourceKind, m.SenderID, domain.Platform)
		if err != nil {
			return err
		}
		end = p.Start + p.Length
	}
	return nil
}

func (r repository) DirectBotParts(chat domain.ID, items []domain.Message) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]domain.ID, len(items))
	index := make(map[domain.ID]int, len(items))
	for i, m := range items {
		if m.DirectChatID != chat {
			return domain.PreconditionFailed
		}
		index[m.ID] = i
		ids[i] = m.ID
	}
	type part struct {
		message domain.ID
		domain.DirectBotSpan
	}
	parts, err := readList(r, func(row scanner) (p part, err error) {
		err = row.Scan(&p.message, &p.Start, &p.Length, &p.BotID)
		return
	}, `SELECT p.message_id,p.start,p.length,COALESCE(b.id,'') FROM direct_bot_parts p
        JOIN direct_messages m ON m.chat_id=p.chat_id AND m.id=p.message_id
        JOIN direct_chats c ON c.id=p.chat_id
        LEFT JOIN bots b ON b.workspace_id=c.workspace_id AND b.id=p.bot_id AND b.name=substr(m.content,p.start+1,p.length)
        WHERE p.chat_id=?1 AND p.message_id IN (SELECT value FROM json_each(?2))
        AND ((m.source_kind='platform' AND m.sender_id=?3) OR (m.source_kind='member' AND m.sender_id=c.bot_id))
        AND NOT EXISTS(SELECT 1 FROM direct_inherited_messages i WHERE i.chat_id=m.chat_id AND i.message_id=m.id)
        AND NOT EXISTS(SELECT 1 FROM retired_direct_chats t WHERE t.chat_id=m.chat_id)
        ORDER BY p.message_id,p.start`, chat, asJSON(ids), domain.Platform)
	if err != nil {
		return err
	}
	for _, p := range parts {
		i := index[p.message]
		items[i].DirectBotParts = append(items[i].DirectBotParts, p.DirectBotSpan)
	}
	return nil
}
