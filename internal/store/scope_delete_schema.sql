CREATE TABLE audit_projects (
    project_id TEXT PRIMARY KEY NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE audit_channels (
    project_id TEXT NOT NULL REFERENCES audit_projects(project_id) ON DELETE RESTRICT,
    channel_id TEXT NOT NULL UNIQUE,
    PRIMARY KEY(project_id, channel_id)
) STRICT, WITHOUT ROWID;

INSERT INTO audit_projects SELECT id FROM projects;
INSERT INTO audit_channels SELECT project_id,id FROM channels;

CREATE TRIGGER record_project_identity AFTER INSERT ON projects
BEGIN INSERT INTO audit_projects(project_id) VALUES(NEW.id); END;

CREATE TRIGGER record_channel_identity AFTER INSERT ON channels
BEGIN INSERT INTO audit_channels(project_id,channel_id) VALUES(NEW.project_id,NEW.id); END;

CREATE TABLE sequence_high_water (
    name TEXT PRIMARY KEY NOT NULL,
    value INTEGER NOT NULL CHECK(value >= 0)
) STRICT, WITHOUT ROWID;

CREATE TABLE scope_r8_audit_events (
    seq INTEGER PRIMARY KEY,
    id TEXT NOT NULL UNIQUE CHECK(id <> ''),
    project_id TEXT REFERENCES audit_projects(project_id) ON DELETE RESTRICT,
    channel_id TEXT,
    actor_id TEXT NOT NULL CHECK(actor_id <> ''),
    event_type TEXT NOT NULL CHECK(event_type <> ''),
    entity_type TEXT NOT NULL CHECK(entity_type <> ''),
    entity_id TEXT NOT NULL CHECK(entity_id <> ''),
    payload_json TEXT NOT NULL CHECK(json_valid(payload_json)),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    CHECK(channel_id IS NULL OR project_id IS NOT NULL),
    FOREIGN KEY(project_id, channel_id) REFERENCES audit_channels(project_id, channel_id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE scope_r8_task_dependencies (
    task_id TEXT NOT NULL,
    dependency_task_id TEXT NOT NULL CHECK(task_id <> dependency_task_id),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    source_project_id TEXT NOT NULL,
    source_channel_id TEXT NOT NULL,
    cross_scope_authorized_by TEXT,
    ready_when TEXT NOT NULL DEFAULT 'accepted' CHECK(ready_when IN ('submitted', 'verified', 'accepted')),
    pinned_dependency_revision INTEGER CHECK(pinned_dependency_revision IS NULL OR pinned_dependency_revision > 0),
    pinned_submission_id TEXT,
    pinned_artifact_id TEXT,
    pinned_version_id TEXT,
    rebound_from_version_id TEXT,
    rebound_by TEXT,
    rebound_at TEXT,
    rebind_decision_id TEXT,
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    source_loss_receipt TEXT REFERENCES audit_events(id) ON DELETE RESTRICT,
    live_task_id TEXT GENERATED ALWAYS AS (CASE WHEN source_loss_receipt IS NULL THEN dependency_task_id END) VIRTUAL,
    live_submission_id TEXT GENERATED ALWAYS AS (CASE WHEN source_loss_receipt IS NULL THEN pinned_submission_id END) VIRTUAL,
    live_rebound_version_id TEXT GENERATED ALWAYS AS (CASE WHEN source_loss_receipt IS NULL THEN rebound_from_version_id END) VIRTUAL,
    PRIMARY KEY(task_id, dependency_task_id),
    CHECK((pinned_submission_id IS NULL) = (pinned_dependency_revision IS NULL)),
    CHECK((pinned_artifact_id IS NULL) = (pinned_version_id IS NULL)),
    CHECK(pinned_artifact_id IS NULL OR pinned_submission_id IS NOT NULL),
    CHECK(CASE WHEN source_project_id = project_id AND source_channel_id = channel_id THEN cross_scope_authorized_by IS NULL
        ELSE cross_scope_authorized_by IS 'user' AND pinned_version_id IS NOT NULL END),
    CHECK((rebound_from_version_id IS NULL AND rebound_by IS NULL AND rebound_at IS NULL AND rebind_decision_id IS NULL)
       OR (pinned_submission_id IS NOT NULL AND rebound_by IS 'user' AND rebound_at IS NOT NULL)),
    FOREIGN KEY(task_id, project_id, channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(live_task_id, source_project_id, source_channel_id) REFERENCES tasks(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(live_submission_id, live_task_id, source_project_id, source_channel_id, pinned_dependency_revision)
        REFERENCES submissions(id, task_id, project_id, channel_id, task_revision) ON DELETE RESTRICT,
    FOREIGN KEY(live_submission_id, pinned_artifact_id, pinned_version_id)
        REFERENCES submission_artifacts(submission_id, artifact_id, version_id) ON DELETE RESTRICT,
    FOREIGN KEY(live_rebound_version_id, source_project_id, source_channel_id)
        REFERENCES artifact_versions(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(rebind_decision_id, project_id, channel_id)
        REFERENCES decisions(id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;

CREATE TABLE scope_r8_artifact_read_grants (
    id TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    delivery_id TEXT,
    message_id TEXT,
    recipient_member_id TEXT NOT NULL,
    source_project_id TEXT NOT NULL,
    source_channel_id TEXT NOT NULL,
    artifact_id TEXT NOT NULL,
    version_id TEXT NOT NULL,
    authorized_by TEXT NOT NULL DEFAULT 'user' CHECK(authorized_by = 'user'),
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'revoked')),
    created_at TEXT NOT NULL CHECK(created_at <> ''),
    revoked_at TEXT,
    source_loss_receipt TEXT REFERENCES audit_events(id) ON DELETE RESTRICT,
    live_version_id TEXT GENERATED ALWAYS AS (CASE WHEN source_loss_receipt IS NULL THEN version_id END) VIRTUAL,
    CHECK(source_loss_receipt IS NULL OR status = 'revoked'),
    CHECK((status = 'revoked') = (revoked_at IS NOT NULL)),
    FOREIGN KEY(thread_id, project_id, channel_id) REFERENCES threads(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(delivery_id, project_id, channel_id, thread_id, recipient_member_id)
        REFERENCES deliveries(id, project_id, channel_id, thread_id, recipient_member_id) ON DELETE RESTRICT,
    FOREIGN KEY(message_id, project_id, channel_id, thread_id)
        REFERENCES messages(id, project_id, channel_id, thread_id) ON DELETE RESTRICT,
    FOREIGN KEY(recipient_member_id, project_id, channel_id)
        REFERENCES channel_members(id, project_id, channel_id) ON DELETE RESTRICT,
    FOREIGN KEY(live_version_id, artifact_id, source_project_id, source_channel_id)
        REFERENCES artifact_versions(id, artifact_id, project_id, channel_id) ON DELETE RESTRICT
) STRICT, WITHOUT ROWID;
