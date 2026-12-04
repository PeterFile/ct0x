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
	}, `SELECT snapshot_json FROM provider_status_snapshots WHERE id=? AND path=? AND version=? AND transport=? AND executable_identity=?`,
		key.ID, key.Path, key.Version, key.Transport, key.ExecutableIdentity)
}

func (r repository) SaveProviderSnapshot(status domain.ProviderStatus) error {
	snapshot, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return r.exec(`INSERT INTO provider_status_snapshots(id, path, version, transport, executable_identity, snapshot_json) VALUES(?,?,?,?,?,?)
		ON CONFLICT(id, path, version, transport, executable_identity) DO UPDATE SET snapshot_json=excluded.snapshot_json`,
		status.ID, status.Path, status.Version, status.Transport, status.ExecutableIdentity, string(snapshot))
}

func (r repository) ProviderObservation(id string) (domain.ProviderStatus, error) {
	return readOne(r, func(row scanner) (domain.ProviderStatus, error) {
		var status domain.ProviderStatus
		err := row.Scan(jsonInto(&status))
		return status, err
	}, `SELECT observation_json FROM provider_observations WHERE id=?`, id)
}

func (r repository) SaveProviderObservation(status domain.ProviderStatus) error {
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return r.exec(`INSERT INTO provider_observations(id, observation_json) VALUES(?,?)
		ON CONFLICT(id) DO UPDATE SET observation_json=excluded.observation_json`, status.ID, string(data))
}

func (r repository) ProviderChoices() (map[string]domain.ProviderChoice, error) {
	type entry struct {
		id     string
		choice domain.ProviderChoice
	}
	entries, err := readList(r, func(row scanner) (entry, error) {
		var item entry
		err := row.Scan(&item.id, &item.choice.Path, &item.choice.Version, &item.choice.ContentSHA256)
		return item, err
	}, `SELECT id, path, version, content_sha256 FROM provider_binary_choices`)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.ProviderChoice, len(entries))
	for _, item := range entries {
		out[item.id] = item.choice
	}
	return out, nil
}

func (r repository) SaveProviderChoice(id string, choice domain.ProviderChoice) error {
	if choice.Path == "" {
		return r.exec(`DELETE FROM provider_binary_choices WHERE id=?`, id)
	}
	return r.exec(`INSERT INTO provider_binary_choices(id, path, version, content_sha256) VALUES(?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET path=excluded.path, version=excluded.version, content_sha256=excluded.content_sha256`,
		id, choice.Path, choice.Version, choice.ContentSHA256)
}
