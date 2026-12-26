package platform

import (
	"fmt"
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
		return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items 最多包含 12 个问题（当前 %d 个），请合并后重试", len(items))}
	}
	questions := make(map[domain.ID]bool)
	for i, item := range items {
		if !validQuestionID(item.ID) {
			return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].id=%q 无效，必须为 1 到 128 字节且不含空白或控制字符的标识", i, item.ID)}
		}
		if questions[item.ID] {
			return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].id=%q 重复，每个问题的 id 必须唯一", i, item.ID)}
		}
		if strings.TrimSpace(item.Text) == "" {
			return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].text 不能为空，请填写问题内容", i)}
		}
		if len(item.Options) < 2 || len(item.Options) > 20 {
			return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].options 数量无效（当前 %d 项），必须提供 2 到 20 个选项", i, len(item.Options))}
		}
		questions[item.ID] = true
		switch item.Kind {
		case domain.QuestionYesNo:
			if len(item.Options) != 2 {
				return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d] 题型为 yes_no 时必须恰好提供 2 个选项（当前 %d 个）", i, len(item.Options))}
			}
		case domain.QuestionSingle, domain.QuestionMultiple:
		default:
			return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].kind=%q 无效，允许值为：yes_no、single、multiple", i, item.Kind)}
		}
		options := make(map[domain.ID]bool)
		labels := make(map[string]bool)
		recommended := 0
		for j, option := range item.Options {
			label := strings.TrimSpace(option.Label)
			if !validQuestionID(option.ID) {
				return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].options[%d].id=%q 无效，必须为 1 到 128 字节且不含空白或控制字符的标识", i, j, option.ID)}
			}
			if options[option.ID] {
				return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].options[%d].id=%q 重复，同题内选项 id 必须唯一", i, j, option.ID)}
			}
			if label == "" {
				return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].options[%d].label 不能为空", i, j)}
			}
			if labels[label] {
				return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d].options[%d].label=%q 重复，同题内选项文案必须唯一", i, j, label)}
			}
			options[option.ID], labels[label] = true, true
			if strings.TrimSpace(option.RecommendedReason) != "" {
				recommended++
			}
		}
		if item.Kind != domain.QuestionMultiple && recommended > 1 {
			return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 items[%d] 为单选题（%s），最多只能推荐 1 个选项（当前 %d 个）", i, item.Kind, recommended)}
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
	if len(items) == 0 || in.OptionIndex != nil || in.MemberID != "" || in.Permanent {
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
