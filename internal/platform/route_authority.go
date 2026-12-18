package platform

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const (
	maxCompactTaskTitleRunes   = 24
	minCompactTaskClauseRunes  = 4
	minCompactWordBoundaryRune = 8
	taskTitleTrimPunct         = "。！？.!?，,、；;：:"
)

var (
	directoryQuotes       = regexp.MustCompile("“[^”\\n]*”|‘[^’\\n]*’|「[^」\\n]*」|『[^』\\n]*』|\"[^\"\\n]*\"|'[^'\\n]*'|`[^`\\n]*`")
	taskTitleLeadingLabel = regexp.MustCompile(`^(?:(?:目标摘要|目标|任务|需求|问题|背景|说明|备注|待办|注意|提示|标题|主题|结论|建议|计划|缺陷)\s*[:：]\s*|[A-Za-z][A-Za-z0-9_-]{1,11}(?:\([^)\s]{1,16}\))?!?(?::\s+|\s*：\s*))`)
	taskTitleQuotes       = [...][2]string{{"“", "”"}, {"‘", "’"}, {"「", "」"}, {"『", "』"}, {"\"", "\""}, {"'", "'"}, {"`", "`"}}
)

func maskQuotedText(text string) string {
	if !strings.ContainsAny(text, "“‘「『\"'`") {
		return text
	}
	return directoryQuotes.ReplaceAllString(text, " ")
}

func taskRouteTitle(text string) string {
	title := []rune(strings.Join(strings.Fields(text), " "))
	return string(title[:min(len(title), 72)])
}

func compactTaskTitle(primary, fallback string) string {
	if title := compactSingleTaskTitle(primary); title != "" {
		return title
	}
	return compactSingleTaskTitle(fallback)
}

func compactSingleTaskTitle(raw string) string {
	s := cleanTaskTitleText(raw)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxCompactTaskTitleRunes {
		return s
	}
	limit := min(len(runes)-1, maxCompactTaskTitleRunes)
	for i := 0; i <= limit; i++ {
		if !isTaskTitleClauseSeparator(runes, i) {
			continue
		}
		clause := cleanTaskTitleText(string(runes[:i]))
		if n := utf8.RuneCountInString(clause); n >= minCompactTaskClauseRunes && n <= maxCompactTaskTitleRunes {
			return clause
		}
	}
	cut := maxCompactTaskTitleRunes
	if cut < len(runes) && isASCIITokenRune(runes[cut-1]) && isASCIITokenRune(runes[cut]) {
		for i := cut - 1; i > minCompactWordBoundaryRune; i-- {
			if !isASCIITokenRune(runes[i]) {
				if unicode.IsSpace(runes[i]) || unicode.IsPunct(runes[i]) {
					cut = i
				} else {
					cut = i + 1
				}
				break
			}
		}
	}
	if trimmed := cleanTaskTitleText(string(runes[:cut])); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(string(runes[:maxCompactTaskTitleRunes]))
}

func cleanTaskTitleText(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	for s != "" {
		prev := s
		for _, pair := range taskTitleQuotes {
			if strings.HasPrefix(s, pair[0]) && strings.HasSuffix(s, pair[1]) && len(s) >= len(pair[0])+len(pair[1]) {
				inner := s[len(pair[0]) : len(s)-len(pair[1])]
				if !strings.Contains(inner, pair[1]) {
					s = strings.TrimSpace(inner)
				}
			}
		}
		if loc := taskTitleLeadingLabel.FindStringIndex(s); loc != nil {
			if rest := strings.TrimSpace(s[loc[1]:]); hasTaskTitleContent(rest) {
				s = rest
			}
		}
		s = strings.TrimSpace(strings.TrimRight(s, taskTitleTrimPunct))
		if s == prev {
			break
		}
	}
	return s
}

func hasTaskTitleContent(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r)
	})
}

func isTaskTitleClauseSeparator(runes []rune, i int) bool {
	switch runes[i] {
	case '，', '。', '！', '？', '；', '：':
		return true
	case ',', ':', '.', ';', '!', '?':
		return i+1 == len(runes) || unicode.IsSpace(runes[i+1])
	default:
		return false
	}
}

func isASCIITokenRune(r rune) bool {
	return r > ' ' && r <= '~'
}

func routedObjective(r domain.Reader, source domain.Message, proposed domain.ID) (domain.Message, error) {
	recorded, err := r.TaskTextSources(source.Scope, source.ID)
	if err == nil && recorded.ObjectiveMessageID != "" {
		previous, revision, err := currentTaskTextSource(r, source, recorded.ObjectiveMessageID)
		if err == nil && (previous.Sequence >= source.Sequence || (recorded.GoalSummary != "" && revision != recorded.ObjectiveRevision)) {
			return domain.Message{}, taskTextStale
		}
		return previous, err
	}
	if err != nil && !errors.Is(err, domain.NotFound) {
		return domain.Message{}, err
	}
	if proposed != "" {
		previous, _, err := currentTaskTextSource(r, source, proposed)
		if err == nil && previous.Sequence >= source.Sequence {
			return domain.Message{}, taskTextStale
		}
		return previous, err
	}
	if source.ReplyToMessageID != "" {
		original, err := r.Message(source.Scope, source.ReplyToMessageID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return domain.Message{}, err
		}
		if original.Sequence < source.Sequence && original.SenderID == domain.LocalUser && original.SourceKind == domain.SourceUser && original.Scope == source.Scope {
			p, found, err := taskRouteSource(r, original)
			if err != nil {
				return domain.Message{}, err
			}
			if found && p.Intent == routeproposal.NewWork {
				return original, nil
			}
		}
	}
	return domain.Message{}, nil
}
