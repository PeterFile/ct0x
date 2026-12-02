package platform

import (
	"context"
	"errors"
	"slices"

	"agentworkspace/internal/domain"
)

func readyProvider(status domain.ProviderStatus) bool {
	return status.Install == domain.InstallPresent && (status.Account == domain.AccountLoggedIn || status.Account == domain.AccountNotRequired)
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
		p, err := policy(tx, intent.Scope)
		if err != nil {
			return err
		}

		memberID := domain.ID("")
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
					!readyProvider(s.providerStatus(member.ProviderID)) {
					continue
				}
				if memberID == "" || member.ID == p.CoordinatorMemberID {
					memberID = member.ID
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
				profile, err := s.dispatchProfile(tx, p.PreferredProfileID)
				if err != nil {
					return err
				}
				in.ProfileID = profile.ID
			}
			if in.ProfileID == "" && p.Enabled && p.AllowZeroMemberCreate && readyProvider(s.providerStatus(p.DefaultProviderID)) {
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
		d, err := enqueue(tx, events, m, memberID, domain.Wakeup{Reason: "background_dispatch"})
		if err != nil {
			return err
		}
		intent.State, intent.DeliveryID, intent.MemberID = "routed", d.ID, memberID
		return tx.SaveDispatch(intent)
	})
}

func (s *Service) dispatchProfile(tx domain.Reader, preferred domain.ID) (domain.AgentProfile, error) {
	usable := func(p domain.AgentProfile) bool {
		return p.ArchivedAt == nil && len(p.PermissionRequirements) == 0 && readyProvider(s.providerStatus(p.ProviderID))
	}
	if preferred != "" {
		profile, err := tx.Profile(preferred)
		if err == nil && usable(profile) {
			return profile, nil
		}
		if err != nil && !errors.Is(err, domain.NotFound) {
			return profile, err
		}
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Profiles(q)
		if err != nil {
			return domain.AgentProfile{}, err
		}
		for _, profile := range page.Items {
			if usable(profile) {
				return profile, nil
			}
		}
		if page.NextCursor == "" {
			return domain.AgentProfile{}, nil
		}
		q.Before = page.NextCursor
	}
}
