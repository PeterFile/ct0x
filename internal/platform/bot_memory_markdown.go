package platform

import (
	"index/suffixarray"
	"regexp"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

var memoryMarker = regexp.MustCompile(`^<!--aw:(/?)m ([0-9a-f]{32})-->$`)
var memoryMarkerPrefix = regexp.MustCompile(`(?im)^[ \t]*<!--[ \t]*aw[ \t]*:[ \t]*/?[ \t]*m\b`)

func hasMemoryMarker(text string) bool {
	return strings.Contains(text, "<!--") && memoryMarkerPrefix.MatchString(text)
}

func parseMemory(text string) ([]domain.MemoryEntry, bool) {
	var entries []domain.MemoryEntry
	var block domain.MemoryEntry
	flush := func() {
		if block.End > block.Start {
			entries = append(entries, block)
		}
		block = domain.MemoryEntry{}
	}
	pos := 0
	for raw := range strings.SplitAfterSeq(text, "\n") {
		line := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
		end := pos + len(line)
		switch {
		case hasMemoryMarker(line):
			match := memoryMarker.FindStringSubmatch(line)
			if match == nil {
				return nil, false
			}
			id := domain.ID(match[2])
			if match[1] == "" {
				if block.Marker != "" {
					return nil, false
				}
				flush()
				block.Start, block.BodyStart, block.Marker = pos, pos+len(raw), id
			} else {
				if id != block.Marker || block.BodyEnd <= block.BodyStart || strings.TrimSpace(text[block.BodyStart:block.BodyEnd]) == "" {
					return nil, false
				}
				block.End = end
				flush()
			}
		case block.Marker != "":
			block.BodyEnd = end
		case strings.TrimSpace(line) == "":
			flush()
		default:
			if block.End == 0 {
				block.Start, block.BodyStart = pos, pos
			}
			block.End, block.BodyEnd = end, end
		}
		pos += len(raw)
	}
	if block.Marker != "" {
		return nil, false
	}
	flush()
	return entries, true
}

func memoryText(doc domain.BotDocument, entry domain.MemoryEntry) string {
	return doc.Content[entry.BodyStart:entry.BodyEnd]
}

func memoryComparable(text string) string {
	folded := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune("<>=~|+^", r) {
			return -1
		}
		return unicode.ToLower(r)
	}, text)
	if folded == "" {
		return strings.TrimSpace(text)
	}
	return folded
}

func memoryWithinLimit(e, limit domain.MemoryEntry) bool {
	return (!limit.Private || e.Private) && (limit.ProjectID == "" || e.ProjectID == limit.ProjectID) &&
		(limit.ChannelID == "" || e.ChannelID == limit.ChannelID) &&
		(limit.ExpiresAt == nil || e.ExpiresAt != nil && !e.ExpiresAt.After(*limit.ExpiresAt))
}

func checkMemoryCopies(doc domain.BotDocument, entries []domain.MemoryEntry, guards []domain.MemoryItem, target *domain.MemoryEntry, changedOnly bool) {
	if len(guards) == 0 || len(entries) == 0 {
		return
	}
	var bodies, protected strings.Builder
	offsets := make([]int, len(entries)+1)
	for i, e := range entries {
		bodies.WriteString(memoryComparable(memoryText(doc, e)))
		offsets[i+1] = bodies.Len()
	}
	known := make(map[string]domain.MemoryItem)
	patterns := make(map[string]bool)
	for _, g := range guards {
		body := memoryComparable(g.Content)
		known[body] = g
		protected.WriteString(body)
		protected.WriteByte(0)
		patterns[body] = true
		for line := range strings.SplitSeq(g.Content, "\n") {
			patterns[memoryComparable(line)] = true
		}
	}
	all := suffixarray.New([]byte(bodies.String()))
	history := suffixarray.New([]byte(protected.String()))
	hits := make([]int, bodies.Len()+1)
	for pattern := range patterns {
		for _, start := range all.Lookup([]byte(pattern), -1) {
			hits[start]++
			hits[start+len(pattern)]--
		}
	}
	covered := 0
	for i := range bodies.Len() {
		covered += hits[i]
		hits[i] = covered
	}
	for i := range entries {
		e := &entries[i]
		if changedOnly && e.SourceRevision != doc.Revision {
			continue
		}
		isTarget := target != nil && target.ID == e.ID
		if e.Marker != "" && e.Issue == "" && (changedOnly || target == nil || isTarget || memoryWithinLimit(*e, *target)) {
			continue
		}
		body := bodies.String()[offsets[i]:offsets[i+1]]
		if exact, ok := known[body]; ok {
			if changedOnly && !isTarget && e.Marker == "" && e.Source == nil && exact.Source != nil {
				e.Source, e.Revoked = exact.Source, true
			}
			if !isTarget && e.ProjectID == "" && e.ExpiresAt == nil && exact.ID != e.ID {
				e.ProjectID, e.ChannelID, e.ExpiresAt = exact.ProjectID, exact.ChannelID, exact.ExpiresAt
				e.Private = e.Private || exact.Private
			}
			e.Issue = "conflict"
			continue
		}
		if len(history.Lookup([]byte(body), 1)) != 0 {
			e.Issue = "conflict"
			continue
		}
		for _, count := range hits[offsets[i]:offsets[i+1]] {
			if count > 0 {
				e.Issue = "conflict"
				break
			}
		}
	}
}
