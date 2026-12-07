package platform

import (
	"context"
	"errors"
	"slices"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func readyProvider(status domain.ProviderStatus) bool {
	return (status.Transport != domain.TerminalTransport || status.PTYAgent) &&
		status.Install == domain.InstallPresent && (status.Account == domain.AccountLoggedIn || status.Account == domain.AccountNotRequired)
}

func (s *Service) alternateModelCandidate(status domain.ProviderStatus) func(string) bool {
	return alternateModelCandidateFor(s.provider, status)
}

func alternateModelCandidateFor(transport domain.Provider, status domain.ProviderStatus) func(string) bool {
	if status.Transport == domain.TerminalTransport {
		return nil
	}
	selection := status.Selection()
	if p, ok := transport.(domain.ModelAccountProvider); ok && status.Install == domain.InstallPresent && selection.Bound() {
		return p.AlternateModelCandidate(selection)
	}
	return nil
}

func (s *Service) canScheduleMember(status domain.ProviderStatus, model string) bool {
	return canScheduleMemberOn(s.provider, status, model)
}

func canScheduleMemberOn(transport domain.Provider, status domain.ProviderStatus, model string) bool {
	if readyProvider(status) {
		return true
	}
	if model == "" {
		return false
	}
	candidate := alternateModelCandidateFor(transport, status)
	return candidate != nil && candidate(model)
}

func (s *Service) providerStatus(id string) domain.ProviderStatus {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	for _, status := range s.providers {
		if status.ID == id {
			return status
		}
	}
	return domain.ProviderStatus{}
}

func (s *Service) dispatch(ctx context.Context, intent domain.DispatchIntent) error {
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		ch := domain.Scope{ProjectID: intent.ProjectID, ChannelID: intent.ChannelID}
		if err := requireActiveScope(tx, ch); err != nil {
			return err
		}
		m, err := tx.Message(ch, intent.MessageID)
		if err != nil {
			return err
		}
		at := now()
		intent.CompletedAt = &at
		if m.EffectiveThreadID != intent.ThreadID {
			intent.State = "superseded"
			return tx.SaveDispatch(intent)
		}
		if intent.Investigation != nil {
			return replayInvestigation(tx, events, intent, m)
		}
		node, err := s.projectExecutionNode(tx, intent.ProjectID)
		if err != nil {
			return err
		}
		proposal, routed, err := messageRouteProposal(tx, m)
		if err != nil {
			return err
		}
		if !routed || (proposal.Intent != routeproposal.Discuss && proposal.Intent != routeproposal.DiscussOnly) {
			intent.State = "superseded"
			return tx.SaveDispatch(intent)
		}
		p, err := policy(tx, intent.Scope)
		if err != nil {
			return err
		}
		owner, err := dispatchOwner(tx, intent.Scope)
		if err != nil {
			return err
		}

		memberID := domain.ID("")
		bestRank := len(proposal.Speakers) + 3
		count := 0
		for q := (domain.PageQuery{Limit: 100}); ; {
			page, err := tx.Members(ch, q)
			if err != nil {
				return err
			}
			count += len(page.Items)
			for _, member := range page.Items {
				if member.TaskID != "" || (member.ThreadID != "" && member.ThreadID != intent.ThreadID) ||
					(len(p.AllowedWorkerIDs) != 0 && member.ID != p.CoordinatorMemberID && !slices.Contains(p.AllowedWorkerIDs, member.ID)) ||
					!canScheduleMemberOn(node.Transport, s.nodeProviderStatus(node, member.ProviderID), member.Model) {
					continue
				}
				rank := len(proposal.Speakers) + 2
				index := slices.Index(proposal.Speakers, routeproposal.Speaker{ID: member.ID, Kind: routeproposal.MemberSpeaker})
				switch {
				case member.ID == owner:
					rank = 0
				case index >= 0:
					rank = index + 1
				case member.ID == p.CoordinatorMemberID:
					rank--
				}
				if rank < bestRank {
					memberID, bestRank = member.ID, rank
				}
			}
			if page.NextCursor == "" {
				break
			}
			q.Before = page.NextCursor
		}
		if memberID != "" {
			intent.RouteKind = "existing"
		} else if count < max(p.MaxMembers, 1) {
			var in domain.MemberInput
			kind := domain.PresetJoin
			if p.ID == "" || (p.Enabled && p.AllowZeroMemberPreset) {
				profile, err := s.dispatchProfile(tx, node, p.PreferredProfileID, proposal.Speakers)
				if err != nil {
					return err
				}
				in.ProfileID = profile.ID
			}
			if in.ProfileID == "" && p.Enabled && p.AllowZeroMemberCreate && readyProvider(s.nodeProviderStatus(node, p.DefaultProviderID)) {
				kind = domain.CreatedJoin
				in.Name, in.Role, in.ProviderID, in.Model = "协作成员", "讨论与澄清", p.DefaultProviderID, p.DefaultModel
			}
			if in.ProfileID != "" || in.ProviderID != "" {
				in.Lifecycle = domain.Permanent
				member, err := saveMember(tx, intent.Scope, "", domain.Platform, in, m.ID, kind)
				if err != nil {
					return err
				}
				memberID, intent.RouteKind = member.ID, string(kind)
				notice, err := recordMessage(tx, events, intent.Scope, member.ID, domain.SourcePlatform, member.Name+" 已加入频道")
				if err != nil {
					return err
				}
				intent.JoinNoticeID = notice.ID
				emit(events, domain.EventMember, intent.Scope, member.ID)
			}
		}
		if memberID == "" {
			return domain.Unavailable
		}
		reason := "background_dispatch"
		if m.SourceKind == domain.SourceUser && m.SenderID == domain.LocalUser {
			reason = "message"
		}
		d, err := enqueue(tx, events, m, memberID, domain.Wakeup{Reason: reason})
		if err != nil {
			return err
		}
		intent.State, intent.DeliveryID, intent.MemberID = "routed", d.ID, memberID
		return tx.SaveDispatch(intent)
	})
}

func replayInvestigation(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message) error {
	turn, err := tx.Turn(intent.Investigation.TurnID)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	if err == nil {
		state, err := readInvestigationState(tx, intent.Scope, source.ID)
		if err != nil {
			return err
		}
		if state.evaluation != nil && state.evaluation.Outcome == "classified" {
			task, err := evaluateInvestigation(tx, events, turn, source, intent, *state.evaluation)
			if err != nil || task != nil {
				return err
			}
		}
	}
	intent.State = "superseded"
	return tx.SaveDispatch(intent)
}

func dispatchOwner(tx domain.Reader, scope domain.Scope) (domain.ID, error) {
	thread, err := tx.Thread(scope, scope.ThreadID)
	if err != nil || thread.TopicKey == "channel" {
		return "", err
	}
	owners, err := tx.TopicTaskOwnerCandidates(scope)
	if err != nil || len(owners) != 1 {
		return "", err
	}
	return owners[0], nil
}

func (s *Service) dispatchProfile(tx domain.Reader, node *executionNode, preferred domain.ID, speakers []routeproposal.Speaker) (domain.AgentProfile, error) {
	usable := func(p domain.AgentProfile) bool {
		_, toolsUsable := profileTools(p)
		return p.ArchivedAt == nil && len(p.PermissionRequirements) == 0 && toolsUsable && readyProvider(s.nodeProviderStatus(node, p.ProviderID))
	}

	candidates := make([]domain.ID, 0, len(speakers)+1)
	if preferred != "" {
		candidates = append(candidates, preferred)
	}
	for _, speaker := range speakers {
		if speaker.Kind == routeproposal.ProfileSpeaker && speaker.ID != preferred {
			candidates = append(candidates, speaker.ID)
		}
	}
	for _, id := range candidates {
		profile, err := tx.Profile(id)
		if err == nil && usable(profile) {
			return profile, nil
		}
		if err != nil && !errors.Is(err, domain.NotFound) {
			return profile, err
		}
	}

	var fallback domain.AgentProfile
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Profiles(q)
		if err != nil {
			return domain.AgentProfile{}, err
		}
		for _, profile := range page.Items {
			if !usable(profile) {
				continue
			}
			if fallback.ID == "" {
				fallback = profile
			}
		}
		if page.NextCursor == "" {
			return fallback, nil
		}
		q.Before = page.NextCursor
	}
}
