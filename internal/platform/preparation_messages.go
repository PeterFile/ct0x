package platform

import (
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

func sanitizePreparationMessages(r domain.Reader, scope domain.Scope, batches ...[]domain.Message) (map[domain.ID]domain.PreparationNotice, error) {
	var ids []domain.ID
	for _, messages := range batches {
		for _, m := range messages {
			if m.SourceKind == domain.SourceMember {
				ids = append(ids, m.ID)
			}
			if m.QuotedSourceKind == domain.SourceMember {
				ids = append(ids, m.ReplyToMessageID)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	slices.Sort(ids)
	found, err := r.PreparationNotices(scope, slices.Compact(ids))
	if err != nil || len(found) == 0 {
		return nil, err
	}
	notices := make(map[domain.ID]domain.PreparationNotice, len(found))
	for _, n := range found {
		notices[n.MessageID] = n
	}
	for _, messages := range batches {
		for i := range messages {
			m := &messages[i]
			if n, ok := notices[m.ID]; ok {
				m.Content = preparationNoticeText(n.Title, n.Description, n.Acceptance)
			}
			if n, ok := notices[m.ReplyToMessageID]; ok {
				m.QuoteExcerpt = ""
				if n.EffectiveThreadID == m.EffectiveThreadID {
					quote := []rune(preparationNoticeText(n.Title, n.Description, n.Acceptance))
					m.QuoteExcerpt = string(quote[:min(len(quote), 240)])
				}
			}
		}
	}
	return notices, nil
}

func modelHistory(r domain.Reader, scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	query := strings.ToLower(q.Text)
	var visible domain.Page[domain.Message]
	var limit int
	for {
		page, err := r.History(scope, q)
		if err != nil {
			return page, err
		}
		notices, err := sanitizePreparationMessages(r, scope, page.Items)
		if err != nil {
			return domain.Page[domain.Message]{}, err
		}
		if query == "" {
			return page, nil
		}
		if visible.Items == nil {
			limit = len(page.Items)
			visible.Items = make([]domain.Message, 0, limit)
		}
		for _, m := range page.Items {
			if _, preparation := notices[m.ID]; preparation && !strings.Contains(strings.ToLower(m.Content), query) {
				continue
			}
			if len(visible.Items) == limit {
				visible.NextCursor = strconv.FormatInt(visible.Items[limit-1].Sequence, 10)
				return visible, nil
			}
			visible.Items = append(visible.Items, m)
		}
		if page.NextCursor == "" {
			return visible, nil
		}
		q.Before = page.NextCursor
	}
}
