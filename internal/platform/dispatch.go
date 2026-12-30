package platform

import (
	"errors"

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

func allowPresetJoin(p domain.Policy) bool {
	return p.ID == "" || p.Enabled && p.AllowZeroMemberPreset
}

func (s *Service) eligibleChatProfile(setup chatRouteSetup, p domain.AgentProfile) bool {
	_, toolsUsable := profileTools(p)
	return p.ArchivedAt == nil && p.WorkspaceID == setup.project.WorkspaceID &&
		toolsUsable && readyProvider(s.assignedStatus(setup.node, p.ProviderID, p.AssignedAccount))
}

func (s *Service) chooseZeroMemberProfile(r domain.Reader, setup chatRouteSetup, proposed []routeproposal.Speaker) (domain.AgentProfile, error) {
	p := setup.policy
	for _, candidate := range append(proposed, routeproposal.Speaker{ID: p.PreferredProfileID, Kind: routeproposal.ProfileSpeaker}) {
		if candidate.Kind != routeproposal.ProfileSpeaker || candidate.ID == "" {
			continue
		}
		profile, err := r.Profile(candidate.ID)
		if err == nil && s.eligibleChatProfile(setup, profile) {
			return profile, nil
		}
		if err != nil && !errors.Is(err, domain.NotFound) {
			return profile, err
		}
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Profiles(q)
		if err != nil {
			return domain.AgentProfile{}, err
		}
		for _, profile := range page.Items {
			if s.eligibleChatProfile(setup, profile) {
				return profile, nil
			}
		}
		if page.NextCursor == "" {
			return domain.AgentProfile{}, nil
		}
		q.Before = page.NextCursor
	}
}

func canAddChatMember(r domain.Reader, setup chatRouteSetup, active int) (bool, error) {
	limit := max(setup.policy.MaxMembers, 1)
	if setup.channel.BotGroup || active >= limit || len(setup.policy.AllowedWorkerIDs) != 0 {
		return false, nil
	}
	retiring, err := r.RetiringMemberCount(setup.channelScope())
	return active+retiring < limit, err
}

func (s *Service) canCreateZeroMember(setup chatRouteSetup) bool {
	p := setup.policy
	return p.Enabled && p.AllowZeroMemberCreate && readyProvider(s.nodeProviderStatus(setup.node, p.DefaultProviderID))
}

func (s *Service) addZeroMember(tx domain.Transaction, events *[]domain.Event, setup chatRouteSetup, source domain.Message, proposed []routeproposal.Speaker) (domain.ID, string, domain.ID, error) {
	p, node := setup.policy, setup.node
	page, err := tx.Members(source.Scope, domain.PageQuery{Limit: max(p.MaxMembers, 1)})
	if err != nil {
		return "", "", "", err
	}
	canAdd, err := canAddChatMember(tx, setup, len(page.Items))
	if err != nil || page.NextCursor != "" || !canAdd {
		return "", "", "", err
	}
	for _, m := range page.Items {
		if s.eligibleChatMember(node, p, m) {
			return "", "", "", nil
		}
	}
	var input domain.MemberInput
	kind := domain.PresetJoin
	if allowPresetJoin(p) {
		profile, err := s.chooseZeroMemberProfile(tx, setup, proposed)
		if err != nil {
			return "", "", "", err
		}
		input.ProfileID = profile.ID
	}
	if input.ProfileID == "" && s.canCreateZeroMember(setup) {
		kind = domain.CreatedJoin
		input.Name, input.Role, input.ProviderID, input.Model = "协作成员", "讨论与澄清", p.DefaultProviderID, p.DefaultModel
	}
	if input.ProfileID == "" && input.ProviderID == "" {
		return "", "", "", nil
	}
	input.Lifecycle = domain.Permanent
	member, err := saveMember(tx, source.Scope, "", domain.Platform, input, source.ID, kind)
	if err != nil {
		return "", "", "", err
	}
	if !discussionMember(p, member) {
		return "", "", "", domain.Forbidden
	}
	setup.channel.DefaultChatMemberID = member.ID
	if err := tx.SaveChannelMetadata(setup.channel); err != nil {
		return "", "", "", err
	}
	emit(events, domain.EventChannel, source.Scope, setup.channel.ID)
	notice, err := recordMessage(tx, events, source.Scope, member.ID, domain.SourcePlatform, member.Name+" 已加入频道")
	if err != nil {
		return "", "", "", err
	}
	emit(events, domain.EventMember, source.Scope, member.ID)
	return member.ID, string(kind), notice.ID, nil
}

func (s *Service) fallbackChatRecipient(tx domain.Transaction, events *[]domain.Event, setup chatRouteSetup, source domain.Message, p *routeproposal.Proposal) (members []domain.ID, kind string, notice domain.ID, err error) {
	var speakers []routeproposal.Speaker
	if p != nil {
		speakers = p.Speakers
		if len(speakers) == 1 && speakers[0].Kind == routeproposal.MemberSpeaker {
			recipients, _, err := s.chatRecipients(tx, setup, []domain.ID{speakers[0].ID})
			if err != nil || len(recipients) != 0 {
				return recipients, "model", "", err
			}
		}
	}
	responders, err := tx.RecentChatResponders(source.Scope, 100)
	if err != nil {
		return nil, "", "", err
	}
	recipients, _, err := s.chatRecipients(tx, setup, responders)
	if err != nil || len(recipients) != 0 {
		return recipients[:min(1, len(recipients))], "recent_response", "", err
	}
	if setup.channel.BotGroup {
		candidates, _, err := s.routeSpeakerCandidates(tx, setup)
		if err != nil || len(candidates) == 0 {
			return nil, "", "", err
		}
		best := candidates[0]
		score := candidateScore(source.Content, best.ID, best.Name, best.Role)
		for _, candidate := range candidates[1:] {
			if next := candidateScore(source.Content, candidate.ID, candidate.Name, candidate.Role); next > score {
				score, best = next, candidate
			}
		}
		return []domain.ID{best.ID}, "existing", "", nil
	}
	member, kind, notice, err := s.addZeroMember(tx, events, setup, source, speakers)
	if err != nil || member == "" {
		return nil, kind, notice, err
	}
	return []domain.ID{member}, kind, notice, nil
}
