package platform

import (
	"context"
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

func (s *Service) dispatch(ctx context.Context, intent domain.DispatchIntent) error {
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := requireActiveScope(tx, intent.Scope); err != nil {
			return err
		}
		source, err := tx.Message(intent.Scope, intent.MessageID)
		if err != nil {
			return err
		}
		at := now()
		intent.CompletedAt = &at
		if intent.Investigation != nil {
			return replayInvestigation(tx, events, intent, source)
		}
		intent.State = "superseded"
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

func allowPresetJoin(p domain.Policy) bool {
	return p.ID == "" || p.Enabled && p.AllowZeroMemberPreset
}

func (s *Service) eligibleChatProfile(setup chatRouteSetup, p domain.AgentProfile) bool {
	_, toolsUsable := profileTools(p)
	return p.ArchivedAt == nil && p.WorkspaceID == setup.project.WorkspaceID &&
		len(p.PermissionRequirements) == 0 && toolsUsable && readyProvider(s.nodeProviderStatus(setup.node, p.ProviderID))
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

func (s *Service) addZeroMember(tx domain.Transaction, events *[]domain.Event, setup chatRouteSetup, source domain.Message, proposed []routeproposal.Speaker) (domain.ID, string, domain.ID, error) {
	p, node := setup.policy, setup.node
	page, err := tx.Members(source.Scope, domain.PageQuery{Limit: max(p.MaxMembers, 1)})
	if err != nil {
		return "", "", "", err
	}
	retiring, err := tx.RetiringMemberCount(source.Scope)
	if err != nil {
		return "", "", "", err
	}
	if page.NextCursor != "" || len(page.Items)+retiring >= max(p.MaxMembers, 1) {
		return "", "", "", nil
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
	if input.ProfileID == "" && p.Enabled && p.AllowZeroMemberCreate &&
		readyProvider(s.nodeProviderStatus(node, p.DefaultProviderID)) {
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
	member, kind, notice, err := s.addZeroMember(tx, events, setup, source, speakers)
	if err != nil || member == "" {
		return nil, kind, notice, err
	}
	return []domain.ID{member}, kind, notice, nil
}
