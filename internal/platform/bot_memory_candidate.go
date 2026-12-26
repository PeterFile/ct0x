package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) BotMemoryCandidates(ctx context.Context, bot domain.ID, status string, q domain.PageQuery) (domain.MemoryCandidatePage, error) {
	switch status {
	case "":
		status = domain.MemoryCandidatePending
	case domain.MemoryCandidatePending, domain.MemoryCandidateApproved, domain.MemoryCandidateRejected:
	default:
		return domain.MemoryCandidatePage{}, domain.Invalid
	}
	return view(ctx, s, func(r domain.Reader) (domain.MemoryCandidatePage, error) {
		if _, err := r.Bot(bot); err != nil {
			return domain.MemoryCandidatePage{}, err
		}
		return r.MemoryCandidates(bot, status, q)
	})
}

func pendingMemoryApproval(r domain.Reader, bot, id domain.ID) (domain.MemoryCandidate, error) {
	c, err := r.MemoryCandidate(bot, id)
	if err != nil {
		return c, err
	}
	if c.Status != domain.MemoryCandidatePending {
		return c, domain.Problem{Code: domain.Conflict, Message: "这条候选记忆已审核，请刷新列表"}
	}
	return c, requireMemorySourceMember(r, bot, c.MemorySource)
}

func requireApprovedMemorySource(r domain.Reader, bot domain.ID, item domain.MemoryItem) error {
	if item.Source == nil {
		return nil
	}
	c, err := r.MemoryCandidate(bot, item.Source.CandidateID)
	if err != nil {
		return err
	}
	if c.Status != domain.MemoryCandidateApproved || c.MemoryID != item.ID || c.MemorySource != *item.Source {
		return domain.Problem{Code: domain.Conflict, Message: "记忆来源与审批记录不符，请重新核对"}
	}
	return requireMemorySourceMember(r, bot, c.MemorySource)
}

func requireMemorySourceMember(r domain.Reader, bot domain.ID, source domain.MemorySource) error {
	scope := domain.Scope{ProjectID: source.ProjectID, ChannelID: source.ChannelID}
	if err := requireActiveScope(r, scope); err != nil {
		return err
	}
	member, err := r.Member(scope, source.MemberID)
	if err != nil {
		return err
	}
	if member.BotID != bot || member.Status != domain.MemberActive || member.Lifecycle != domain.Permanent {
		return domain.Problem{Code: domain.Conflict, Message: "无法核对建议来源，请检查 Bot 是否仍在原频道"}
	}
	return nil
}

func finishMemoryWrite(tx domain.Transaction, doc domain.BotDocument, edit *domain.MemoryWrite) error {
	if edit != nil && edit.Organization != nil {
		revision := doc.RestoreRevision
		if revision == "" {
			revision = doc.ParentRevision
			edit.Organization.At = now()
		}
		previous, err := tx.BotDocumentVersion(doc.BotDocumentKey, revision)
		if err != nil {
			return err
		}
		prior, err := readMemoryIndex(tx, previous)
		if err != nil {
			return err
		}
		return checkMemoryOrganization(tx, previous, prior, edit.Organization)
	}
	if err := checkMemoryScope(tx, edit); err != nil || edit == nil || edit.CandidateID == "" {
		return err
	}
	c, err := pendingMemoryApproval(tx, doc.BotID, edit.CandidateID)
	if err != nil {
		return err
	}
	edit.Entry.Source = &c.MemorySource
	return tx.ReviewMemoryCandidate(doc.BotID, c.CandidateID, edit.Entry.ID, doc.UpdatedAt)
}

func markRevokedMemoryCopies(r domain.Reader, doc domain.BotDocument, entries []domain.MemoryEntry, guards []domain.MemoryItem) error {
	sources := make(map[domain.ID]*domain.MemorySource)
	for _, item := range guards {
		if item.Source != nil {
			sources[item.ID] = item.Source
		}
	}
	for i := range entries {
		e := &entries[i]
		if e.SourceRevision != doc.Revision || e.Marker == "" || e.Marker == e.ID {
			continue
		}
		if e.Source == nil {
			e.Source = sources[e.Marker]
		}
		if e.Source == nil {
			source, err := r.ApprovedMemorySource(doc.BotID, e.Marker)
			if err != nil {
				return err
			}
			e.Source = source
		}
		e.Revoked = e.Source != nil
	}
	return nil
}

func (d botDocument) notifyCandidateReview() {
	d.service.events.Publish(domain.Event{Type: domain.EventBot, EntityID: d.key.BotID, At: now()})
}
