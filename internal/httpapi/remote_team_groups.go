package httpapi

import (
	"net/http"

	"agentworkspace/internal/domain"
)

type remoteChannelMessage struct {
	domain.MessageInput
	TeamHostID domain.ExecutionNodeID `json:"team_host_id,omitempty"`
}

func visibleChannelResult(q request, result domain.MessageResult) remoteMessageResult {
	out := visibleResult(result)
	out.TeamHostID = remoteTeamHost(q.ctx)
	return out
}

type remoteGroupAuthor struct {
	domain.Scope
	TeamHostID domain.ExecutionNodeID `json:"team_host_id"`
	ID         domain.ID              `json:"id"`
	BotID      domain.ID              `json:"bot_id"`
	Name       string                 `json:"name"`
	Status     domain.MemberStatus    `json:"status"`
}

func teamGroupHost(s domain.Service, q request) (domain.ExecutionNodeID, error) {
	host := remoteTeamHost(q.ctx)
	if host == "" {
		return "", domain.Forbidden
	}
	project, err := s.Project(q.ctx, q.scope.ProjectID)
	if err != nil {
		return "", err
	}
	channel, err := s.Channel(q.ctx, q.scope)
	if err != nil {
		return "", err
	}
	if !channel.BotGroup || project.NodeID != host || !project.Unassigned || project.RootPath != "" || project.ArchivedAt != nil || channel.ArchivedAt != nil {
		return "", domain.Forbidden
	}
	return host, nil
}

func remoteTeamGroups(s domain.Service) []Route {
	const groups = "/api/v1/bot-groups"
	const members = channelPath + "/bot-group/members"
	receipt := func(result domain.TeamGroupReceipt) domain.TeamGroupReceipt { return result }
	return []Route{
		remoteRead(members, pageFields, func(q request) (domain.Page[remoteGroupAuthor], error) {
			host, err := teamGroupHost(s, q)
			if err != nil {
				return domain.Page[remoteGroupAuthor]{}, err
			}
			page, err := s.MemberDirectory(q.ctx, q.scope, q.page)
			return remotePage(page, func(m domain.Member) remoteGroupAuthor {
				return remoteGroupAuthor{Scope: q.scope, TeamHostID: host, ID: m.ID, BotID: m.BotID, Name: domain.PublicBotText(m.Name), Status: m.Status}
			}), err
		}),
		remoteChange(http.MethodPost, groups, http.StatusCreated, func(q request, in domain.TeamGroupInput, m domain.Mutation) (domain.TeamGroupReceipt, error) {
			return s.CreateTeamGroup(q.ctx, in, m)
		}),
		remoteChange(http.MethodPost, members, http.StatusCreated, func(q request, in domain.TeamBotRef, m domain.Mutation) (domain.TeamGroupReceipt, error) {
			return s.AddTeamGroupMember(q.ctx, q.scope, in, m)
		}),
		remoteReceipt(s, http.MethodPost, groups, func(q request, _ domain.TeamGroupInput) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "create_team_group", TeamHostID: remoteTeamHost(q.ctx)}
		}, receipt),
		remoteReceipt(s, http.MethodPost, members, func(q request, _ domain.TeamBotRef) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "add_team_member", TeamHostID: remoteTeamHost(q.ctx), Scope: q.scope}
		}, receipt),
	}
}
