package platform

import (
	"errors"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type directBotPart struct {
	Text  string
	BotID domain.ID
}

func botPartsText(parts []directBotPart) string {
	var text strings.Builder
	for _, part := range parts {
		text.WriteString(part.Text)
	}
	return text.String()
}

func recordDirectBotParts(tx domain.Transaction, m domain.Message, parts ...directBotPart) error {
	if m.DirectChatID == "" || m.InheritedAuthor != "" || !utf8.ValidString(m.Content) || m.Content != botPartsText(parts) ||
		m.SourceKind != domain.SourcePlatform && m.SourceKind != domain.SourceMember ||
		m.SourceKind == domain.SourcePlatform && m.SenderID != domain.Platform {
		return domain.PreconditionFailed
	}
	var start int
	var spans []domain.DirectBotSpan
	for _, part := range parts {
		if !utf8.ValidString(part.Text) {
			return domain.PreconditionFailed
		}
		length := utf8.RuneCountInString(part.Text)
		if part.BotID != "" {
			if length == 0 {
				return domain.PreconditionFailed
			}
			bot, err := tx.Bot(part.BotID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return err
			}
			if err != nil || bot.Name != part.Text {
				return nil
			}
			spans = append(spans, domain.DirectBotSpan{Start: start, Length: length, BotID: part.BotID})
		}
		start += length
	}
	if len(spans) == 0 || publicHandoffText(m.Content) != m.Content {
		return nil
	}
	return tx.RecordDirectBotParts(m, spans)
}

func teamCreatedParts(bots []domain.PlannedBot) []directBotPart {
	parts := []directBotPart{{Text: "已创建 Bot "}}
	for i, bot := range bots {
		if i != 0 {
			parts = append(parts, directBotPart{Text: "、"})
		}
		parts = append(parts, directBotPart{Text: bot.Name, BotID: bot.BotID})
	}
	return append(parts, directBotPart{Text: "。"})
}

func contactParts(before string, id domain.ID, name, after string) []directBotPart {
	return []directBotPart{{Text: before}, {Text: name, BotID: id}, {Text: after}}
}
