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

func (s *Service) InboxMessages(ctx context.Context, scope domain.Scope, subarea domain.ID, mentions bool, q domain.PageQuery) (domain.Page[domain.InboxMessage], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.InboxMessage], error) {
		if err := requireActiveScope(r, scope); err != nil {
			return domain.Page[domain.InboxMessage]{}, err
		}
		page, err := r.InboxMessages(domain.LocalUser, scope, subarea, mentions, q)
		for i := range page.Items {
			displayOwnerAnnouncement(&page.Items[i].Message)
		}
		return page, err
	})
}

func (s *Service) MarkInboxRead(ctx context.Context, in domain.InboxReadInput, mutation domain.Mutation) (int, error) {
	return mutate(ctx, s, "mark_inbox_read", domain.LocalUser, domain.LocalUser, mutation, func(tx domain.Transaction, events *[]domain.Event) (int, error) {
		if len(in.Channels) == 0 {
			return 0, domain.Invalid
		}
		type stream struct {
			domain.Scope
			subarea domain.ID
		}
		seen := make(map[stream]bool)
		for _, boundary := range in.Channels {
			key := stream{boundary.Scope, boundary.SubareaID}
			if boundary.ProjectID == "" || boundary.ChannelID == "" || boundary.ThroughMessageID == "" || seen[key] {
				return 0, domain.Invalid
			}
			seen[key] = true
			if err := tx.MarkInboxRead(domain.LocalUser, boundary); err != nil {
				return 0, err
			}
		}
		emit(events, domain.EventInbox, domain.Scope{}, domain.LocalUser)
		return len(in.Channels), nil
	})
}
