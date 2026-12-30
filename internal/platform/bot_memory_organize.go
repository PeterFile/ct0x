package platform

import (
	"errors"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func memoryOrganization(r domain.Reader, memory domain.BotMemory) ([]domain.MemorySuggestion, error) {
	if memory.Conflict {
		return nil, nil
	}
	suggestions := memorySuggestions(memory.Items)
	if len(suggestions) == 0 {
		return nil, nil
	}
	involved := make(map[domain.ID]bool)
	for _, suggestion := range suggestions {
		involved[suggestion.ID] = true
		if suggestion.KeepID != "" {
			involved[suggestion.KeepID] = true
		}
	}
	available := make(map[domain.Scope]bool)
	eligible := make([]domain.MemoryItem, 0, len(involved))
	for _, item := range memory.Items {
		if !involved[item.ID] {
			continue
		}
		if item.ProjectID != "" {
			scope := domain.Scope{ProjectID: item.ProjectID, ChannelID: item.ChannelID}
			if _, known := available[scope]; !known {
				err := requireActiveScope(r, scope)
				if err != nil && !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Conflict) {
					return nil, err
				}
				available[scope] = err == nil
			}
			if !available[scope] {
				continue
			}
		}
		if err := requireApprovedMemorySource(r, memory.BotID, item); err != nil {
			if errors.Is(err, domain.NotFound) || errors.Is(err, domain.Conflict) {
				continue
			}
			return nil, err
		}
		eligible = append(eligible, item)
	}
	if len(eligible) == len(involved) {
		return suggestions, nil
	}
	return memorySuggestions(eligible), nil
}

func memorySuggestions(items []domain.MemoryItem) []domain.MemorySuggestion {
	type key struct {
		content          string
		project, channel domain.ID
		private          bool
		expires          time.Time
	}
	first := make(map[key]domain.ID)
	var suggestions []domain.MemorySuggestion
	for _, item := range items {
		if item.Revoked || item.Issue != "" && item.Issue != "expired" {
			continue
		}
		if item.Issue == "expired" {
			suggestions = append(suggestions, domain.MemorySuggestion{ID: item.ID, Reason: "expired"})
			continue
		}
		k := key{content: item.Content, project: item.ProjectID, channel: item.ChannelID, private: item.Private}
		if item.ExpiresAt != nil {
			k.expires = item.ExpiresAt.UTC()
		}
		if keep, ok := first[k]; ok {
			suggestions = append(suggestions, domain.MemorySuggestion{ID: item.ID, Reason: "duplicate", KeepID: keep})
		} else {
			first[k] = item.ID
		}
	}
	return suggestions
}

func checkMemoryOrganization(r domain.Reader, doc domain.BotDocument, index domain.MemoryIndex, batch *domain.MemoryOrganization) error {
	suggestions, err := memoryOrganization(r, indexedMemory(doc, index, batch.At))
	if err != nil {
		return err
	}
	next := 0
	for _, suggestion := range suggestions {
		if next < len(batch.Selections) && suggestion == batch.Selections[next] {
			next++
		}
	}
	if next == 0 || next != len(batch.Selections) {
		return domain.Problem{Code: domain.Conflict, Message: "记忆、期限或来源已变化，请重新读取并核对整理范围"}
	}
	return nil
}

func memoryRemovalStart(text string, entries []domain.MemoryEntry, i int) int {
	entry := entries[i]
	if i == 0 {
		return entry.Start
	}
	previous := entries[i-1].End
	gap := text[previous:entry.Start]
	if gap != "\n\n" && gap != "\r\n\r\n" {
		return entry.Start
	}
	if i+1 < len(entries) && strings.Count(text[entry.End:entries[i+1].Start], "\n") < 2 {
		return entry.Start
	}
	return previous
}

func organizedMemory(doc domain.BotDocument, prior domain.MemoryIndex, batch *domain.MemoryOrganization) (string, domain.MemoryIndex) {
	index := domain.MemoryIndex{UndoRevision: doc.Revision, UndoOrganization: batch}
	var content strings.Builder
	remaining := batch.Selections
	from, removed := 0, 0
	for i, entry := range prior.Entries {
		if len(remaining) != 0 && entry.ID == remaining[0].ID {
			start := memoryRemovalStart(doc.Content, prior.Entries, i)
			content.WriteString(doc.Content[from:start])
			from = entry.End
			removed += entry.End - start
			remaining = remaining[1:]
			continue
		}
		entry.Start -= removed
		entry.BodyStart -= removed
		entry.BodyEnd -= removed
		entry.End -= removed
		index.Entries = append(index.Entries, entry)
	}
	content.WriteString(doc.Content[from:])
	return content.String(), index
}
