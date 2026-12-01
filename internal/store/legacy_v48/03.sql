
CREATE UNIQUE INDEX conversations_delivery_identity ON conversations(id, group_id, member_id, topic_id);
CREATE TABLE messages (
    id TEXT PRIMARY KEY NOT NULL,
    group_id TEXT NOT NULL REFERENCES groups(id),
    topic_id TEXT NOT NULL DEFAULT '',
    sender_id TEXT NOT NULL,
    content TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE(id, group_id, topic_id)
);
CREATE INDEX messages_group_created_id ON messages(group_id, created_at DESC, id DESC);
CREATE TABLE deliveries (
    id TEXT PRIMARY KEY NOT NULL,
    message_id TEXT NOT NULL,
    conversation_id TEXT NOT NULL,
    recipient_id TEXT NOT NULL,
    group_id TEXT NOT NULL,
    topic_id TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'queued' CHECK(state IN ('queued', 'accepted', 'failed')),
    turn_id TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    FOREIGN KEY(message_id, group_id, topic_id) REFERENCES messages(id, group_id, topic_id),
    FOREIGN KEY(conversation_id, group_id, recipient_id, topic_id) REFERENCES conversations(id, group_id, member_id, topic_id),
    UNIQUE(message_id, recipient_id)
);
