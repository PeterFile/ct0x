package store

import "agentworkspace/internal/domain"

const accountSchema = `
CREATE TABLE IF NOT EXISTS account_policies (
 owner_kind TEXT NOT NULL CHECK (owner_kind IN ('member','profile')),
 owner_id TEXT NOT NULL,
 account_id TEXT NOT NULL CHECK (account_id <> ''),
 PRIMARY KEY(owner_kind, owner_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS provider_accounts (
    id TEXT PRIMARY KEY,
    provider_id TEXT NOT NULL CHECK (provider_id IN ('codex','claude','pi')),
    label TEXT NOT NULL COLLATE NOCASE,
    priority INTEGER NOT NULL CHECK (priority > 0),
    paused INTEGER NOT NULL CHECK (paused IN (0,1)),
    is_default INTEGER NOT NULL CHECK (is_default IN (0,1) AND paused + is_default <= 1),
    revision INTEGER NOT NULL CHECK (revision > 0),
    auth_revision INTEGER NOT NULL CHECK (auth_revision > 0),
    UNIQUE(provider_id, label)
);
CREATE UNIQUE INDEX IF NOT EXISTS provider_default_account ON provider_accounts(provider_id) WHERE is_default=1;
`

const accountColumns = "id, provider_id, label, priority, paused, is_default, revision, auth_revision"

func scanAccount(row scanner) (domain.ProviderAccount, error) {
	var a domain.ProviderAccount
	err := row.Scan(&a.ID, &a.ProviderID, &a.Label, &a.Priority, &a.Paused, &a.Default, &a.Revision, &a.AuthRevision)
	return a, err
}

func (r repository) ProviderAccount(id domain.ID) (domain.ProviderAccount, error) {
	return readOne(r, scanAccount, `SELECT `+accountColumns+` FROM provider_accounts WHERE id=?`, id)
}

func (r repository) ProviderAccounts() ([]domain.ProviderAccount, error) {
	return readList(r, scanAccount, `SELECT `+accountColumns+` FROM provider_accounts ORDER BY provider_id,priority,id`)
}

func (r repository) SaveProviderAccount(a domain.ProviderAccount) error {
	return r.exec(`INSERT INTO provider_accounts (`+accountColumns+`) VALUES (?,?,?,?,?,?,?,?)
        ON CONFLICT(id) DO UPDATE SET label=excluded.label, priority=excluded.priority, paused=excluded.paused,
        is_default=excluded.is_default, revision=excluded.revision, auth_revision=excluded.auth_revision`,
		a.ID, a.ProviderID, a.Label, a.Priority, a.Paused, a.Default, a.Revision, a.AuthRevision)
}

func (r repository) DeleteProviderAccount(id domain.ID) error {
	return r.exec(`DELETE FROM provider_accounts WHERE id=?`, id)
}

func (r repository) SaveAccountPolicy(kind string, owner domain.ID, policy domain.AccountPolicy) error {
	if policy.AccountID == "" {
		return r.exec(`DELETE FROM account_policies WHERE owner_kind=? AND owner_id=?`, kind, owner)
	}
	return r.exec(`INSERT INTO account_policies (owner_kind,owner_id,account_id) VALUES(?,?,?)
 ON CONFLICT(owner_kind,owner_id) DO UPDATE SET account_id=excluded.account_id`, kind, owner, policy.AccountID)
}

func (r repository) AccountAssignments() ([]domain.AccountAssignment, error) {
	return readList(r, func(row scanner) (a domain.AccountAssignment, err error) {
		err = row.Scan(&a.AccountID, &a.OwnerID, &a.Kind, &a.Name, &a.Channel, &a.Fixed)
		return
	}, `WITH owners(id,kind,name,channel,provider_id) AS (
 SELECT m.id,'member',m.name,c.name,m.provider_id FROM channel_members m
 JOIN channels c ON m.channel_id=c.id AND m.project_id=c.project_id
 JOIN projects p ON p.id=m.project_id WHERE m.status='active' AND p.node_id=(SELECT id FROM execution_nodes WHERE is_default=1)
 UNION ALL
 SELECT id,'profile',name,'',provider_id FROM agent_profiles WHERE archived_at IS NULL
 )
 SELECT a.id,o.id,o.kind,o.name,o.channel,b.account_id IS NOT NULL
 FROM owners o LEFT JOIN account_policies b ON b.owner_kind=o.kind AND b.owner_id=o.id
 JOIN provider_accounts a ON a.provider_id=o.provider_id AND
 (a.id=b.account_id OR (b.account_id IS NULL AND a.is_default=1))
 ORDER BY o.kind,o.channel,o.name,o.id`)
}
