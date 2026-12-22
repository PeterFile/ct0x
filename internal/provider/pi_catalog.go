package provider

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

type piCatalog struct {
	Providers map[string]piMachineSettings
	file      executableFile
}

func readPiCatalog(source string) (piCatalog, error) {
	var catalog piCatalog
	if source == "" {
		return catalog, nil
	}
	path, err := filepath.EvalSymlinks(filepath.Join(source, "models.json"))
	if os.IsNotExist(err) {
		return catalog, nil
	}
	if err != nil {
		return catalog, domain.Unavailable
	}
	identity, err := executableStat(path)
	if err != nil || identity.mode&unix.S_IFMT != unix.S_IFREG {
		return catalog, domain.Unavailable
	}
	handle, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return catalog, domain.Unavailable
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	const limit = 4 << 20
	var opened unix.Stat_t
	if unix.Fstat(handle, &opened) != nil || executableFileFromStat(path, opened) != identity || opened.Size > limit {
		return catalog, domain.Unavailable
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(raw)) != opened.Size || unix.Fstat(handle, &opened) != nil ||
		executableFileFromStat(path, opened) != identity || json.Unmarshal(bytes.TrimPrefix(raw, []byte("\uFEFF")), &catalog) != nil {
		return piCatalog{}, domain.Unavailable
	}
	catalog.file = identity
	return catalog, nil
}

func (c piCatalog) resolve(model domain.ConnectionModel) (piMachineEntry, error) {
	provider := c.Providers[model.Provider]
	var selected piMachineEntry
	for _, entry := range provider.Models {
		if entry.ID != model.Model {
			continue
		}
		if selected.ID != "" {
			return piMachineEntry{}, piModelMismatch
		}
		selected = entry
		selected.API = cmp.Or(entry.API, provider.API)
		selected.BaseURL = cmp.Or(entry.BaseURL, provider.BaseURL)
	}
	return selected, nil
}

func (c piCatalog) candidates(defaults ...domain.ConnectionModel) []domain.ModelCandidate {
	local := make(map[domain.ConnectionModel]bool)
	counts := make(map[domain.ConnectionModel]int)
	if c.file.path != "" {
		for provider, settings := range c.Providers {
			for _, entry := range settings.Models {
				candidate := domain.ConnectionModel{Provider: provider, Model: entry.ID}
				counts[candidate]++
				local[candidate] = strings.HasPrefix(cmp.Or(entry.BaseURL, settings.BaseURL), "http://")
			}
		}
	}
	for _, model := range defaults {
		if counts[model] == 0 {
			counts[model] = 1
		}
	}
	var models []domain.ModelCandidate
	for model, count := range counts {
		if count == 1 && model.Valid() && !strings.Contains(model.Provider, "/") && !strings.ContainsAny(model.Provider+model.Model, "?#@") && !strings.Contains(model.Model, "://") {
			models = append(models, domain.ModelCandidate{ConnectionModel: model, LocalHTTP: local[model]})
		}
	}
	slices.SortFunc(models, func(a, b domain.ModelCandidate) int {
		return cmp.Or(strings.Compare(a.Provider, b.Provider), strings.Compare(a.Model, b.Model))
	})
	return models
}

type piProfile struct{ settings, auth string }

func piProfileRevision(source string) piProfile {
	revision := piProfile{settings: "-", auth: "-"}
	if file, err := executableStat(filepath.Join(source, "settings.json")); err == nil {
		revision.settings = file.fingerprint()
	}
	if file, err := executableStat(filepath.Join(source, "auth.json")); err == nil {
		file.changed = unix.Timespec{}
		revision.auth = file.fingerprint()
	}
	return revision
}

func (b piAccountBinding) current() bool {
	if b.profile != (piProfile{}) && b.profile != piProfileRevision(b.source) {
		return false
	}
	if b.source == "" {
		return b.config.path == ""
	}
	path, err := filepath.EvalSymlinks(filepath.Join(b.source, "models.json"))
	if os.IsNotExist(err) {
		return b.config.path == ""
	}
	if err != nil || path != b.config.path {
		return false
	}
	current, err := executableStat(path)
	return err == nil && current == b.config
}

func (b piAccountBinding) revision() string {
	if b.config.path == "" {
		return ""
	}
	return b.config.fingerprint() + b.profile.settings + b.profile.auth
}
