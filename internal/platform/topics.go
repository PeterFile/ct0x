package platform

import (
	"errors"
	"strings"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func topicForMessage(tx domain.Transaction, scope domain.Scope, in domain.MessageInput, previous domain.Message) (domain.Scope, error) {
	if scope.ThreadID != "" || in.ThreadID != "" {
		return threadScope(tx, scope, in.ThreadID)
	}
	title := coordination.ExplicitTopic(strings.TrimSpace(in.Content))
	key := title
	reference := in.Content
	if title != "" {
		reference = title
	}
	issue, ambiguous := coordination.Issue(reference)
	if ambiguous && title == "" {
		return threadScope(tx, scope, previous.EffectiveThreadID)
	}
	if issue != "" {
		key = issue
	}
	if key != "" {
		t, err := tx.ThreadByKey(scope, key)
		if errors.Is(err, domain.NotFound) {
			if title == "" && previous.ID != "" {
				return threadScope(tx, scope, previous.EffectiveThreadID)
			}
			if title == "" {
				title = issue
			}
			t = domain.Thread{ID: newID(), Scope: scope, TopicKey: key, Title: title, IssueID: issue, Status: domain.ThreadOpen, CreatedAt: now()}
			err = tx.SaveThread(t)
		}
		scope.ThreadID = t.ID
		return scope, err
	}
	if previous.ID != "" {
		return threadScope(tx, scope, previous.EffectiveThreadID)
	}

	text := coordination.TopicText(in.Content)
	var found domain.ID
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.TopicCandidates(scope, q)
		if err != nil {
			return scope, err
		}
		for _, t := range page.Items {
			title := strings.ToLower(t.Title)
			if t.IssueID != "" {
				title = strings.ReplaceAll(title, strings.ToLower(t.IssueID), " ")
			}
			goal := strings.TrimPrefix(strings.TrimSpace(t.Goal), "目标：")
			if !coordination.MatchesTopic(text, title) && !coordination.MatchesTopic(text, goal) {
				continue
			}
			if found != "" {
				return threadScope(tx, scope, "")
			}
			found = t.ThreadID
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	return threadScope(tx, scope, found)
}
