package store

import (
	"encoding/json"

	"agentworkspace/internal/domain"
)

func (r repository) ProviderSnapshot(key domain.ProviderSelection) (domain.ProviderStatus, error) {
	return readOne(r, func(row scanner) (domain.ProviderStatus, error) {
		var status domain.ProviderStatus
		err := row.Scan(jsonInto(&status))
		return status, err
	}, `SELECT snapshot_json FROM provider_status_snapshots WHERE id=? AND path=? AND version=? AND transport=?`,
		key.ID, key.Path, key.Version, key.Transport)
}

func (r repository) SaveProviderSnapshot(status domain.ProviderStatus) error {
	snapshot, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return r.exec(`INSERT INTO provider_status_snapshots(id, path, version, transport, snapshot_json) VALUES(?,?,?,?,?)
		ON CONFLICT(id, path, version, transport) DO UPDATE SET snapshot_json=excluded.snapshot_json`,
		status.ID, status.Path, status.Version, status.Transport, string(snapshot))
}
