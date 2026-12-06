package platform

import (
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const routeInputTokenBudget = 8 * 1024

func (snap *routeSnapshot) loadRecentContext(r domain.Reader, active domain.Scope, message string, quotedSource domain.Message) error {
	base, err := snap.modelRequest(message)
	if err != nil {
		return nil
	}
	used := base.EstimatedInputTokens()
	available := routeInputTokenBudget - used
	if available <= 0 {
		return nil
	}
	context := routeContextCollector{snapshot: snap, message: message, used: used}
	var otherTopics []domain.ID
	if snap.ExplicitThread == "" {
		for _, topic := range snap.Topics {
			if topic.ID != active.ThreadID {
				otherTopics = append(otherTopics, topic.ID)
			}
		}
	}

	if active.ThreadID != "" {
		activeLimit := routeInputTokenBudget
		if len(otherTopics) != 0 {
			activeLimit -= available / 4
		}
		context.limit = used + (activeLimit-used)*2/3
		context.userSources = true
		if localRouteTextInScope(active, quotedSource) {
			if _, err := context.append(r, active, quotedSource); err != nil {
				return err
			}
		}
		if err := context.load(r, active, domain.SourceUser); err != nil {
			return err
		}
		context.userSources = false
		context.limit = activeLimit
		if err := context.load(r, active, domain.SourceMember); err != nil {
			return err
		}
	}

	for i, topicID := range otherTopics {
		context.limit = context.used + (routeInputTokenBudget-context.used)/(len(otherTopics)-i)
		other := domain.Scope{ProjectID: active.ProjectID, ChannelID: active.ChannelID, ThreadID: topicID}
		if err := context.load(r, other, domain.SourceUser, domain.SourceMember); err != nil {
			return err
		}
	}
	return nil
}

type routeContextCollector struct {
	snapshot    *routeSnapshot
	message     string
	used, limit int
	userSources bool
}

func (c *routeContextCollector) load(r domain.Reader, scope domain.Scope, kinds ...domain.SourceKind) error {
	query := domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 32}, SourceKinds: kinds}
	if !c.userSources {
		query.Before = c.snapshot.ContextBefore
	}
	for c.used < c.limit {
		page, err := modelHistory(r, scope, query)
		if err != nil {
			return err
		}
		for _, item := range page.Items {
			if item.ID == c.snapshot.Quote.ID || (item.SourceKind == domain.SourceUser && !localRouteTextInScope(scope, item)) {
				continue
			}
			added, err := c.append(r, scope, item)
			if err != nil || !added {
				return err
			}
		}
		query.Before = page.NextCursor
		if query.Before == "" {
			break
		}
	}
	return nil
}

func (c *routeContextCollector) append(r domain.Reader, scope domain.Scope, message domain.Message) (bool, error) {
	snap := c.snapshot
	text := strings.TrimSpace(message.Content)
	if text == "" {
		return true, nil
	}
	source := routeTextSource{ID: message.ID}
	topic := scope.ThreadID
	if !slices.ContainsFunc(snap.Topics, func(candidate routeTopic) bool { return candidate.ID == topic }) {
		topic = ""
	}
	maxBytes := min(len(text), routeproposal.MaxInputBytes)
	for maxBytes > 0 {
		source.Text = clipRouteText(text, maxBytes, 0)
		if source.Text == "" {
			return false, nil
		}
		var stored *routeTextSource
		if c.userSources {
			snap.TextSources = append(snap.TextSources, source)
			stored = &snap.TextSources[len(snap.TextSources)-1]
		} else {
			snap.RecentContext = append(snap.RecentContext, routeContextSource{routeTextSource: source, TopicID: topic, Kind: message.SourceKind})
			stored = &snap.RecentContext[len(snap.RecentContext)-1].routeTextSource
		}
		request, err := snap.modelRequest(c.message)
		if tokens := request.EstimatedInputTokens(); err == nil && tokens <= c.limit {
			revision, err := r.MessageRouteCorrectionRevision(scope, message.ID)
			if err != nil {
				return false, err
			}
			stored.Revision = revision
			c.used = tokens
			return true, nil
		}
		if c.userSources {
			snap.TextSources = snap.TextSources[:len(snap.TextSources)-1]
		} else {
			snap.RecentContext = snap.RecentContext[:len(snap.RecentContext)-1]
		}
		if err != nil && !errors.Is(err, routeproposal.ErrInputTooLarge) {
			return false, err
		}
		maxBytes = len(source.Text) / 2
	}
	return false, nil
}
