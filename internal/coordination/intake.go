package coordination

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Intent int

const (
	Discuss Intent = iota
	RequestWork
	BeginWork
	AddConstraint
	HoldWork
)

var issuePattern = regexp.MustCompile(`(?i)\b[A-Z][A-Z0-9]{1,20}-[0-9]+\b|#[0-9]+`)

func Issue(text string) (string, bool) {
	var issue string
	for _, match := range issuePattern.FindAllString(unquoted(text), -1) {
		match = strings.ToUpper(match)
		if issue != "" && match != issue {
			return "", true
		}
		issue = match
	}
	return issue, false
}

func TopicText(text string) string {
	return topicTokens(unquoted(text))
}

func MatchesTopic(text, label string) bool {
	label = topicTokens(label)
	return utf8.RuneCountInString(strings.ReplaceAll(label, " ", "")) >= 3 && strings.Contains(text, label)
}

func topicTokens(text string) string {
	var result strings.Builder
	word := false
	for _, r := range text {
		if r >= '！' && r <= '～' {
			r -= 0xfee0
		}
		r = unicode.ToLower(r)
		switch {
		case unicode.Is(unicode.Han, r):
			result.WriteByte(' ')
			result.WriteRune(r)
			word = false
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if !word {
				result.WriteByte(' ')
			}
			result.WriteRune(r)
			word = true
		default:
			word = false
		}
	}
	result.WriteByte(' ')
	return result.String()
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

var (
	intentStatement = regexp.MustCompile(`[^。！？!?；;]+[！？!?]?`)
	startDirective  = regexp.MustCompile(
		`^(?:(?:好(?:的|吧)?|行|可以|我(?:同意|确认|决定))[，,：: ]*)?(?:那就|就)?(?:现在|马上|接下来|正式)?(?:请|麻烦)?(?:你们?)?` +
			`(?:(?:按(?:照)?|照)(?:刚才|之前|上面|讨论|这|那|约定|方案|计划|已定|\x{fffc})[^，,：:\n]{0,28}?(?:开始做|开始执行|执行|落实|办|做)|交给你们?(?:来)?做|开始做|开始执行|开工|动手)吧?(?:[[:space:]，,：:.]|$)`)
	holdDirective = regexp.MustCompile(
		`^(?:请)?(?:(?:这个方案|这项工作|目前|现在|先|暂时|还) *)*(?:(?:不要|别|不用|不必|不许|不允许|暂不|先不)(?:再)?(?:开始|开工|执行|做|动手|开展)|(?:暂缓|暂停)(?:开始|开工|执行|动手|开展))`)
)

func Classify(text string) Intent {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "只讨论") || strings.HasPrefix(text, "先讨论") {
		return Discuss
	}
	for _, prefix := range []string{"补充约束", "新增约束", "补充要求", "修改约束", "约束：", "要求变更"} {
		if strings.HasPrefix(text, prefix) {
			return AddConstraint
		}
	}
	intent := Discuss
	for _, statement := range intentStatement.FindAllString(unquoted(text), -1) {
		statement = strings.TrimSpace(statement)
		if strings.HasSuffix(statement, "？") || strings.HasSuffix(statement, "?") {
			continue
		}
		for _, clause := range strings.FieldsFunc(statement, func(r rune) bool { return r == '，' || r == ',' }) {
			if holdDirective.MatchString(strings.TrimSpace(clause)) {
				return HoldWork
			}
		}
		if startDirective.MatchString(statement) {
			intent = BeginWork
		} else if intent == Discuss && workRequest(statement) {
			intent = RequestWork
		}
	}
	return intent
}

func workRequest(statement string) bool {
	statement = strings.ToLower(statement)
	for _, prefix := range []string{"请帮我", "帮我", "请执行", "请完成", "请调查", "请实现", "请修复", "请修改", "请写", "请整理", "请分析", "please implement ", "please write ", "please investigate ", "please fix "} {
		if strings.HasPrefix(statement, prefix) {
			return true
		}
	}
	return false
}

func unquoted(text string) string {
	var outside strings.Builder
	var closing []rune
	quotes := map[rune]rune{'“': '”', '‘': '’', '「': '」', '『': '』', '"': '"', '`': '`'}
	lineQuote := false
	lineStart := true
	for _, r := range text {
		if len(closing) == 0 {
			if r == '\n' {
				lineStart, lineQuote = true, false
				outside.WriteRune(r)
				continue
			}
			if lineStart && !unicode.IsSpace(r) {
				lineStart, lineQuote = false, r == '>'
			}
			if lineQuote {
				continue
			}
		}
		if n := len(closing); n != 0 && closing[n-1] == r {
			closing = closing[:n-1]
		} else if end, opens := quotes[r]; opens {
			if len(closing) == 0 {
				outside.WriteRune('\ufffc')
			}
			closing = append(closing, end)
		} else if len(closing) == 0 {
			outside.WriteRune(r)
		}
	}
	return outside.String()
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
