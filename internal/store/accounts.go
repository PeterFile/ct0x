package store

import "agentworkspace/internal/domain"

const accountSchema = `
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
