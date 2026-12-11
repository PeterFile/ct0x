CREATE TABLE root_budget_deliveries (
    delivery_id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    root_message_id TEXT NOT NULL,
    actor_id TEXT NOT NULL,
    recipient_id TEXT NOT NULL,
    discussion_hops INTEGER NOT NULL CHECK(discussion_hops >= 0),
    delegation_depth INTEGER NOT NULL CHECK(delegation_depth >= 0),
    directed INTEGER NOT NULL CHECK(directed IN (0,1)),
    FOREIGN KEY(delivery_id, project_id, channel_id, recipient_id)
        REFERENCES deliveries(id, project_id, channel_id, recipient_member_id) ON DELETE CASCADE,
    FOREIGN KEY(root_message_id, project_id, channel_id)
        REFERENCES messages(id, project_id, channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_root_budget_origin ON root_budget_deliveries(project_id, channel_id, root_message_id);
