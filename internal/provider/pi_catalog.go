package provider

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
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
	identity, err := routeAuthIdentity(path)
	if err != nil {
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

func (c piCatalog) resolve(model domain.PiModel) (piMachineEntry, error) {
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

func (c piCatalog) candidates(source string, defaults ...domain.PiModel) []domain.PiModelCandidate {
	local := make(map[domain.PiModel]bool)
	counts := make(map[domain.PiModel]int)
	if path, err := piOptionalModelsJSON(source); err == nil && path == c.file.path {
		for provider, settings := range c.Providers {
			for _, entry := range settings.Models {
				candidate := domain.PiModel{Provider: provider, Model: entry.ID}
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
	var models []domain.PiModelCandidate
	for model, count := range counts {
		if count == 1 && model.Valid() && !strings.Contains(model.Provider, "/") && !strings.ContainsAny(model.Provider+model.Model, "?#@") && !strings.Contains(model.Model, "://") {
			models = append(models, domain.PiModelCandidate{PiModel: model, LocalHTTP: local[model]})
		}
	}
	slices.SortFunc(models, func(a, b domain.PiModelCandidate) int {
		return cmp.Or(strings.Compare(a.Provider, b.Provider), strings.Compare(a.Model, b.Model))
	})
	return models
}

func piProfileRevision(source string) string {
	h := sha256.New()
	for _, name := range []string{"settings.json", "auth.json"} {
		file, err := executableStat(filepath.Join(source, name))
		if err != nil {
			h.Write([]byte("missing"))
			continue
		}
		if name == "auth.json" {
			file.changed = unix.Timespec{}
		}
		h.Write([]byte(file.fingerprint()))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (b piAccountBinding) current() bool {
	if b.profile != "" && b.profile != piProfileRevision(b.source) {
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
	current, err := routeAuthIdentity(path)
	return err == nil && current == b.config
}

func (b piAccountBinding) revision() string {
	if b.config.path == "" {
		return b.profile
	}
	return b.config.fingerprint() + b.profile
}
