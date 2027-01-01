package store

import "agentworkspace/internal/domain"

const botRelaySchema = `
CREATE TABLE IF NOT EXISTS bot_relay_versions (
    scope TEXT NOT NULL CHECK(scope IN ('primary','account')),
    subject TEXT NOT NULL,
    revision INTEGER NOT NULL CHECK(revision>0),
    PRIMARY KEY(scope,subject)
) STRICT, WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS relay_primary_change AFTER UPDATE OF bot_id ON workspace_primary_bots
WHEN NEW.bot_id<>OLD.bot_id BEGIN
    INSERT INTO bot_relay_versions VALUES('primary',NEW.workspace_id,1)
    ON CONFLICT(scope,subject) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS relay_account_add AFTER INSERT ON provider_accounts WHEN NEW.is_default=1 BEGIN
    INSERT INTO bot_relay_versions VALUES('account',NEW.provider_id,1)
    ON CONFLICT(scope,subject) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS relay_account_change AFTER UPDATE ON provider_accounts
WHEN NEW.is_default<>OLD.is_default OR (NEW.is_default=1 AND NEW.auth_revision<>OLD.auth_revision) BEGIN
    INSERT INTO bot_relay_versions VALUES('account',NEW.provider_id,1)
    ON CONFLICT(scope,subject) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS relay_account_remove AFTER DELETE ON provider_accounts WHEN OLD.is_default=1 BEGIN
    INSERT INTO bot_relay_versions VALUES('account',OLD.provider_id,1)
    ON CONFLICT(scope,subject) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS relay_primary_insert AFTER INSERT ON workspace_primary_bots BEGIN
    INSERT INTO bot_relay_versions VALUES('primary',NEW.workspace_id,1)
    ON CONFLICT(scope,subject) DO UPDATE SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS relay_primary_delete AFTER DELETE ON workspace_primary_bots BEGIN
    INSERT INTO bot_relay_versions VALUES('primary',OLD.workspace_id,1)
    ON CONFLICT(scope,subject) DO UPDATE SET revision=revision+1;
END;
CREATE TABLE IF NOT EXISTS bot_relays (
    id TEXT PRIMARY KEY,
    chat_id TEXT NOT NULL,
    sender_id TEXT NOT NULL REFERENCES bots(id),
    proposal_id TEXT NOT NULL UNIQUE CHECK(proposal_id<>id),
    work_key TEXT NOT NULL CHECK(length(work_key)=64),
    intent TEXT NOT NULL CHECK(length(intent)=64),
    grant_key TEXT NOT NULL CHECK(length(grant_key)=64),
    tasks_json TEXT NOT NULL CHECK(json_valid(tasks_json) AND json_array_length(tasks_json) BETWEEN 1 AND 4),
    state TEXT NOT NULL CHECK(state IN ('pending','running','stopping','succeeded','dismissed','failed','unknown')),
    created_at TEXT NOT NULL,
    FOREIGN KEY(chat_id,id) REFERENCES direct_messages(chat_id,id),
    FOREIGN KEY(chat_id,proposal_id) REFERENCES direct_messages(chat_id,id)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS bot_relay_active ON bot_relays(chat_id,intent) WHERE state IN ('pending','running','stopping','unknown');
CREATE UNIQUE INDEX IF NOT EXISTS bot_relay_work ON bot_relays(chat_id,work_key) WHERE state IN ('pending','running','stopping','unknown');
CREATE TABLE IF NOT EXISTS bot_relay_steps (
    progress_id TEXT PRIMARY KEY REFERENCES bot_handoffs(source_message_id),
    relay_id TEXT NOT NULL REFERENCES bot_relays(id),
    position INTEGER NOT NULL CHECK(position BETWEEN 1 AND 4),
    recipient_id TEXT NOT NULL REFERENCES bots(id),
    state TEXT NOT NULL CHECK(state IN ('running','succeeded','failed','unknown')),
    digest TEXT NOT NULL DEFAULT '',
    size INTEGER NOT NULL DEFAULT 0,
    CHECK((digest='' AND size=0) OR (state='succeeded' AND length(digest)=64 AND size BETWEEN 1 AND 1048576)),
    UNIQUE(relay_id,position),
    UNIQUE(relay_id,recipient_id)
) STRICT, WITHOUT ROWID;
`

func (r repository) RelayRoster(self domain.ID) ([]domain.BotRosterEntry, error) {
	return readList(r, scanBotRosterEntry, botRosterSelect+` ORDER BY b.id`, self, defaultWorkspaceID)
}

func (r repository) RelayVersions(workspace domain.ID, provider string) (primary, account int64, err error) {
	err = r.tx.QueryRowContext(r.ctx, `SELECT
        COALESCE((SELECT revision FROM bot_relay_versions WHERE scope='primary' AND subject=?),0),
        COALESCE((SELECT revision FROM bot_relay_versions WHERE scope='account' AND subject=?),0)`, workspace, provider).Scan(&primary, &account)
	return primary, account, dbError(err)
}

const relaySelect = `SELECT id,chat_id,sender_id,proposal_id,intent,work_key,grant_key,tasks_json,state,created_at FROM bot_relays WHERE chat_id=? AND id=`

func (r repository) relay(chat, id domain.ID, query string) (domain.BotRelay, error) {
	plan, err := readOne(r, func(row scanner) (p domain.BotRelay, err error) {
		err = row.Scan(&p.ID, &p.ChatID, &p.SenderID, &p.ProposalID, &p.Intent, &p.Work, &p.Grant, jsonInto(&p.Tasks), &p.State, when(&p.CreatedAt))
		return
	}, relaySelect+query, chat, id)
	if err != nil {
		return plan, err
	}
	plan.Dispatches, err = readList(r, func(row scanner) (d domain.RelayDispatch, err error) {
		err = row.Scan(&d.ProgressID, &d.RecipientID, &d.State, &d.Digest, &d.Size)
		return
	}, `SELECT progress_id,recipient_id,state,digest,size FROM bot_relay_steps WHERE relay_id=? ORDER BY position`, plan.ID)
	return plan, err
}

func (r repository) BotRelay(chat, id domain.ID) (domain.BotRelay, error) {
	return r.relay(chat, id, "?")
}

func (r repository) RelayForHandoff(chat, progress domain.ID) (domain.BotRelay, error) {
	return r.relay(chat, progress, `(SELECT relay_id FROM bot_relay_steps WHERE progress_id=?)`)
}

func (r repository) InsertBotRelay(p domain.BotRelay) error {
	return r.change(`INSERT INTO bot_relays(id,chat_id,sender_id,proposal_id,intent,work_key,grant_key,tasks_json,state,created_at)
        SELECT ?1,?2,?3,?4,?5,?6,?7,?8,'pending',?9
        WHERE NOT EXISTS(SELECT 1 FROM bot_relays WHERE chat_id=?2 AND (intent=?5 OR work_key=?6) AND state IN ('pending','running','stopping','unknown'))`,
		domain.Conflict, p.ID, p.ChatID, p.SenderID, p.ProposalID, p.Intent, p.Work, p.Grant, asJSON(p.Tasks), stamp(p.CreatedAt))
}

func (r repository) AdvanceBotRelay(id domain.ID, from, to string) error {
	return r.change(`UPDATE bot_relays SET state=?3 WHERE id=?1 AND state=?2 AND (
        (?2='pending' AND ?3 IN ('running','dismissed')) OR
        (?2='running' AND ?3 IN ('stopping','unknown','failed')) OR
        (?2='running' AND ?3='succeeded' AND json_array_length(tasks_json)=(SELECT count(*) FROM bot_relay_steps WHERE relay_id=?1 AND state='succeeded')) OR
        (?2='stopping' AND ?3 IN ('unknown','dismissed')) OR
        (?2='unknown' AND ?3='failed'))`, domain.Conflict, id, from, to)
}

func (r repository) BeginRelayDispatch(id domain.ID, pos int, d domain.RelayDispatch) error {
	return r.change(`INSERT INTO bot_relay_steps(progress_id,relay_id,position,recipient_id,state)
        SELECT ?1,?2,?3,?4,'running' FROM bot_relays p JOIN bot_handoffs h ON h.source_chat_id=p.chat_id AND h.source_message_id=?1
        WHERE p.id=?2 AND p.state='running' AND h.state='sent' AND p.sender_id=h.sender_id AND h.recipient_id=?4
        AND p.tasks_json->>(?3-1)->>'recipient_id'=?4 AND p.tasks_json->>(?3-1)->>'content'=h.content
        AND (SELECT count(*) FROM bot_relay_steps WHERE relay_id=?2 AND state='succeeded')=?3-1
        AND NOT EXISTS(SELECT 1 FROM bot_relay_steps WHERE relay_id=?2 AND (position>=?3 OR recipient_id=?4))`,
		domain.Conflict, d.ProgressID, id, pos, d.RecipientID)
}

func (r repository) FinishRelayDispatch(d domain.RelayDispatch, prior string) error {
	return r.change(`UPDATE bot_relay_steps SET state=?3,digest=?4,size=?5 WHERE progress_id=?1 AND state=?2
        AND ((?2='running' AND ?3 IN ('succeeded','unknown','failed')) OR (?2='unknown' AND ?3='failed'))`,
		domain.Conflict, d.ProgressID, prior, d.State, d.Digest, d.Size)
}

func (r repository) OpenHandoff(chat, recipient domain.ID, content string) (bool, error) {
	var active bool
	err := r.tx.QueryRowContext(r.ctx, `SELECT EXISTS(SELECT 1 FROM bot_handoffs WHERE source_chat_id=? AND recipient_id=? AND content=? AND state IN ('pending','sent','unknown'))`, chat, recipient, content).Scan(&active)
	return active, dbError(err)
}
