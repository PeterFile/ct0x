package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) Inbox(ctx context.Context) ([]domain.InboxChannel, error) {
	return view(ctx, s, func(r domain.Reader) ([]domain.InboxChannel, error) {
		return r.Inbox(domain.LocalUser)
	})
}

func (s *Service) InboxMessages(ctx context.Context, scope domain.Scope, mentions bool, q domain.PageQuery) (domain.Page[domain.InboxMessage], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.InboxMessage], error) {
		if err := requireActiveScope(r, scope); err != nil {
			return domain.Page[domain.InboxMessage]{}, err
		}
		return r.InboxMessages(domain.LocalUser, scope, mentions, q)
	})
}

func (s *Service) MarkInboxRead(ctx context.Context, in domain.InboxReadInput, mutation domain.Mutation) (int, error) {
	return mutate(ctx, s, "mark_inbox_read", domain.LocalUser, domain.LocalUser, mutation, func(tx domain.Transaction, events *[]domain.Event) (int, error) {
		if len(in.Channels) == 0 {
			return 0, domain.Invalid
		}
		seen := make(map[domain.Scope]bool)
		for _, boundary := range in.Channels {
			if boundary.ProjectID == "" || boundary.ChannelID == "" || boundary.ThroughMessageID == "" || seen[boundary.Scope] {
				return 0, domain.Invalid
			}
			seen[boundary.Scope] = true
			if err := tx.MarkInboxRead(domain.LocalUser, boundary); err != nil {
				return 0, err
			}
		}
		emit(events, domain.EventInbox, domain.Scope{}, domain.LocalUser)
		return len(in.Channels), nil
	})
}
