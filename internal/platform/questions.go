package platform

import (
	"slices"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

func validQuestionID(id domain.ID) bool {
	return len(id) > 0 && len(id) <= 128 && strings.IndexFunc(string(id), unicode.IsSpace) < 0 && strings.IndexFunc(string(id), unicode.IsControl) < 0
}

func validateQuestionItems(items []domain.QuestionItem) error {
	if len(items) > 12 {
		return domain.Invalid
	}
	questions := make(map[domain.ID]bool)
	for _, item := range items {
		if !validQuestionID(item.ID) || questions[item.ID] || strings.TrimSpace(item.Text) == "" || len(item.Options) < 2 || len(item.Options) > 20 {
			return domain.Invalid
		}
		questions[item.ID] = true
		switch item.Kind {
		case domain.QuestionYesNo:
			if len(item.Options) != 2 {
				return domain.Invalid
			}
		case domain.QuestionSingle, domain.QuestionMultiple:
		default:
			return domain.Invalid
		}
		options := make(map[domain.ID]bool)
		labels := make(map[string]bool)
		recommended := 0
		for _, option := range item.Options {
			label := strings.TrimSpace(option.Label)
			if !validQuestionID(option.ID) || options[option.ID] || label == "" || labels[label] {
				return domain.Invalid
			}
			options[option.ID], labels[label] = true, true
			if strings.TrimSpace(option.RecommendedReason) != "" {
				recommended++
			}
		}
		if item.Kind != domain.QuestionMultiple && recommended > 1 {
			return domain.Invalid
		}
	}
	return nil
}

func questionMessage(q domain.DecisionQuestion) string {
	if len(q.Items) == 0 {
		return q.Text
	}
	var b strings.Builder
	b.WriteString(q.Text)
	for _, item := range q.Items {
		if len(q.Items) > 1 || item.Text != q.Text {
			b.WriteString("\n\n" + item.Text)
		}
		if item.Kind == domain.QuestionMultiple {
			b.WriteString("（可多选）")
		}
		for _, option := range item.Options {
			b.WriteString("\n- " + option.Label)
			if option.Impact != "" {
				b.WriteString("，" + option.Impact)
			}
			if option.RecommendedReason != "" {
				b.WriteString("（推荐，" + option.RecommendedReason + "）")
			}
		}
	}
	return b.String()
}

func bindQuestionAnswers(items []domain.QuestionItem, in domain.AnswerInput) (domain.AnswerInput, error) {
	if len(items) == 0 || in.OptionIndex != nil || in.MemberID != "" || in.Permanent || in.Review != nil {
		return in, domain.Invalid
	}
	in.Text = strings.TrimSpace(in.Text)
	if len(in.Answers) == 0 && in.Text != "" && len(in.Text) <= maxChatMessageBytes {
		return in, nil
	}
	if in.Text != "" || len(in.Answers) != len(items) {
		return in, domain.Invalid
	}
	byID := make(map[domain.ID]domain.QuestionAnswer, len(items))
	for _, answer := range in.Answers {
		byID[answer.QuestionID] = answer
	}
	lines := make([]string, 0, len(items))
	in.Answers = make([]domain.QuestionAnswer, 0, len(items))
	for _, item := range items {
		answer, ok := byID[item.ID]
		if !ok || len(answer.OptionIDs) > len(item.Options) || (item.Kind != domain.QuestionMultiple && len(answer.OptionIDs) > 1) {
			return in, domain.Invalid
		}
		var chosen []domain.ID
		var parts []string
		for _, option := range item.Options {
			if slices.Contains(answer.OptionIDs, option.ID) {
				chosen = append(chosen, option.ID)
				parts = append(parts, option.Label)
			}
		}
		answer.Text = strings.TrimSpace(answer.Text)
		if len(chosen) != len(answer.OptionIDs) || (len(chosen) == 0 && answer.Text == "") {
			return in, domain.Invalid
		}
		answer.OptionIDs = chosen
		if answer.Text != "" {
			parts = append(parts, answer.Text)
		}
		in.Answers = append(in.Answers, answer)
		lines = append(lines, item.Text+" "+strings.Join(parts, "，"))
	}
	in.Text = strings.Join(lines, "\n")
	if len(in.Text) > maxChatMessageBytes {
		return in, domain.Invalid
	}
	return in, nil
}
