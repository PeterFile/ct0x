package platform

import (
	"context"
	"encoding/json"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func (s *Service) requireTeamHost(r domain.Reader, host domain.ExecutionNodeID) (domain.Workspace, error) {
	workspace, err := r.Workspace()
	if err != nil {
		return workspace, err
	}
	node, err := r.DefaultExecutionNode()
	if err != nil {
		return workspace, err
	}
	if host == "" || workspace.TeamHostID != host || node != host || s.defaultNode != host {
		return workspace, domain.Forbidden
	}
	return workspace, nil
}

func (s *Service) requireTeamGroup(r domain.Reader, host domain.ExecutionNodeID, scope domain.Scope) error {
	workspace, err := s.requireTeamHost(r, host)
	if err != nil {
		return err
	}
	project, err := r.Project(scope.ProjectID)
	if err != nil {
		return err
	}
	channel, err := r.Channel(scope)
	if err != nil {
		return err
	}
	if !channel.BotGroup || project.WorkspaceID != workspace.ID || !project.Unassigned || project.NodeID != host || project.RootPath != "" {
		return domain.Forbidden
	}
	if project.ArchivedAt != nil || channel.ArchivedAt != nil {
		return archivedScope
	}
	return nil
}

func (s *Service) checkTeamBots(r domain.Reader, host domain.ExecutionNodeID, bots []domain.TeamBotRef) error {
	workspace, err := s.requireTeamHost(r, host)
	if err != nil {
		return err
	}
	for _, ref := range bots {
		if ref.TeamHostID != host || ref.BotID == "" {
			return domain.Forbidden
		}
		bot, err := r.Bot(ref.BotID)
		if err != nil {
			return err
		}
		if bot.WorkspaceID != workspace.ID || publicBotText(bot.Name) != ref.Name || publicBotText(bot.PublicRole) != ref.PublicRole {
			return domain.PreconditionFailed
		}
	}
	return nil
}

func (s *Service) checkTeamGroupReceipt(r domain.Reader, host domain.ExecutionNodeID, scope domain.Scope, raw json.RawMessage) error {
	var receipt domain.TeamGroupReceipt
	if json.Unmarshal(raw, &receipt) != nil || receipt.ChannelID == "" || scope.ChannelID != "" && receipt.Scope != scope {
		return domain.PreconditionFailed
	}
	if err := s.requireTeamGroup(r, host, receipt.Scope); err != nil {
		return err
	}
	if err := s.checkTeamBots(r, host, receipt.Bots); err != nil {
		return err
	}
	if scope.ChannelID != "" {
		member, err := r.Member(scope, receipt.MemberID)
		if err != nil {
			return err
		}
		if len(receipt.Bots) != 1 || member.BotID != receipt.Bots[0].BotID || member.Status != domain.MemberActive {
			return domain.PreconditionFailed
		}
	}
	return nil
}

func (s *Service) commitTeamGroup(ctx context.Context, record domain.IdempotencyRecord, scope domain.Scope, bots []domain.TeamBotRef, change command[domain.TeamGroupReceipt]) (domain.TeamGroupReceipt, error) {
	if remote.DeviceID(ctx) == "" || !remote.WorkspaceAccess(ctx) || len(bots) == 0 {
		return domain.TeamGroupReceipt{}, domain.Forbidden
	}
	host := bots[0].TeamHostID
	return commitMutation(ctx, s, record, func(tx domain.Transaction) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		prior, err := tx.Idempotency(record)
		if err != nil {
			return err
		}
		if prior != nil {
			return s.checkTeamGroupReceipt(tx, host, scope, prior.Result)
		}
		if scope.ChannelID != "" {
			if err := s.requireTeamGroup(tx, host, scope); err != nil {
				return err
			}
		}
		return s.checkTeamBots(tx, host, bots)
	}, change)
}

func (s *Service) CreateTeamGroup(ctx context.Context, in domain.TeamGroupInput, m domain.Mutation) (domain.TeamGroupReceipt, error) {
	ids := make([]domain.ID, len(in.Bots))
	for i, ref := range in.Bots {
		ids[i] = ref.BotID
	}
	create, err := s.prepareQuickChannel(domain.QuickChannelInput{BotGroup: true, GroupName: in.GroupName, BotIDs: ids})
	if err != nil {
		return domain.TeamGroupReceipt{}, err
	}
	return s.commitTeamGroup(ctx, localMutation("create_team_group", "workspace", m), domain.Scope{}, in.Bots, func(tx domain.Transaction, events *[]domain.Event) (domain.TeamGroupReceipt, error) {
		group, err := create(tx, events)
		if err != nil {
			return domain.TeamGroupReceipt{}, err
		}
		in.GroupName = group.Name
		return domain.TeamGroupReceipt{Scope: domain.Scope{ProjectID: group.ProjectID, ChannelID: group.ID}, TeamGroupInput: in}, nil
	})
}

func (s *Service) AddTeamGroupMember(ctx context.Context, scope domain.Scope, ref domain.TeamBotRef, m domain.Mutation) (domain.TeamGroupReceipt, error) {
	if scope.ProjectID == "" || scope.ChannelID == "" {
		return domain.TeamGroupReceipt{}, domain.Invalid
	}
	bots := []domain.TeamBotRef{ref}
	join := s.memberChange(scope, "", domain.MemberInput{BotID: ref.BotID})
	return s.commitTeamGroup(ctx, localMutation("add_team_member", scope.ChannelID, m), scope, bots, func(tx domain.Transaction, events *[]domain.Event) (domain.TeamGroupReceipt, error) {
		member, err := join(tx, events)
		if err != nil {
			return domain.TeamGroupReceipt{}, err
		}
		return domain.TeamGroupReceipt{Scope: scope, TeamGroupInput: domain.TeamGroupInput{Bots: bots}, MemberID: member.ID}, nil
	})
}

func checkTeamRecipients(r domain.Reader, scope domain.Scope, ids []domain.ID) error {
	if len(ids) > domain.MaxBotGroupMembers {
		return domain.Invalid
	}
	seen := make(map[domain.ID]bool, len(ids))
	for _, id := range ids {
		if seen[id] || id == "" {
			return domain.Invalid
		}
		seen[id] = true
		member, err := r.Member(scope, id)
		if err != nil {
			return err
		}
		if member.Status != domain.MemberActive || member.BotID == "" || member.Lifecycle != domain.Permanent || member.TaskID != "" {
			return domain.Forbidden
		}
	}
	return nil
}

func (s *Service) remoteMessageScope(r domain.Reader, scope domain.Scope, host domain.ExecutionNodeID) error {
	if host != "" {
		return s.requireTeamGroup(r, host, scope)
	}
	channel, err := r.Channel(scope)
	if err != nil {
		return err
	}
	if channel.BotGroup {
		workspace, err := r.Workspace()
		if err != nil {
			return err
		}
		if workspace.TeamHostID != "" {
			return domain.Forbidden
		}
	}
	return requireActiveScope(r, scope)
}

func (s *Service) mutateMessage(ctx context.Context, scope domain.Scope, host domain.ExecutionNodeID, m domain.Mutation, change command[domain.MessageResult]) (domain.MessageResult, error) {
	if remote.DeviceID(ctx) == "" {
		return mutateScope(ctx, s, messageRouteOperation, domain.LocalUser, scope, m, change)
	}
	return guardedMutation(ctx, s, messageRouteOperation, domain.LocalUser, scope.ChannelID, m, func(tx domain.Transaction) error {
		if !remote.WorkspaceAccess(ctx) {
			return domain.Forbidden
		}
		return s.remoteMessageScope(tx, scope, host)
	}, change)
}
