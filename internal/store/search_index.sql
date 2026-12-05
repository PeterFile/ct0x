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

CREATE TABLE search_pending_experiences (
    experience_id TEXT PRIMARY KEY NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE search_experience_documents (
    id INTEGER PRIMARY KEY,
    experience_id TEXT NOT NULL UNIQUE
) STRICT;

CREATE INDEX search_experience_thread ON project_experiences(thread_id, id);
CREATE INDEX search_experience_page_scope ON project_experiences(project_id, channel_id, confirmed_at, id);
CREATE INDEX search_skill_page ON skill_snapshots(name, id);

CREATE VIRTUAL TABLE search_message_trigram USING fts5(
    body, scope, tokenize='trigram case_sensitive 1', content='', contentless_delete=1
);
CREATE VIRTUAL TABLE search_message_short USING fts5(
    terms, tokenize='ascii', content='', contentless_delete=1, detail=none
);
CREATE VIRTUAL TABLE search_skill_trigram USING fts5(
    name, description, tokenize='trigram case_sensitive 1', content='', contentless_delete=1
);
CREATE VIRTUAL TABLE search_skill_short USING fts5(
    terms, tokenize='ascii', content='', contentless_delete=1, detail=none
);

CREATE VIRTUAL TABLE search_experience_trigram USING fts5(
    problem, decision, component, applicable_version, conditions, replacement_version, issue_id, scope,
    tokenize='trigram case_sensitive 1', content='', contentless_delete=1
);
CREATE VIRTUAL TABLE search_experience_short USING fts5(
    terms, tokenize='ascii', content='', contentless_delete=1, detail=none
);

CREATE VIRTUAL TABLE search_skill_short_vocab USING fts5vocab(search_skill_short, 'row');
CREATE VIRTUAL TABLE search_experience_short_vocab USING fts5vocab(search_experience_short, 'row');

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

CREATE TRIGGER search_experience_insert AFTER INSERT ON project_experiences
BEGIN
    INSERT INTO search_pending_experiences(experience_id) VALUES(NEW.id) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER search_experience_terms_update
AFTER UPDATE OF id, project_id, channel_id, thread_id, problem, decision, component, applicable_version, conditions, replacement_version
ON project_experiences
WHEN OLD.id IS NOT NEW.id OR OLD.project_id IS NOT NEW.project_id OR OLD.channel_id IS NOT NEW.channel_id
  OR OLD.thread_id IS NOT NEW.thread_id OR OLD.problem IS NOT NEW.problem OR OLD.decision IS NOT NEW.decision
  OR OLD.component IS NOT NEW.component OR OLD.applicable_version IS NOT NEW.applicable_version
  OR OLD.conditions IS NOT NEW.conditions OR OLD.replacement_version IS NOT NEW.replacement_version
BEGIN
    INSERT INTO search_pending_experiences(experience_id) VALUES(OLD.id), (NEW.id) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER search_experience_delete AFTER DELETE ON project_experiences
BEGIN
    INSERT INTO search_pending_experiences(experience_id) VALUES(OLD.id) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER search_experience_issue_update AFTER UPDATE OF issue_id ON threads
WHEN OLD.issue_id IS NOT NEW.issue_id
BEGIN
    INSERT INTO search_pending_experiences(experience_id)
    SELECT id FROM project_experiences WHERE thread_id=NEW.id ON CONFLICT DO NOTHING;
END;
