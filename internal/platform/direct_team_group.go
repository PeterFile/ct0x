package platform

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

func reviewTeam(r domain.Reader, c domain.DirectChat, plan *domain.DirectTeamPlan) ([]domain.Bot, error) {
	if c.ReadOnly || c.Branch != nil || plan.State != domain.DirectTeamPending && plan.State != domain.DirectTeamCreated {
		return nil, nil
	}
	owner, err := r.Bot(c.BotID)
	if err != nil {
		return nil, err
	}
	current := owner.WorkspaceID == c.WorkspaceID && owner.UpdatedAt.Equal(plan.SourceVersion) && owner.BotModel == plan.Model
	canPublish, published := true, plan.State == domain.DirectTeamCreated
	var bots []domain.Bot
	for _, member := range plan.Bots {
		if role, err := normalizeBotPublicRole(member.Role); err != nil || role != member.Role || role == "" {
			canPublish = false
		}
		if plan.State == domain.DirectTeamPending {
			continue
		}
		bot, err := r.Bot(member.BotID)
		if errors.Is(err, domain.NotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if bot.WorkspaceID != c.WorkspaceID || bot.Name != member.Name || bot.Role != member.Role ||
			bot.BotModel != plan.Model || bot.Avatar != member.Avatar || len(bot.Skills) != 0 ||
			!slices.Equal(bot.Tools, []domain.ToolName{domain.ToolReadHistory}) {
			current = false
		}
		canPublish = canPublish && bot.PublicRole == ""
		published = published && bot.PublicRole == member.Role
		bots = append(bots, bot)
	}
	plan.RolesPublished = published
	if current && plan.Group == nil {
		plan.Review = routeIdentity([]any{c.WorkspaceID, c.NodeID, c.ID, plan.MessageID, plan.SourceTurnID, plan.SourceVersion, plan.State, plan.Bots, bots})
		plan.CanPublish = canPublish
	}
	return bots, nil
}

func (s *Service) publishTeamRoles(tx domain.Transaction, events *[]domain.Event, bots []domain.Bot) error {
	for _, bot := range bots {
		_, err := s.saveBot(tx, events, bot.ID, domain.BotInput{
			Name: bot.Name, Role: bot.Role, PublicRole: &bot.Role,
			ProviderID: bot.ProviderID, Model: &bot.Model, ThinkingLevel: &bot.ThinkingLevel,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) createTeamGroup(tx domain.Transaction, events *[]domain.Event, plan domain.DirectTeamPlan) (domain.Channel, error) {
	names := teamNames(plan.Bots)
	name := strings.Join(names[:2], "、")
	if len(names) > 2 {
		name += "等 " + strconv.Itoa(len(names)) + " 人"
	}
	in := domain.QuickChannelInput{BotGroup: true, GroupName: name + "的群聊"}
	for _, member := range plan.Bots {
		in.BotIDs = append(in.BotIDs, member.BotID)
	}
	create, err := s.prepareQuickChannel(in)
	if err != nil {
		return domain.Channel{}, err
	}
	channel, err := create(tx, events)
	if err != nil {
		return channel, err
	}
	return channel, tx.LinkDirectTeamGroup(plan.SourceTurnID, domain.Scope{ProjectID: channel.ProjectID, ChannelID: channel.ID})
}
