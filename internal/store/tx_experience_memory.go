package store

import "agentworkspace/internal/domain"

const experienceMemorySchema = `
CREATE TABLE IF NOT EXISTS experience_memory_sources (
	experience_id TEXT PRIMARY KEY REFERENCES project_experiences(id) ON DELETE CASCADE,
	bot_id TEXT NOT NULL,
	source_memory_id TEXT NOT NULL CHECK(source_memory_id <> ''),
	source_revision TEXT NOT NULL,
	system_receipt INTEGER NOT NULL CHECK(system_receipt IN (0,1)),
	FOREIGN KEY(bot_id,source_revision) REFERENCES bot_memory_indexes(bot_id,revision)
) STRICT, WITHOUT ROWID;
`

func (r repository) InsertExperienceMemorySource(id domain.ID, source domain.ExperienceMemorySource) error {
	return r.exec(`INSERT INTO experience_memory_sources(experience_id,bot_id,source_memory_id,source_revision,system_receipt)
		VALUES(?,?,?,?,?)`, id, source.BotID, source.SourceMemoryID, source.SourceRevision, source.SystemReceipt)
}

func (r repository) ExperienceMemorySources(ids []domain.ID) (map[domain.ID]domain.ExperienceMemorySource, error) {
	sources := make(map[domain.ID]domain.ExperienceMemorySource)
	rows, err := r.tx.QueryContext(r.ctx, `SELECT experience_id,bot_id,source_memory_id,source_revision,system_receipt
		FROM experience_memory_sources WHERE experience_id IN (SELECT value FROM json_each(?))`, jsonArray(ids))
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id domain.ID
		var source domain.ExperienceMemorySource
		if err := rows.Scan(&id, &source.BotID, &source.SourceMemoryID, &source.SourceRevision, &source.SystemReceipt); err != nil {
			return nil, dbError(err)
		}
		sources[id] = source
	}
	return sources, dbError(rows.Err())
}
