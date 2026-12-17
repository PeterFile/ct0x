package platform

import (
	"errors"
	"regexp"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

var directoryQuotes = regexp.MustCompile("“[^”\\n]*”|‘[^’\\n]*’|「[^」\\n]*」|『[^』\\n]*』|\"[^\"\\n]*\"|'[^'\\n]*'|`[^`\\n]*`")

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
