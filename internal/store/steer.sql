CREATE TABLE message_steers (
    message_id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE RESTRICT,
    member_id TEXT NOT NULL,
    generation INTEGER NOT NULL CHECK(generation > 0),
    claim_token TEXT NOT NULL CHECK(claim_token <> ''),
    native_session_id TEXT NOT NULL,
    native_turn_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('pending','sending','accepted','rejected','unknown')),
    updated_at TEXT NOT NULL,
    CHECK((native_session_id = '') = (native_turn_id = '')),
    CHECK(state <> 'accepted' OR native_turn_id <> ''),
    FOREIGN KEY(message_id, project_id, channel_id) REFERENCES messages(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(turn_id, project_id, channel_id, member_id) REFERENCES turns(id, project_id, channel_id, member_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_message_steers_state ON message_steers(state, updated_at, message_id);
CREATE INDEX idx_message_steers_channel ON message_steers(project_id, channel_id);
