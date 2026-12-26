package store

import (
	"errors"
	"strconv"

	"agentworkspace/internal/domain"
)

const botDocumentSchema = `
CREATE TABLE IF NOT EXISTS bot_document_versions (
	seq INTEGER PRIMARY KEY,
	document TEXT NOT NULL CHECK(document <> ''),
	revision TEXT NOT NULL UNIQUE CHECK(revision <> ''),
	parent_revision TEXT NOT NULL,
	restore_revision TEXT NOT NULL,
	content TEXT NOT NULL,
	missing INTEGER NOT NULL,
	file_json TEXT NOT NULL CHECK(json_valid(file_json)),
	origin TEXT NOT NULL CHECK(origin IN ('initial','disk','editor','restore','conflict')),
	conflict INTEGER NOT NULL,
	updated_at TEXT NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS idx_bot_document_history ON bot_document_versions(document,seq);

CREATE TABLE IF NOT EXISTS bot_document_writes (
	document TEXT PRIMARY KEY CHECK(document <> ''),
	operation TEXT NOT NULL,
	intent_json TEXT NOT NULL CHECK(json_valid(intent_json))
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS bot_document_backups (
	seq INTEGER PRIMARY KEY,
	document TEXT NOT NULL CHECK(document <> ''),
	operation TEXT NOT NULL,
	file_json TEXT NOT NULL CHECK(json_valid(file_json)),
	UNIQUE(document,operation)
) STRICT;
CREATE INDEX IF NOT EXISTS idx_bot_document_backups ON bot_document_backups(document,seq);
`

const documentVersions = `SELECT seq,revision,parent_revision,restore_revision,content,missing,file_json,origin,conflict,updated_at
	FROM bot_document_versions WHERE document=?`

func scanBotDocument(key domain.BotDocumentKey) decode[domain.BotDocument] {
	return func(s scanner) (d domain.BotDocument, err error) {
		d.BotDocumentKey = key
		err = s.Scan(&d.Sequence, &d.Revision, &d.ParentRevision, &d.RestoreRevision, &d.Content, &d.Missing, jsonInto(&d.File), &d.Origin, &d.Conflict, when(&d.UpdatedAt))
		return
	}
}

func (r repository) BotDocumentVersion(key domain.BotDocumentKey, revision string) (domain.BotDocument, error) {
	if revision == "" {
		return readOne(r, scanBotDocument(key), documentVersions+` ORDER BY seq DESC LIMIT 1`, key.RelativePath())
	}
	return readOne(r, scanBotDocument(key), documentVersions+` AND revision=?`, key.RelativePath(), revision)
}

func (r repository) BotDocumentVersions(key domain.BotDocumentKey, q domain.PageQuery) (domain.Page[domain.BotDocument], error) {
	return readPage(r, scanBotDocument(key), q, func(d domain.BotDocument) []string {
		return []string{strconv.FormatInt(d.Sequence, 10)}
	}, documentVersions, "seq", key.RelativePath())
}

func (r repository) InsertDocumentVersion(d domain.BotDocument) error {
	return r.exec(`INSERT INTO bot_document_versions
		(document,revision,parent_revision,restore_revision,content,missing,file_json,origin,conflict,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, d.RelativePath(), d.Revision, d.ParentRevision, d.RestoreRevision, d.Content,
		d.Missing, asJSON(d.File), d.Origin, d.Conflict, stamp(d.UpdatedAt))
}

func (r repository) PendingDocumentWrite(key domain.BotDocumentKey) (*domain.DocumentWrite, error) {
	intent, err := readOne(r, func(s scanner) (intent domain.DocumentWrite, err error) {
		err = s.Scan(jsonInto(&intent))
		return
	}, `SELECT intent_json FROM bot_document_writes WHERE document=?`, key.RelativePath())
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	return &intent, err
}

func (r repository) SaveDocumentWrite(key domain.BotDocumentKey, intent domain.DocumentWrite) error {
	return r.change(`INSERT INTO bot_document_writes(document,operation,intent_json) VALUES(?,?,?)
		ON CONFLICT(document) DO UPDATE SET intent_json=excluded.intent_json
		WHERE operation=excluded.operation`, domain.Conflict, key.RelativePath(), intent.Request.RecordID, asJSON(intent))
}

func (r repository) FinishDocumentWrite(key domain.BotDocumentKey, operation domain.ID) error {
	return r.change(`DELETE FROM bot_document_writes WHERE document=? AND operation=?`, domain.Conflict, key.RelativePath(), operation)
}

func (r repository) DocumentBackups(key domain.BotDocumentKey, before int64, count int) ([]domain.DocumentBackup, error) {
	return readList(r, func(s scanner) (b domain.DocumentBackup, err error) {
		err = s.Scan(&b.Sequence, &b.Operation, jsonInto(&b.File))
		return
	}, `SELECT seq,operation,file_json FROM bot_document_backups
		WHERE document=? AND (?=0 OR seq<?) ORDER BY seq DESC LIMIT ?`, key.RelativePath(), before, before, count)
}

func (r repository) SaveDocumentBackup(key domain.BotDocumentKey, backup domain.DocumentBackup) error {
	return r.exec(`INSERT INTO bot_document_backups(document,operation,file_json) VALUES(?,?,?)
		ON CONFLICT(document,operation) DO UPDATE SET file_json=excluded.file_json`,
		key.RelativePath(), backup.Operation, asJSON(backup.File))
}
