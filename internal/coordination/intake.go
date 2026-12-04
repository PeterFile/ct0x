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
	DiscussOnly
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

const (
	DiscussionDirectiveKeyword = "讨论"
	contrastConnector          = `(?:但是?|不过|然而|可是)`
)

var (
	intentStatement    = regexp.MustCompile(`[^。！？!?；;]+[！？!?]?`)
	courtesyQuestion   = regexp.MustCompile(`^(?:(?:可以|好|行)吗|可不可以|好不好|行不行|(?:明白|清楚)了?吗)$`)
	questionWord       = regexp.MustCompile(`谁|什么|啥|哪[一些个里儿种]|怎么|怎样|如何|何时|为何|多少|多久`)
	conditionalClause  = regexp.MustCompile(`(?i)^(?:如果|假如|若|要是|除非|(?:if|unless|when)\b)`)
	restrictionToken   = regexp.MustCompile(`/` + writeFilePath + `|` + contrastConnector + writeExtension + `|(` + contrastConnector + `)`)
	reminderPrefix     = regexp.MustCompile(`^[\t\p{Zs}]*(?:请[\t\p{Zs}]*)?(?:注意|留意|提醒(?:一下)?)[\t\p{Zs}]*[：:]`)
	constraintEnvelope = regexp.MustCompile(`^(?:(补充约束|新增约束|补充要求|修改约束|要求变更)(?: *[：:])?|(约束|验收)[：:]) *`)
	startDirective     = regexp.MustCompile(
		`^(?:(?:好(?:的|吧)?|行|可以|我(?:同意|确认|决定))[，,：: ]*)?(?:那就|就)?(?:现在|马上|接下来|正式)?(?:请|麻烦)?(?:你们?)?` +
			`(?:(?:按(?:照)?|照)(?:刚才|之前|上面|讨论|这|那|约定|方案|计划|已定|\x{fffc})[^，,：:\n]{0,28}?(?:开始做|开始执行|执行|落实|办|做)|交给你们?(?:来)?做|开始做|开始执行|开工|动手)吧?(?:[[:space:]，,：:.]|$)`)
	holdDirective = regexp.MustCompile(
		`^(?:请)?(?:(?:这个方案|这项工作|目前|现在|先|暂时|还) *)*(?:(?:不要|别|不用|不必|不许|不允许|暂不|先不)(?:再)?(?:开始|开工|执行|做|动手|开展)|(?:暂缓|暂停)(?:开始|开工|执行|动手|开展))`)
	discussOnlyDirective = regexp.MustCompile(`^(?:(?:请|我们|这次|本次|本轮|现在|暂时|先) *)*(?:只|仅|先)` + DiscussionDirectiveKeyword)
)

type ConstraintMode int

const (
	NotConstraint ConstraintMode = iota
	ReplaceConstraints
	AppendConstraint
)

func constraintBody(text string) (string, ConstraintMode) {
	match := constraintEnvelope.FindStringSubmatch(text)
	if match == nil {
		return text, NotConstraint
	}
	body := text[len(match[0]):]
	if match[2] == "验收" {
		return body, NotConstraint
	}
	switch match[1] {
	case "补充约束", "新增约束", "补充要求":
		return body, AppendConstraint
	default:
		return body, ReplaceConstraints
	}
}

func restrictionBody(clause string) string {
	if prefix := reminderPrefix.FindStringIndex(clause); prefix != nil {
		return strings.TrimSpace(clause[prefix[1]:])
	}
	return clause
}

func restrictionClauses(clause string, limited func(string) bool) []string {
	parts := []string{clause}
	firstEnd, start := 0, 0
	for _, token := range restrictionToken.FindAllStringSubmatchIndex(clause, -1) {
		if token[2] >= 0 {
			parts = append(parts, strings.TrimSpace(clause[start:token[0]]))
			start = token[1]
			if firstEnd == 0 {
				firstEnd = start
			}
		}
	}
	if start == 0 {
		return parts
	}
	parts = append(parts, strings.TrimSpace(clause[start:]))
	if firstEnd != start {
		parts = append(parts, strings.TrimSpace(clause[firstEnd:]))
	}
	if parts[1] == "" {
		return parts
	}
	for _, part := range parts[1:] {
		body := restrictionBody(part)
		if workRequest(part) || writeDirective.MatchString(part) || investigationDirective.MatchString(part) ||
			startDirective.MatchString(part) || writeHold.MatchString(body) || workspaceReadExclusion.MatchString(body) || limited(body) {
			return parts
		}
	}
	return parts[:1]
}

func ConstraintChange(text string) ConstraintMode {
	_, change := constraintBody(strings.TrimSpace(text))
	return change
}

type ParsedIntent struct {
	Action     Intent
	WorkHold   bool
	Constraint ConstraintMode
}

func Classify(text string) Intent {
	return ParseIntent(text).Action
}

func ParseIntent(text string) ParsedIntent {
	parsed := parseIntent(text, false)
	if parsed.WorkHold && strings.ContainsRune(text, '\'') {
		return parseIntent(text, true)
	}
	return parsed
}

func parseIntent(text string, asciiSingleQuotes bool) ParsedIntent {
	text = strings.TrimSpace(text)
	change := ConstraintChange(text)
	parsed := ParsedIntent{Action: Discuss, Constraint: change}
	if change == NotConstraint && strings.HasPrefix(text, "必须") {
		parsed.Constraint = AppendConstraint
	}
	if discussOnlyDirective.MatchString(text) {
		parsed.Action = DiscussOnly
	} else if change != NotConstraint {
		parsed.Action = AddConstraint
		return parsed
	}
	for _, statement := range intentStatement.FindAllString(directiveText(text, asciiSingleQuotes), -1) {
		statement, question := beforeQuestion(strings.TrimSpace(statement))
		for _, clause := range strings.FieldsFunc(statement, func(r rune) bool { return r == '，' || r == ',' || r == '\n' }) {
			clause = strings.TrimSpace(clause)
			if question {
				report := reportedSpeech.FindStringIndex(clause)
				if conditionalClause.MatchString(clause) || (report != nil && strings.TrimSpace(clause[report[1]:]) != "\ufffc") {
					break
				}
			}
			if discussOnlyDirective.MatchString(clause) {
				parsed.Action = DiscussOnly
			} else if holdDirective.MatchString(clause) {
				if parsed.Action != DiscussOnly {
					parsed.Action = HoldWork
				}
				parsed.WorkHold = true
				return parsed
			}
		}
		if question || parsed.Action == DiscussOnly {
			continue
		}
		if startDirective.MatchString(statement) {
			parsed.Action = BeginWork
		} else if parsed.Action == Discuss && workRequest(statement) {
			parsed.Action = RequestWork
		}
	}
	return parsed
}

func beforeQuestion(statement string) (string, bool) {
	if !strings.HasSuffix(statement, "？") && !strings.HasSuffix(statement, "?") {
		return statement, false
	}
	lineBreak := strings.LastIndexByte(statement, '\n')
	if comma := strings.LastIndexAny(statement, "，,"); comma > lineBreak {
		_, width := utf8.DecodeRuneInString(statement[comma:])
		tail := strings.TrimSpace(strings.TrimRight(statement[comma+width:], "？?"))
		if courtesyQuestion.MatchString(tail) || questionWord.MatchString(tail) {
			return statement[:comma], true
		}
	}
	return statement[:max(0, lineBreak)], true
}

func workRequest(statement string) bool {
	first := strings.TrimSpace(writeClauseSpan.FindString(statement))
	return workRequestAt(first, writeOrderAtHead(first) == openingWrite)
}

func workRequestAt(statement string, ordered bool) bool {
	statement = strings.ToLower(statement)
	for _, prefix := range []string{"请帮我", "帮我", "请执行", "请完成", "请调查", "请只读调查", "请实现", "请修复", "请修改", "请写", "请整理", "请分析", "please implement ", "please write ", "please investigate ", "please fix "} {
		if strings.HasPrefix(statement, prefix) {
			return true
		}
	}
	if match := directedWorkCompanion.FindStringSubmatch(statement); match != nil && (ordered || match[1] != "") {
		return true
	}
	match := writeDirective.FindStringSubmatch(statement)
	if match == nil {
		return false
	}
	complement := withoutExplanations(statement[len(match[0]):])
	if writeComplement.MatchString(complement) {
		return false
	}
	return match[2] != "" || ordered && completeBareWrite(complement, true)
}

type InvestigationScope int

const (
	NoDirectoryInvestigation InvestigationScope = iota
	UnscopedInvestigation
	DirectoryInvestigation
)

const (
	resourceQuantifier = `(?:(?:任何|任意)(?:的|一[个份])?|(?:所有|全部|其他)的?) *`
	englishWorkspace   = `(?:directory|workspace|repository|filesystem)`
	workspaceLocation  = `(?:目录|工作区|仓库|\b` + englishWorkspace + `\b)`
	workspaceSource    = `(?:` + workspaceLocation + `|本地文件|配置文件)`
	readFile           = `(?:本地 *)?(?:配置|源)?文件(?: *内容)?`
	readTarget         = `(?:` + resourceQuantifier + `)?(?:(?:本地|项目) *的? *)?(?:` + readFile +
		`|` + workspaceLocation + `(?: *(?:[里内中下] *(?:面 *)?)?的? *(?:` + resourceQuantifier + `)?(?:` + readFile + `|内容))?)`
	englishReadTarget = `(?:(?:any|all|the) )?(?:local )?(?:` + workspaceSource + `|files?(?: (?:in|under|from) (?:the )?` + englishWorkspace + `)?)`
	readDenial        = directoryDenialMarker + ` *`
	readAction        = `(?:读取|读|访问|查看|查阅|打开)`
)

var (
	investigationDirective = regexp.MustCompile(`(?i)^(?:(?:目标|计划)[：:] *)?(?:(?:请(?:帮我)?|帮我)?(?:只读)?调查|(?:请)?只读(?:检查|分析|核查)|please investigate\b|read[ -]only investigation\b)`)
	workspaceSubject       = regexp.MustCompile(`(?i)` + workspaceSource)
	chatSubject            = regexp.MustCompile(`(?i)本群|群聊|群消息|聊天记录|对话记录|\b(?:chat|messages)\b`)
	chatEvidenceOnly       = regexp.MustCompile(`(?i)(?:只|仅(?:限)?) *(?:引用|使用|参考|查看|读取|基于|依据|根据|看|用)? *(?:上述|(?:上面|已有|现有)的?)? *(?:本群|群聊|群消息|聊天(?:记录|历史|内容|消息)|对话(?:记录|历史|内容|消息))|\bonly (?:the )?(?:chat|messages)\b`)
	investigationStatement = regexp.MustCompile(`[^\r\n。.!！?？;；]+[?？]?`)
	workspaceReadExclusion = regexp.MustCompile(`(?i)^(?:(?:请(?:你)?|这次|本次|本轮|先|暂时|必须|务必) *)*` +
		`(?:` + readDenial + readAction + ` *` + readTarget + `|` + readTarget + ` *(?:(?:都|也|均|一律|先|暂时) *)*` + readDenial + readAction +
		`|(?:do not|don't) (?:read|access|open) ` + englishReadTarget + `)(?: *吧)? *$`)
	workspaceReadDenial = directoryDenial{
		actionAndTarget: regexp.MustCompile(`(?i)^` + readAction + ` *` + readTarget),
		target:          regexp.MustCompile(`(?i)` + readTarget),
		actionOnly:      regexp.MustCompile(`^` + readAction + ` *(?:吧 *)?[.!！]?$`),
	}
)

func workspaceReadLimited(clause, next string, allowFragment bool) bool {
	if chatEvidenceOnly.MatchString(clause) {
		return true
	}
	return (workspaceReadExclusion.MatchString(clause) || allowFragment && workspaceReadDenial.matches(clause)) &&
		!historicalDirectoryLimit(clause, next)
}

func WorkspaceReadProhibited(text string) bool {
statements:
	for _, statement := range investigationStatement.FindAllString(textOutsideQuotes(text, true), -1) {
		statement, _ = beforeQuestion(strings.TrimSpace(statement))
		clauses := strings.FieldsFunc(statement, func(r rune) bool { return strings.ContainsRune("，,（）()", r) })
		for i, clause := range clauses {
			clause, _ = constraintBody(strings.TrimSpace(clause))
			parts := restrictionClauses(clause, workspaceReadDenial.matches)
			for j, part := range parts {
				body := restrictionBody(part)
				if body == "" {
					continue
				}
				if conditionalClause.MatchString(body) {
					continue statements
				}
				if report := reportedSpeech.FindStringIndex(body); report != nil && !investigationDirective.MatchString(body) {
					if strings.TrimSpace(body[report[1]:]) != "\ufffc" {
						continue statements
					}
					continue
				}
				var next string
				if i+1 < len(clauses) {
					next = clauses[i+1]
				}
				if workspaceReadLimited(body, next, len(parts) == 1 || j > 0) {
					return true
				}
			}
		}
	}
	return false
}

func BlocksInvestigation(text string) bool {
	intent := Classify(text)
	return intent == HoldWork || intent == DiscussOnly || WorkspaceReadProhibited(text)
}

func InvestigationAccess(title string, sources ...string) InvestigationScope {
	head := strings.TrimSpace(textOutsideQuotes(title, true))
	if !investigationDirective.MatchString(head) {
		return NoDirectoryInvestigation
	}
	directory := workspaceSubject.MatchString(head)
	for _, source := range sources {
		if WorkspaceReadProhibited(source) {
			return NoDirectoryInvestigation
		}
		directory = directory || workspaceSubject.MatchString(textOutsideQuotes(source, true))
	}
	if directory {
		return DirectoryInvestigation
	}
	if chatSubject.MatchString(head) {
		return NoDirectoryInvestigation
	}
	return UnscopedInvestigation
}

func unquoted(text string) string {
	return textOutsideQuotes(text, false)
}

func textOutsideQuotes(text string, asciiSingleQuotes bool) string {
	var outside strings.Builder
	var closing []rune
	quotes := map[rune]rune{'“': '”', '‘': '’', '「': '」', '『': '』', '"': '"', '`': '`'}
	lineQuote := false
	lineStart := true
	for i, r := range text {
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
		n := len(closing)
		closes := n != 0 && closing[n-1] == r
		end, opens := quotes[r]
		if asciiSingleQuotes && r == '\'' {
			if closes {
				next, _ := utf8.DecodeRuneInString(text[i+1:])
				closes = !unicode.Is(unicode.Latin, next) && !unicode.IsDigit(next)
			} else if n == 0 {
				previous, _ := utf8.DecodeLastRuneInString(text[:i])
				end = r
				opens = !unicode.Is(unicode.Latin, previous) && !unicode.IsDigit(previous) && strings.ContainsRune(text[i+1:], r)
			}
		}
		if closes {
			closing = closing[:n-1]
		} else if opens {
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
