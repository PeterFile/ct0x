package platform

import (
	"context"
	"path/filepath"
	"strings"
	"unicode"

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
	change, err := s.prepareQuickChannel(in)
	if err != nil {
		return domain.Channel{}, err
	}
	return mutate(ctx, s, "create_quick_channel", domain.LocalUser, "workspace", m, change)
}

func (s *Service) prepareQuickChannel(in domain.QuickChannelInput) (command[domain.Channel], error) {
	in.GroupName = strings.TrimSpace(in.GroupName)
	if in.BotGroup {
		if in.ProjectID != "" || in.RootPath != "" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "群聊不能绑定项目或本地文件夹"}
		}
		if len(in.BotIDs) < domain.MinBotGroupMembers || len(in.BotIDs) > domain.MaxBotGroupMembers {
			return nil, domain.Problem{Code: domain.Invalid, Message: "请选择 2 到 6 个 Bot 创建群聊"}
		}
		if !validDirectTitle(in.GroupName) {
			return nil, domain.Problem{Code: domain.Invalid, Message: "请填写不超过 120 个字符的群聊名称"}
		}
		if in.GroupName == "" {
			in.GroupName = "新群聊"
		}
	} else if in.GroupName != "" || in.ProjectID != "" && in.RootPath != "" {
		return nil, domain.Invalid
	}
	seen := make(map[domain.ID]bool, len(in.BotIDs))
	for _, id := range in.BotIDs {
		if id == "" || seen[id] {
			return nil, domain.Problem{Code: domain.Invalid, Message: "群聊成员不能为空或重复"}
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
			return nil, err
		}
		project.Unassigned = in.RootPath == ""
	}
	return func(tx domain.Transaction, events *[]domain.Event) (domain.Channel, error) {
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
		var channel domain.Channel
		var err error
		if in.BotGroup {
			channel, err = createEmptyChannel(tx, events, project.ID, domain.ChannelInput{Name: in.GroupName})
		} else {
			var name string
			name, err = tx.QuickChannelName(project.ID)
			if err != nil {
				return domain.Channel{}, err
			}
			channel, err = s.insertChannel(tx, events, project.ID, domain.ChannelInput{Name: name})
			if err == nil {
				err = tx.StartChannelNaming(channel.ID)
			}
		}
		if err != nil {
			return domain.Channel{}, err
		}
		scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
		for _, bot := range in.BotIDs {
			member, err := saveMember(tx, scope, "", domain.LocalUser, domain.MemberInput{BotID: bot}, "", domain.ManualJoin)
			if err != nil {
				return domain.Channel{}, err
			}
			emit(events, domain.EventMember, scope, member.ID)
			if in.BotGroup {
				if _, err := recordMessage(tx, events, scope, member.ID, domain.SourcePlatform, publicBotText(member.Name)+" 加入了群聊"); err != nil {
					return domain.Channel{}, err
				}
			}
		}
		if in.BotGroup {
			if err := tx.RegisterBotGroup(scope); err != nil {
				return domain.Channel{}, err
			}
		} else if len(in.BotIDs) > 0 {
			if _, err := s.refreshAdministrator(tx, events, scope); err != nil {
				return domain.Channel{}, err
			}
		}
		return tx.Channel(scope)
	}, nil
}

func recordGroupChange(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, member domain.Member) error {
	if member.BotID == "" {
		return nil
	}
	c, err := tx.Channel(scope)
	if err != nil || !c.BotGroup {
		return err
	}
	suffix := " 加入了群聊"
	if member.Status == domain.MemberLeft {
		suffix = " 退出了群聊"
	}
	_, err = recordMessage(tx, events, scope, member.ID, domain.SourcePlatform, publicBotText(member.Name)+suffix)
	return err
}

func groupDelimiter(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(",，:：、。!！?？；;", r)
}

func groupAddressMatches(text, name string) bool {
	tail, ok := strings.CutPrefix(text, name)
	return ok && (tail == "" || strings.IndexFunc(tail, groupDelimiter) == 0)
}

func bindGroupAddresses(r domain.Reader, scope domain.Scope, in *domain.MessageInput) error {
	if in.TaskID != "" || in.SubareaID != "" || in.SteerTurnID != "" || in.QueueTurnID != "" || len(in.RecipientMemberIDs) != 0 {
		return nil
	}
	text := strings.TrimSpace(in.Content)
	if !strings.HasPrefix(text, "@") {
		return nil
	}
	c, err := r.Channel(scope)
	if err != nil || !c.BotGroup {
		return err
	}
	if len(in.References) > 16 {
		return domain.Invalid
	}
	var taskTitles []string
	for _, ref := range in.References {
		if ref.Kind != "task" {
			continue
		}
		task, err := r.Task(scope, ref.TaskID)
		if err != nil {
			return staleReference
		}
		taskTitles = append(taskTitles, task.Title)
	}
	team, err := r.Members(scope, domain.PageQuery{Limit: domain.MaxBotGroupMembers})
	if err != nil {
		return err
	}
	for strings.HasPrefix(text, "@") {
		text = text[1:]
		for _, title := range taskTitles {
			if groupAddressMatches(text, title) {
				return nil
			}
		}
		end := strings.IndexFunc(text, groupDelimiter)
		if end < 0 {
			end = len(text)
		}
		if strings.EqualFold(text[:end], "everyone") {
			if len(in.RecipientMemberIDs) != 0 {
				return domain.Problem{Code: domain.Invalid, Message: "请只点名要联系的 Bot，或在消息开头用 @everyone 群发"}
			}
			for _, member := range team.Items {
				in.RecipientMemberIDs = append(in.RecipientMemberIDs, member.ID)
			}
			return nil
		}
		var id domain.ID
		length := 0
		for _, member := range team.Items {
			if len(member.Name) > length && groupAddressMatches(text, member.Name) {
				id, length = member.ID, len(member.Name)
			}
		}
		if id == "" {
			return domain.Problem{Code: domain.Invalid, Message: "找不到开头 @ 指定的 Bot，请从群成员中选择"}
		}
		in.RecipientMemberIDs = append(in.RecipientMemberIDs, id)
		if len(in.RecipientMemberIDs) > maxChatRecipients {
			return domain.Invalid
		}
		text = strings.TrimLeftFunc(text[length:], groupDelimiter)
	}
	return nil
}
