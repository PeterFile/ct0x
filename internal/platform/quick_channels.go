package platform

import (
	"context"
	"path/filepath"

	"agentworkspace/internal/domain"
)

var unassignedProject = domain.Problem{Code: domain.Invalid, Message: "空白会话不能作为新会话的所属项目"}

func projectForNewChannel(r domain.Reader, id domain.ID) (domain.Project, error) {
	p, err := r.Project(id)
	if err != nil {
		return p, err
	}
	if p.ArchivedAt != nil {
		return p, archivedScope
	}
	if p.Unassigned {
		return p, unassignedProject
	}
	return p, nil
}

func (s *Service) CreateQuickChannel(ctx context.Context, in domain.QuickChannelInput, m domain.Mutation) (domain.Channel, error) {
	if in.ProjectID != "" && in.RootPath != "" {
		return domain.Channel{}, domain.Invalid
	}
	seen := make(map[domain.ID]bool, len(in.BotIDs))
	for _, id := range in.BotIDs {
		if id == "" || seen[id] {
			return domain.Channel{}, domain.Problem{Code: domain.Invalid, Message: "群聊成员不能为空或重复"}
		}
		seen[id] = true
	}
	var project domain.Project
	if in.ProjectID == "" {
		name := "未归属项目"
		if in.RootPath != "" {
			name = filepath.Base(in.RootPath)
		}
		var err error
		project, err = s.prepareProject(s.defaultNode, domain.ProjectInput{Name: name, RootPath: in.RootPath})
		if err != nil {
			return domain.Channel{}, err
		}
		project.Unassigned = in.RootPath == ""
	}
	return mutate(ctx, s, "create_quick_channel", domain.LocalUser, "workspace", m, func(tx domain.Transaction, events *[]domain.Event) (domain.Channel, error) {
		if in.ProjectID == "" {
			if err := insertProject(tx, events, &project); err != nil {
				return domain.Channel{}, err
			}
		} else {
			var err error
			project, err = projectForNewChannel(tx, in.ProjectID)
			if err != nil {
				return domain.Channel{}, err
			}
		}
		name, err := tx.QuickChannelName(project.ID)
		if err != nil {
			return domain.Channel{}, err
		}
		channel, err := s.insertChannel(tx, events, project.ID, domain.ChannelInput{Name: name})
		if err != nil {
			return domain.Channel{}, err
		}
		if err := tx.StartChannelNaming(channel.ID); err != nil {
			return domain.Channel{}, err
		}
		scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
		for _, bot := range in.BotIDs {
			member, err := saveMember(tx, scope, "", domain.LocalUser, domain.MemberInput{BotID: bot}, "", domain.ManualJoin)
			if err != nil {
				return domain.Channel{}, err
			}
			emit(events, domain.EventMember, scope, member.ID)
		}
		if len(in.BotIDs) > 0 {
			if _, err := s.refreshAdministrator(tx, events, scope); err != nil {
				return domain.Channel{}, err
			}
		}
		return tx.Channel(scope)
	})
}
