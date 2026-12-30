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

func remoteTeamGroups(s domain.Service) []Route {
	const groups = "/api/v1/bot-groups"
	const members = channelPath + "/bot-group/members"
	receipt := func(result domain.TeamGroupReceipt) domain.TeamGroupReceipt { return result }
	return []Route{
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
