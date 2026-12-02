CREATE TABLE IF NOT EXISTS decision_reporters (
    decision_id TEXT NOT NULL REFERENCES decisions(id) ON DELETE RESTRICT,
    decision_version INTEGER NOT NULL CHECK(decision_version > 0),
    member_id TEXT NOT NULL REFERENCES channel_members(id) ON DELETE RESTRICT,
    turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE RESTRICT,
    source_message_id TEXT NOT NULL UNIQUE REFERENCES messages(id) ON DELETE RESTRICT,
    superseded_version INTEGER CHECK(superseded_version > decision_version),
    PRIMARY KEY(decision_id, decision_version, member_id)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX IF NOT EXISTS idx_decision_reporters_current ON decision_reporters(decision_id, member_id)
    WHERE superseded_version IS NULL;

CREATE TRIGGER IF NOT EXISTS decision_reporters_supersede AFTER UPDATE OF question_json ON decisions
    WHEN OLD.question_json <> NEW.question_json
BEGIN
    UPDATE decision_reporters SET superseded_version=NEW.version WHERE decision_id=NEW.id AND superseded_version IS NULL;
END;
