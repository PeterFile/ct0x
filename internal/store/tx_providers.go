package store

import (
	"encoding/json"
	"strings"

	"agentworkspace/internal/domain"
)

const providerChoicePrefix = "provider.choice."
const providerObservationPrefix = "provider.observation."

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

func (r repository) ProviderObservation(id string) (domain.ProviderStatus, error) {
	return readOne(r, func(row scanner) (domain.ProviderStatus, error) {
		var status domain.ProviderStatus
		err := row.Scan(jsonInto(&status))
		return status, err
	}, `SELECT value FROM schema_meta WHERE key=?`, providerObservationPrefix+id)
}

func (r repository) SaveProviderObservation(status domain.ProviderStatus) error {
	return r.saveProviderMeta(providerObservationPrefix+status.ID, status)
}

func (r repository) ProviderChoices() (map[string]domain.ProviderBinary, error) {
	type entry struct {
		key    string
		binary domain.ProviderBinary
	}
	entries, err := readList(r, func(row scanner) (entry, error) {
		var item entry
		err := row.Scan(&item.key, jsonInto(&item.binary))
		return item, err
	}, `SELECT key, value FROM schema_meta WHERE key GLOB ?`, providerChoicePrefix+"*")
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.ProviderBinary, len(entries))
	for _, item := range entries {
		out[strings.TrimPrefix(item.key, providerChoicePrefix)] = item.binary
	}
	return out, nil
}

func (r repository) SaveProviderChoice(id string, binary domain.ProviderBinary) error {
	key := providerChoicePrefix + id
	if binary.Path == "" {
		return r.exec(`DELETE FROM schema_meta WHERE key=?`, key)
	}
	return r.saveProviderMeta(key, binary)
}

func (r repository) saveProviderMeta(key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return r.exec(`INSERT INTO schema_meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		key, string(data))
}
