package platform

import (
	"errors"
	"strconv"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func (snap *routeSnapshot) loadRecentContext(r domain.Reader, source, quote domain.Message) error {
	page, err := modelHistory(r, source.Scope, domain.HistoryQuery{
		SubareaID:   &source.SubareaID,
		PageQuery:   domain.PageQuery{Limit: routeproposal.MaxRecentMessages, Before: strconv.FormatInt(source.Sequence, 10)},
		SourceKinds: []domain.SourceKind{domain.SourceUser, domain.SourceMember},
	})
	if err != nil {
		return err
	}
	if quote.SourceKind == domain.SourceUser && quote.SenderID == domain.LocalUser {
		snap.TextSources = append(snap.TextSources, routeTextSource{ID: quote.ID, Text: clipRouteText(quote.Content, routeproposal.MaxQuoteBytes, 0)})
	}
	for _, m := range page.Items {
		body := clipRouteText(m.Content, routeproposal.MaxQuoteBytes, 0)
		if body == "" {
			continue
		}
		snap.RecentContext = append(snap.RecentContext, routeContextSource{ID: m.ID, Text: body, Kind: m.SourceKind})
		if m.SourceKind == domain.SourceUser && m.SenderID == domain.LocalUser && m.ID != quote.ID {
			snap.TextSources = append(snap.TextSources, routeTextSource{ID: m.ID, Text: body})
		}
	}
	for {
		_, err := snap.modelRequest(source.Content)
		if !errors.Is(err, routeproposal.ErrInputTooLarge) || len(snap.RecentContext) == 0 {
			return err
		}
		last := snap.RecentContext[len(snap.RecentContext)-1]
		snap.RecentContext = snap.RecentContext[:len(snap.RecentContext)-1]
		if len(snap.TextSources) > 0 && snap.TextSources[len(snap.TextSources)-1].ID == last.ID {
			snap.TextSources = snap.TextSources[:len(snap.TextSources)-1]
		}
	}
}

func (snap routeSnapshot) matchesTaskText(p routeproposal.Proposal, current string) bool {
	lookup := func(id domain.ID) string {
		for _, source := range snap.TextSources {
			if source.ID == id {
				return source.Text
			}
		}
		return ""
	}
	if p.ObjectiveMessageID != "" && (p.Intent != routeproposal.NewWork && p.Intent != routeproposal.ContinueTask ||
		strings.TrimSpace(lookup(p.ObjectiveMessageID)) == "") {
		return false
	}
	if p.Requirement == nil {
		return true
	}
	if !routeproposal.CanProposeRequirement(p.Intent) {
		return false
	}
	body := current
	if p.Requirement.MessageID != "" {
		body = lookup(p.Requirement.MessageID)
	}
	return routeproposal.RequirementMatchesSource(p.Requirement.Quote, body)
}
