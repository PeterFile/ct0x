package store

import "agentworkspace/internal/domain"

const botMemorySchema = botMemoryCandidateSchema + experienceMemorySchema + `
CREATE TABLE IF NOT EXISTS bot_memory_indexes (
	bot_id TEXT NOT NULL REFERENCES bots(id),
	revision TEXT NOT NULL REFERENCES bot_document_versions(revision),
	index_json TEXT NOT NULL CHECK(json_valid(index_json)),
	PRIMARY KEY(bot_id,revision)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS bot_memory_guards (
	bot_id TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	revision TEXT NOT NULL,
	body_start INTEGER NOT NULL,
	body_end INTEGER NOT NULL,
	item_json TEXT NOT NULL CHECK(json_valid(item_json)),
	PRIMARY KEY(bot_id,fingerprint),
	FOREIGN KEY(bot_id,revision) REFERENCES bot_memory_indexes(bot_id,revision)
) STRICT, WITHOUT ROWID;
`

func (r repository) MemoryIndexed(bot domain.ID) (bool, error) {
	var indexed bool
	err := r.tx.QueryRowContext(r.ctx, `SELECT EXISTS(SELECT 1 FROM bot_memory_indexes WHERE bot_id=?)`, bot).Scan(&indexed)
	return indexed, dbError(err)
}

func (r repository) MemoryIndex(bot domain.ID, revision string) (domain.MemoryIndex, error) {
	return readOne(r, func(s scanner) (index domain.MemoryIndex, err error) {
		err = s.Scan(jsonInto(&index))
		return
	}, `SELECT index_json FROM bot_memory_indexes WHERE bot_id=? AND revision=?`, bot, revision)
}

func (r repository) InsertMemoryIndex(bot domain.ID, revision string, index domain.MemoryIndex) error {
	return r.exec(`INSERT INTO bot_memory_indexes(bot_id,revision,index_json) VALUES(?,?,?)`, bot, revision, asJSON(index))
}

func (r repository) MemoryGuards(bot domain.ID) ([]domain.MemoryItem, error) {
	return readList(r, func(s scanner) (item domain.MemoryItem, err error) {
		err = s.Scan(jsonInto(&item), &item.Content)
		return
	}, `SELECT g.item_json,substr(CAST(d.content AS BLOB),g.body_start+1,g.body_end-g.body_start)
		FROM bot_memory_guards g JOIN bot_document_versions d ON d.revision=g.revision
		WHERE g.bot_id=?`, bot)
}

func (r repository) SaveMemoryGuard(bot domain.ID, revision, fingerprint string, e domain.MemoryEntry) error {
	return r.exec(`INSERT INTO bot_memory_guards(bot_id,fingerprint,revision,body_start,body_end,item_json)
		VALUES(?,?,?,?,?,?) ON CONFLICT(bot_id,fingerprint) DO UPDATE SET
		revision=excluded.revision,body_start=excluded.body_start,body_end=excluded.body_end,item_json=excluded.item_json
		WHERE json_extract(excluded.item_json,'$.issue') IS NULL`,
		bot, fingerprint, revision, e.BodyStart, e.BodyEnd, asJSON(e.MemoryItem))
}
