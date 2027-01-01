package platform

import (
	"context"
	"regexp"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

var directLookupQuestion = regexp.MustCompile(`^(?:你|我)?(?:能|可以)找到[ 　]*@?[ 　]*(.+)吗[?？]?$`)

func directLookupName(input string) string {
	match := directLookupQuestion.FindStringSubmatch(strings.TrimSpace(input))
	if match == nil {
		return ""
	}
	name := strings.TrimSpace(match[1])
	if name == "" || strings.ContainsAny(name, "@，,。；;：:？！?!“”‘’「」『』<>[]{}\x60/\"\\") ||
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 ||
		publicBotText(name) != name {
		return ""
	}
	return name
}

func matchDirectBot(name string, bots []domain.BotRosterEntry) domain.DirectLookup {
	result := domain.DirectLookup{State: domain.LookupMissing, Name: name}
	for _, bot := range bots {
		if bot.Name == name {
			return domain.DirectLookup{State: domain.LookupFound, BotID: bot.ID, Name: bot.Name}
		}
		if strings.EqualFold(bot.Name, name) {
			if result.State != domain.LookupMissing {
				result = domain.DirectLookup{State: domain.LookupAmbiguous, Name: name}
			} else {
				result.State, result.BotID, result.Name = domain.LookupFound, bot.ID, bot.Name
			}
		}
	}
	if result.State == domain.LookupMissing && combinedLookup(name, bots) {
		return domain.DirectLookup{}
	}
	return result
}

func combinedLookup(name string, bots []domain.BotRosterEntry) bool {
	for i, separator := range name {
		if !strings.ContainsRune("和与、", separator) {
			continue
		}
		before := strings.TrimSpace(name[:i])
		after := strings.TrimSpace(name[i+len(string(separator)):])
		if before == "" || after == "" {
			continue
		}
		left, right := false, false
		for _, bot := range bots {
			left = left || strings.EqualFold(bot.Name, before)
			right = right || strings.EqualFold(bot.Name, after)
		}
		if left && right {
			return true
		}
	}
	return false
}

func (s *Service) checkLookupProject(r domain.Reader, chat domain.DirectChat) error {
	if chat.ProjectID == "" {
		return nil
	}
	_, err := s.directTarget(r, chat.DirectChatInput)
	return err
}

func (s *Service) recordDirectLookup(tx domain.Transaction, chat domain.DirectChat, msg domain.Message, origin domain.DirectInputOrigin, in domain.DirectMessageInput) (bool, error) {
	if origin == domain.DirectScheduledInput || len(in.AttachmentIDs) != 0 || in.ReplyToMessageID != "" {
		return false, nil
	}
	name := directLookupName(msg.Content)
	if name == "" {
		return false, nil
	}
	if origin != domain.DirectLocalInput || chat.Branch != nil || msg.SourceKind != domain.SourceUser ||
		msg.SenderID != domain.LocalUser || msg.DirectChatID != chat.ID || msg.InheritedAuthor != "" {
		return false, domain.Problem{Code: domain.Forbidden, Message: "请在本机工作台与主 Bot 的原私聊中查询。"}
	}
	if err := s.checkLookupProject(tx, chat); err != nil {
		return false, err
	}
	bots, err := tx.DirectLookupNames(chat.ID)
	if err != nil {
		return false, err
	}
	if len(bots) == 0 {
		return false, domain.Problem{Code: domain.Conflict, Message: "请向当前主 Bot 查询工作区名册。"}
	}
	lookup := matchDirectBot(name, bots)
	var text string
	switch lookup.State {
	case domain.LookupFound:
		text = "查询时在当前工作区找到了「" + lookup.Name + "」。"
	case domain.LookupMissing:
		text = "查询时在当前工作区没有找到「" + name + "」。"
	case domain.LookupAmbiguous:
		text = "有多位 Bot 的名称与「" + name + "」仅大小写不同，请按完整名称和大小写重新查询。"
	default:
		return false, domain.Problem{Code: domain.Invalid, Message: "请一次查询一位 Bot 的完整名称。"}
	}
	reply := quotedMessage(msg.Scope, domain.Platform, domain.SourcePlatform, text, domain.Message{})
	reply.DirectChatID = chat.ID
	if _, err := tx.InsertDirectMessage(reply); err != nil {
		return false, err
	}
	lookup.ChatID, lookup.MessageID = chat.ID, reply.ID
	return true, tx.InsertDirectLookup(msg.ID, lookup)
}

func (s *Service) DirectLookup(ctx context.Context, chat, reply domain.ID) (domain.DirectLookup, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.DirectLookup{}, domain.Forbidden
	}
	return view(ctx, s, func(r domain.Reader) (domain.DirectLookup, error) {
		c, err := s.directChat(r, chat)
		if err != nil {
			return domain.DirectLookup{}, err
		}
		if c.Branch != nil {
			return domain.DirectLookup{}, domain.Forbidden
		}
		if err := s.checkLookupProject(r, c); err != nil {
			return domain.DirectLookup{}, err
		}
		result, err := r.DirectLookup(chat, reply)
		if err != nil {
			return domain.DirectLookup{}, err
		}
		result.PublicRole = publicBotText(result.PublicRole)
		return result, nil
	})
}
