package store

import (
	"encoding/json"
	"errors"

	"agentworkspace/internal/domain"
)

const quotaSchema = `
CREATE TABLE IF NOT EXISTS quota_settings (
	id INTEGER PRIMARY KEY CHECK(id=1),
	monitoring INTEGER NOT NULL CHECK(monitoring IN (0,1)),
	threshold INTEGER NOT NULL CHECK(threshold BETWEEN 1 AND 94)
);
CREATE TABLE IF NOT EXISTS account_quotas (
	provider_id TEXT NOT NULL,
	account_id TEXT NOT NULL,
	auth_revision INTEGER NOT NULL,
	snapshot TEXT NOT NULL,
	alerts TEXT NOT NULL,
	PRIMARY KEY (provider_id, account_id)
);
CREATE TRIGGER IF NOT EXISTS delete_account_quota AFTER DELETE ON provider_accounts BEGIN
	DELETE FROM account_quotas WHERE account_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS expire_account_quota AFTER UPDATE OF auth_revision ON provider_accounts
WHEN OLD.auth_revision<>NEW.auth_revision BEGIN
	DELETE FROM account_quotas WHERE account_id=OLD.id;
END;
`

func (r repository) QuotaSettings() (domain.QuotaSettings, error) {
	settings, err := readOne(r, func(row scanner) (domain.QuotaSettings, error) {
		var v domain.QuotaSettings
		err := row.Scan(&v.Monitoring, &v.Threshold)
		return v, err
	}, `SELECT monitoring, threshold FROM quota_settings WHERE id=1`)
	if errors.Is(err, domain.NotFound) {
		return domain.QuotaSettings{Monitoring: true, Threshold: 80}, nil
	}
	return settings, err
}

func (r repository) SaveQuotaSettings(v domain.QuotaSettings) error {
	return r.exec(`INSERT INTO quota_settings(id, monitoring, threshold) VALUES(1,?,?)
		ON CONFLICT(id) DO UPDATE SET monitoring=excluded.monitoring, threshold=excluded.threshold`, v.Monitoring, v.Threshold)
}

func (r repository) AccountQuota(provider string, account domain.ID, revision int64) (domain.AccountQuota, error) {
	return readOne(r, func(row scanner) (domain.AccountQuota, error) {
		var q domain.AccountQuota
		err := row.Scan(jsonInto(&q), jsonInto(&q.Alerts))
		return q, err
	}, `SELECT snapshot,alerts FROM account_quotas WHERE provider_id=? AND account_id=? AND auth_revision=?`, provider, account, revision)
}

func (r repository) SaveAccountQuota(q domain.AccountQuota) error {
	data, err := json.Marshal(q)
	if err != nil {
		return err
	}
	alerts, err := json.Marshal(q.Alerts)
	if err != nil {
		return err
	}
	return r.exec(`INSERT INTO account_quotas(provider_id, account_id,auth_revision,snapshot,alerts) VALUES(?,?,?,?,?)
		ON CONFLICT(provider_id,account_id) DO UPDATE SET auth_revision=excluded.auth_revision,snapshot=excluded.snapshot,alerts=excluded.alerts`,
		q.ProviderID, q.AccountID, q.AuthRevision, string(data), string(alerts))
}
