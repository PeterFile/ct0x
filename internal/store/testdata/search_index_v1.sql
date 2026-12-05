CREATE TABLE search_pending_messages (
    sequence INTEGER PRIMARY KEY
) STRICT;

CREATE TABLE search_pending_skills (
    skill_id TEXT PRIMARY KEY NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE search_skill_documents (
    id INTEGER PRIMARY KEY,
    skill_id TEXT NOT NULL UNIQUE
) STRICT;

CREATE VIRTUAL TABLE search_message_trigram USING fts5(
    body, scope, tokenize='trigram case_sensitive 1', content='', contentless_delete=1
);
CREATE VIRTUAL TABLE search_message_han USING fts5(
    terms, tokenize='unicode61', content='', contentless_delete=1, detail=none
);
CREATE VIRTUAL TABLE search_skill_trigram USING fts5(
    name, description, tokenize='trigram case_sensitive 1', content='', contentless_delete=1
);
CREATE VIRTUAL TABLE search_skill_han USING fts5(
    terms, tokenize='unicode61', content='', contentless_delete=1, detail=none
);

CREATE TRIGGER search_message_insert AFTER INSERT ON messages
BEGIN
    INSERT INTO search_pending_messages(sequence) VALUES(NEW.sequence) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER search_skill_insert AFTER INSERT ON skill_snapshots
BEGIN
    INSERT INTO search_pending_skills(skill_id) VALUES(NEW.id) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER search_skill_terms_update AFTER UPDATE OF name, metadata_json ON skill_snapshots
WHEN OLD.name <> NEW.name OR json_extract(OLD.metadata_json,'$.description') IS NOT json_extract(NEW.metadata_json,'$.description')
BEGIN
    INSERT INTO search_pending_skills(skill_id) VALUES(NEW.id) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER search_skill_delete AFTER DELETE ON skill_snapshots
BEGIN
    INSERT INTO search_pending_skills(skill_id) VALUES(OLD.id) ON CONFLICT DO NOTHING;
END;
