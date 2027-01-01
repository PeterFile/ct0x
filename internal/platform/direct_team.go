package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

var teamAvatars = [...]domain.BotAvatar{
	{Shape: "star", Tint: "orange"}, {Shape: "bean", Tint: "cyan"}, {Shape: "egg", Tint: "violet"},
	{Shape: "clover", Tint: "green"}, {Shape: "hex", Tint: "magenta"}, {Shape: "pebble", Tint: "blue"},
}

const maxTeamSize = len(teamAvatars)

func teamField(value string, maxRunes int) bool {
	return value != "" && utf8.RuneCountInString(value) <= maxRunes && !strings.ContainsRune(value, utf8.RuneError) &&
		!strings.Contains(value, "[已脱敏]") && !strings.Contains(value, "[已隐藏凭据]") && publicBotText(value) == value &&
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

func decodeTeamPlan(raw json.RawMessage) []domain.PlannedBot {
	var kind string
	var items []json.RawMessage
	if !decodeActionObject(raw, map[string]any{"kind": &kind, "bots": &items}) || kind != "create_team" ||
		len(items) < 1 || len(items) > maxTeamSize {
		return nil
	}
	bots := make([]domain.PlannedBot, len(items))
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		bot := &bots[i]
		if !decodeActionObject(item, map[string]any{"name": &bot.Name, "role": &bot.Role}) {
			return nil
		}
		bot.Name, bot.Role = strings.TrimSpace(bot.Name), strings.TrimSpace(bot.Role)
		key := strings.ToLower(bot.Name)
		if seen[key] || !teamField(bot.Name, 40) || !teamField(bot.Role, 500) ||
			strings.ContainsAny(bot.Name, "@<>[]{}#\x60/\\") {
			return nil
		}
		seen[key] = true
		bot.Avatar = teamAvatars[i]
	}
	return bots
}

func teamNameAvailable(r domain.Reader, bots []domain.PlannedBot) error {
	for _, bot := range bots {
		used, err := r.BotNameInUse(bot.Name)
		if err != nil {
			return err
		}
		if used {
			return domain.Problem{Code: domain.Conflict, Message: "工作区已有同名 Bot，请换名后重新规划"}
		}
	}
	return nil
}

func (s *Service) createPlannedBots(tx domain.Transaction, events *[]domain.Event, plan *domain.DirectTeamPlan, publish bool) ([]domain.Bot, error) {
	created := make([]domain.Bot, 0, len(plan.Bots))
	for i, member := range plan.Bots {
		input := domain.BotInput{
			Name: member.Name, Role: member.Role, Avatar: member.Avatar,
			ProviderID: plan.Model.ProviderID, Model: &plan.Model.Model, ThinkingLevel: &plan.Model.ThinkingLevel,
			Tools: []domain.ToolName{domain.ToolReadHistory},
		}
		if publish {
			input.PublicRole = &member.Role
		}
		bot, err := s.saveBot(tx, events, "", input)
		if err != nil {
			return nil, err
		}
		created = append(created, bot)
		plan.Bots[i].BotID = bot.ID
	}
	plan.State = domain.DirectTeamCreated
	return created, nil
}

func teamNames(bots []domain.PlannedBot) []string {
	names := make([]string, len(bots))
	for i, bot := range bots {
		names[i] = bot.Name
	}
	return names
}

func teamCreatedText(bots []domain.PlannedBot) string {
	return botPartsText(teamCreatedParts(bots))
}

func embeddedTeamProposal(text string) bool {
	if !strings.Contains(text, "{") {
		return false
	}
	lower := strings.ToLower(text)
	return strings.Contains(lower, `"proposal"`) || strings.Contains(lower, "create_team")
}

func (s *Service) applyDirectAction(tx domain.Transaction, events *[]domain.Event, j directJob, action directAction, message *domain.Message) (*domain.DirectTeamPlan, []domain.Bot, error) {
	reply, raw, ok := actionReply(message.Content)
	if !ok || embeddedTeamProposal(reply) {
		if action.kind != suggestTeam || strings.HasPrefix(strings.TrimSpace(message.Content), "{") || embeddedTeamProposal(message.Content) {
			message.Content = "未收到有效的组队方案，未创建 Bot。请重新说明工作目标和分工。"
		}
		return nil, nil, nil
	}
	message.Content = reply
	if raw == nil {
		if action.kind == createTeam {
			message.Content += "\n\n本轮未创建 Bot。"
		}
		return nil, nil, nil
	}
	decline := func(reason string) (*domain.DirectTeamPlan, []domain.Bot, error) {
		if action.kind != suggestTeam {
			message.Content = reason
		}
		return nil, nil, nil
	}
	bots := decodeTeamPlan(raw)
	if len(bots) == 0 || action.kind == suggestTeam && len(bots) != 1 {
		return decline("组队方案中的名称或职责无效，未创建 Bot。请重新说明分工。")
	}
	if action.kind == suggestTeam && !action.allowsSpecialist(bots[0]) {
		return nil, nil, nil
	}
	target, err := s.newDirectTarget(tx, j.chat.DirectChatInput)
	if err != nil || !target.bot.UpdatedAt.Equal(j.bot.UpdatedAt) || j.turn.BrowserRead != nil || j.turn.Origin != domain.DirectLocalInput {
		return decline("私聊或 Bot 配置已变化，未创建 Bot。请重新规划。")
	}
	if err := teamNameAvailable(tx, bots); err != nil {
		if !errors.Is(err, domain.Conflict) {
			return nil, nil, err
		}
		return decline("工作区已有同名 Bot，这次没有创建任何 Bot。请换名后重新规划。")
	}
	plan := &domain.DirectTeamPlan{
		SourceTurnID: j.turn.ID, SourceVersion: j.bot.UpdatedAt, ChatID: j.chat.ID, MessageID: message.ID,
		State: domain.DirectTeamPending, ExpiresAt: now().Add(24 * time.Hour), Model: j.bot.BotModel, Bots: bots,
	}
	if action.kind != createTeam {
		return plan, nil, nil
	}
	current, err := tx.DirectChat(j.chat.ID)
	if err != nil {
		return nil, nil, err
	}
	if current.LastMessageID != j.turn.MessageID {
		message.Content = "收到了更新的消息。请先核对分工。"
		return plan, nil, nil
	}
	sizeMatches := action.count == len(bots) || action.count == 0 && len(bots) >= 2
	if !sizeMatches || len(action.names) != 0 && !slices.Equal(action.names, teamNames(bots)) {
		message.Content = "方案中的名称或人数与请求不同，请先核对。"
		return plan, nil, nil
	}
	created, err := s.createPlannedBots(tx, events, plan, false)
	if err != nil {
		return nil, nil, err
	}
	message.Content = teamCreatedText(bots)
	return plan, created, nil
}

func (s *Service) DirectTeamPlan(ctx context.Context, chat, message domain.ID) (domain.DirectTeamPlan, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.DirectTeamPlan{}, domain.Forbidden
	}
	return view(ctx, s, func(r domain.Reader) (domain.DirectTeamPlan, error) {
		c, err := s.readableDirectChat(r, chat)
		if err != nil {
			return domain.DirectTeamPlan{}, err
		}
		p, err := r.DirectTeamPlan(c.ID, message)
		if err == nil && p.State == domain.DirectTeamPending && !now().Before(p.ExpiresAt) {
			p.State = domain.DirectTeamExpired
		}
		if err == nil {
			_, err = reviewTeam(r, c, &p)
		}
		return p, err
	})
}

func (s *Service) DecideDirectTeam(ctx context.Context, chat, message domain.ID, in domain.DirectTeamDecision, m domain.Mutation) (domain.DirectTeamPlan, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.DirectTeamPlan{}, domain.Forbidden
	}
	group := in.Action == "create_group" || in.Action == "group"
	if !group && in.Action != "create" && in.Action != "dismiss" || in.Action == "dismiss" && in.PublishRoles ||
		(group || in.PublishRoles) != (in.Review != "") {
		return domain.DirectTeamPlan{}, domain.Invalid
	}
	var created []domain.Bot
	var plan domain.DirectTeamPlan
	var c domain.DirectChat
	_, err := guardedMutation(ctx, s, "decide_direct_team", domain.LocalUser, message, m, func(tx domain.Transaction) error {
		var err error
		c, err = s.directChat(tx, chat)
		if err != nil {
			return err
		}
		plan, err = tx.DirectTeamPlan(c.ID, message)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.DirectTeamPlan, error) {
		alreadyCreated := in.Action == "group"
		if plan.Group != nil || alreadyCreated && plan.State != domain.DirectTeamCreated || !alreadyCreated && plan.State != domain.DirectTeamPending {
			return plan, domain.Problem{Code: domain.Conflict, Message: "组队方案已处理，请查看最新结果"}
		}
		if in.Action == "dismiss" {
			plan.State = domain.DirectTeamDismissed
			emit(events, domain.EventDirectChat, domain.Scope{}, c.ID)
			return plan, tx.ResolveDirectTeamPlan(plan)
		}
		if !alreadyCreated && !now().Before(plan.ExpiresAt) {
			return plan, domain.Problem{Code: domain.Conflict, Message: "组队方案已过期，请重新规划"}
		}
		if err := checkDirectOutcome(tx, c.ID); err != nil {
			return plan, err
		}
		turn, err := tx.DirectTurn(plan.SourceTurnID)
		if err != nil || c.Branch != nil || !verifiedDirectProposalTurn(turn, c.ID, message) {
			return plan, domain.Forbidden
		}
		source, err := tx.DirectMessage(c.ID, turn.MessageID)
		if err != nil || source.SourceKind != domain.SourceUser || source.SenderID != c.OwnerID ||
			source.Sequence != turn.ContextThrough || source.ReplyToMessageID != "" || source.InheritedAuthor != "" || reportedBotRequest(source.Content) {
			return plan, domain.Problem{Code: domain.Forbidden, Message: "无法核实原始组队指令，请在私聊中直接说明你的要求。"}
		}
		if requestedTeam(source.Content).kind == "" {
			valid, err := tx.RepeatedDirectTask(turn, turn.UpdatedAt.AddDate(0, 0, -30))
			if err != nil {
				return plan, err
			}
			if !valid || !canSuggestBot(source.Content) {
				return plan, domain.Forbidden
			}
		}
		target, err := s.newDirectTarget(tx, c.DirectChatInput)
		if err != nil {
			return plan, err
		}
		if !target.bot.UpdatedAt.Equal(plan.SourceVersion) || target.bot.BotModel != plan.Model {
			return plan, domain.Problem{Code: domain.Conflict, Message: "Bot 配置已更新，请重新规划"}
		}
		if group && (len(plan.Bots) < domain.MinBotGroupMembers || len(plan.Bots) > domain.MaxBotGroupMembers) {
			return plan, domain.Problem{Code: domain.Invalid, Message: "建群需要同一主机上的 2 到 6 个 Bot"}
		}
		if in.Review != "" {
			bots, err := reviewTeam(tx, c, &plan)
			if err != nil {
				return plan, err
			}
			if in.Review != plan.Review || in.PublishRoles && !plan.CanPublish {
				return plan, domain.Problem{Code: domain.Conflict, Message: "团队资料已变化，请重新核对成员和公开范围"}
			}
			if alreadyCreated && in.PublishRoles {
				if err := s.publishTeamRoles(tx, events, bots); err != nil {
					return plan, err
				}
			}
		}
		var text string
		if !alreadyCreated {
			if err := teamNameAvailable(tx, plan.Bots); err != nil {
				return plan, err
			}
			created, err = s.createPlannedBots(tx, events, &plan, in.PublishRoles)
			if err != nil {
				return plan, err
			}
			if err := tx.ResolveDirectTeamPlan(plan); err != nil {
				return plan, err
			}
			text = teamCreatedText(plan.Bots)
		}
		if group {
			channel, err := s.createTeamGroup(tx, events, plan)
			if err != nil {
				return plan, err
			}
			plan.Group = &domain.DirectTeamGroup{Scope: domain.Scope{ProjectID: channel.ProjectID, ChannelID: channel.ID}, Name: channel.Name}
			text += "已创建群聊「" + channel.Name + "」。"
		}
		if in.PublishRoles {
			plan.RolesPublished = true
			text += "已向工作区公开团队职责。"
		}
		plan.Review, plan.CanPublish = "", false
		note := quotedMessage(domain.Scope{ProjectID: c.ProjectID}, domain.Platform, domain.SourcePlatform, text, domain.Message{})
		note.DirectChatID = c.ID
		if _, err := tx.InsertDirectMessage(note); err != nil {
			return plan, err
		}
		if !alreadyCreated {
			parts := teamCreatedParts(plan.Bots)
			parts = append(parts, directBotPart{Text: strings.TrimPrefix(text, botPartsText(parts))})
			if err := recordDirectBotParts(tx, note, parts...); err != nil {
				return plan, err
			}
		}
		emit(events, domain.EventDirectChat, domain.Scope{}, c.ID)
		return plan, nil
	})
	if err != nil {
		return domain.DirectTeamPlan{}, err
	}
	if len(created) > 0 {
		s.ensureBotDocuments(ctx, created, true)
	}
	return s.DirectTeamPlan(ctx, chat, message)
}
