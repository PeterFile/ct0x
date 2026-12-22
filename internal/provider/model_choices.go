package provider

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

var levelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,47}$`)

func modelChoices(models []domain.ProviderModel) []domain.ProviderModel {
	seen := make(map[string]bool)
	result := models[:0]
	for _, m := range models {
		if len(result) >= 512 {
			break
		}
		if m.ID == "" || len(m.ID) > 513 || strings.HasPrefix(m.ID, "-") || strings.ContainsAny(m.ID, "?#@") ||
			strings.IndexFunc(m.ID, unicode.IsSpace) >= 0 || strings.IndexFunc(m.ID, unicode.IsControl) >= 0 ||
			privateOperation.MatchString(m.ID) || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		if len(m.Name) > 256 || strings.IndexFunc(m.Name, unicode.IsControl) >= 0 || privateOperation.MatchString(m.Name) {
			m.Name = ""
		}
		var levels []string
		for _, level := range m.ThinkingLevels {
			if len(levels) == 32 {
				break
			}
			if levelID.MatchString(level) && !privateOperation.MatchString(level) && !slices.Contains(levels, level) {
				levels = append(levels, level)
			}
		}
		m.ThinkingLevels = levels
		if !slices.Contains(levels, m.DefaultThinkingLevel) {
			m.DefaultThinkingLevel = ""
		}
		result = append(result, m)
	}
	return result
}

func codexModels() []domain.ProviderModel {
	home := hostDir("CODEX_HOME", ".codex")
	if !filepath.IsAbs(home) {
		return nil
	}
	raw, ok := readSmallRegularFile(filepath.Join(home, "models_cache.json"), 8<<20)
	var cache struct {
		Models []struct {
			Slug, Visibility string
			Name             string                    `json:"display_name"`
			Default          string                    `json:"default_reasoning_level"`
			Levels           []struct{ Effort string } `json:"supported_reasoning_levels"`
		}
	}
	if !ok || json.Unmarshal(raw, &cache) != nil {
		return nil
	}
	var models []domain.ProviderModel
	for _, entry := range cache.Models {
		if entry.Visibility != "list" && entry.Visibility != "hide" {
			continue
		}
		m := domain.ProviderModel{ID: entry.Slug, Name: entry.Name, DefaultThinkingLevel: entry.Default, IsHidden: entry.Visibility == "hide"}
		for _, level := range entry.Levels {
			m.ThinkingLevels = append(m.ThinkingLevels, level.Effort)
		}
		models = append(models, m)
	}
	return modelChoices(models)
}

type piModelInfo struct {
	Name             string                     `json:"name,omitempty"`
	Reasoning        bool                       `json:"reasoning,omitempty"`
	ThinkingLevelMap map[string]json.RawMessage `json:"thinkingLevelMap,omitempty"`
}

func (c piCatalog) models(candidates []domain.ModelCandidate, state piState) []domain.ProviderModel {
	info := make(map[domain.ConnectionModel]piModelInfo)
	for provider, settings := range c.Providers {
		for _, entry := range settings.Models {
			info[domain.ConnectionModel{Provider: provider, Model: entry.ID}] = entry.piModelInfo
		}
	}
	current := state.model()
	if state.Model.Reasoning {
		info[current] = state.Model.piModelInfo
	}
	var models []domain.ProviderModel
	for _, candidate := range candidates {
		entry := info[candidate.ConnectionModel]
		m := domain.ProviderModel{ID: candidate.Provider + "/" + candidate.Model, Name: entry.Name, IsDefault: candidate.ConnectionModel == current}
		if entry.Reasoning {
			for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
				mapped, present := entry.ThinkingLevelMap[level]
				if (present && string(mapped) != "null") || (!present && level != "xhigh" && level != "max") {
					m.ThinkingLevels = append(m.ThinkingLevels, level)
				}
			}
		}
		if m.IsDefault {
			m.DefaultThinkingLevel = state.ThinkingLevel
		}
		models = append(models, m)
	}
	return modelChoices(models)
}

func claudeModels(raw json.RawMessage) []domain.ProviderModel {
	var entries []struct {
		Value, DisplayName    string
		SupportedEffortLevels []string
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var models []domain.ProviderModel
	for _, entry := range entries {
		models = append(models, domain.ProviderModel{ID: entry.Value, Name: entry.DisplayName, IsDefault: entry.Value == "default", ThinkingLevels: entry.SupportedEffortLevels})
	}
	return modelChoices(models)
}

func acpModels(options []acpConfigOption) []domain.ProviderModel {
	model := selectACPConfig(options, "model")
	level := selectACPConfig(options, "thought_level")
	var models []domain.ProviderModel
	for _, id := range model.values {
		m := domain.ProviderModel{ID: id, IsDefault: id == model.current}
		if m.IsDefault {
			m.ThinkingLevels, m.DefaultThinkingLevel = level.values, level.current
		}
		models = append(models, m)
	}
	return modelChoices(models)
}
