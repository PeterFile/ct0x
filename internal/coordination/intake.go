package coordination

import (
	"regexp"
	"strings"
	"unicode"
)

type Intent int

const (
	Discuss Intent = iota
	RequestWork
	BeginWork
	AddConstraint
)

var issuePattern = regexp.MustCompile(`(?i)\b[A-Z][A-Z0-9]{1,20}-[0-9]+\b|#[0-9]+`)

func Issue(text string) string {
	return strings.ToUpper(issuePattern.FindString(text))
}

func ExplicitTopic(text string) string {
	for _, prefix := range []string{"新话题：", "新话题:", "新议题：", "新议题:", "话题：", "话题:"} {
		if title, ok := strings.CutPrefix(text, prefix); ok {
			parts := strings.FieldsFunc(title, func(r rune) bool { return r == '\n' || r == '。' || r == '，' || r == '；' })
			if len(parts) > 0 {
				return strings.TrimSpace(parts[0])
			}
		}
	}
	return ""
}

func Classify(text string) Intent {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "只讨论") || strings.HasPrefix(text, "先讨论") || strings.HasPrefix(text, "暂不执行") {
		return Discuss
	}
	for _, prefix := range []string{"补充约束", "新增约束", "补充要求", "修改约束", "约束：", "要求变更"} {
		if strings.HasPrefix(text, prefix) {
			return AddConstraint
		}
	}
	for _, command := range []string{"按刚才讨论的开始做", "按刚才说的开始做", "按刚才讨论的做", "开始执行", "开始做", "现在开始做", "开工", "按上面的方案执行", "按讨论结果执行"} {
		if strings.HasPrefix(text, command) {
			return BeginWork
		}
	}
	for _, prefix := range []string{"请帮我", "帮我", "请执行", "请完成", "请调查", "请实现", "请修复", "请修改", "请写", "请整理", "请分析", "please implement ", "please write ", "please investigate ", "please fix "} {
		if strings.HasPrefix(strings.ToLower(text), prefix) {
			return RequestWork
		}
	}
	return Discuss
}

func Title(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if i := strings.IndexFunc(string(runes), func(r rune) bool { return r == '\n' || r == '。' || r == '！' }); i > 0 {
		runes = []rune(string(runes)[:i])
	}
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return strings.TrimFunc(string(runes), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
}
