package coordination

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	workspaceWriteAction = `(?:更新工作区|改仓库|git worktree)`
	codeWriteAction      = `(?:修改|改|实现)代码`
	writeAction          = `(?:(?:修改|(?:把结果 *)?写入|替换)(?:工作区)?文件|` + codeWriteAction + `|` + workspaceWriteAction + `)`
	writeRequester       = `(?:请(?:帮我|你)?|帮我|麻烦(?:你)?) *`
	writeDenial          = `(?:不要|别|不用|无需|禁止|严禁|不得|不许|不能|不允许|不|勿|切勿) *`
	fileQuantifier       = `(?:(?:任何|任意)(?:的|一[个份])?|(?:所有|全部)的?) *`
	writeObjectSuffix    = `(?: *的? *(?:内容|结构|配置|编码))?`
	workspaceFile        = `(?:工作区 *)?文件` + writeObjectSuffix
	fileObject           = `(?:` + fileQuantifier + `)?` + workspaceFile
	fileEdit             = `(?:修改|改动|更改|改写|改|编辑|替换)`
	fileChange           = `(?:` + fileEdit + `|(?:把结果 *)?写入|写)`
)

var (
	writeDirective = regexp.MustCompile(`(?i)^((?:(?:目标|计划)[：:] *)?(?:` + writeRequester + `)?)(?:(?:现在|马上|先) *)?` + writeAction)
	writeHold      = regexp.MustCompile(`(?i)^(?:(?:先|暂时|这次|本次|本轮|必须) *|` + writeRequester + `)*(?:` +
		writeDenial + `(?:(?:在工作区 *)?` + fileChange + ` *` + fileObject +
		`|对 *` + fileObject + ` *(?:进行|作)? *` + fileEdit +
		`|` + codeWriteAction + writeObjectSuffix + `|写入(?:目录|工作区)?|` + workspaceWriteAction + `)` +
		`|` + fileQuantifier + workspaceFile + ` *(?:都|也|一律)? *` + writeDenial + fileChange +
		`|(?:(?:保持|仅限|全程) *)?只读(?:模式)?` +
		`|(?:只(?:能)?|仅(?:限|可|能)?) *(?:交|提交|出|给出|提供|输出|讨论) *(?:变更|修改|实施|修复)? *(?:方案|计划)` +
		`)(?: *吧)? *[.!！]?$`)
	writeComplement = regexp.MustCompile(`^(?:(?:\x{fffc}|[\w./-]*\.[\w-]+) *)?(?:` +
		`的是|的人|的原因|这件事|一事|是|[以之]?[前后]|时|了|过|已|曾|` +
		writeObjectSuffix + ` *(?:(?:又|再次|仍(?:然)?|还是|刚才|刚刚) *)*(?:` +
		`(?:失败|出错|报错|被拒绝|(?:没(?:有|能)?|未(?:能)?|不)(?:成功|生效))(?:$|[ .!！:：]|了|后|时|过|并|但|的原因)|` +
		`(?:遇到|出现|提示)了? *(?:权限(?:不足|问题)|错误|异常|冲突)))`)
	reportedSpeech = regexp.MustCompile(`(?:说(?:过|了)?|(?:^|[^名简别俗对])称|提到|写道)(?: *[：:]|$)`)
)

type writeIntent int

const (
	writeUnspecified writeIntent = iota
	writeRequested
	writeProhibited
)

func WorkspaceWriteRequested(sources []string, constraints ...string) bool {
	requested := false
	for _, source := range sources {
		switch workspaceWriteIntent(source) {
		case writeProhibited:
			return false
		case writeRequested:
			requested = true
		}
	}
	if !requested {
		return false
	}
	for _, constraint := range constraints {
		if WorkspaceWriteProhibited(constraint) {
			return false
		}
	}
	return true
}

func WorkspaceWriteProhibited(text string) bool {
	return workspaceWriteIntent(text) == writeProhibited
}

func workspaceWriteIntent(text string) writeIntent {
	intent := writeUnspecified
	for _, statement := range intentStatement.FindAllString(directiveText(text, true), -1) {
		statement = strings.TrimSpace(statement)
		question := strings.HasSuffix(statement, "？") || strings.HasSuffix(statement, "?")
		if question {
			lineBreak := strings.LastIndexByte(statement, '\n')
			if lineBreak < 0 {
				continue
			}
			statement = statement[:lineBreak]
		}
		clauses := strings.FieldsFunc(statement, func(r rune) bool { return r == '，' || r == ',' || r == '\n' })
		previousDirective := false
		for i, clause := range clauses {
			clause = strings.TrimSpace(clause)
			plain := withoutExplanations(clause)
			if plain == "" {
				continue
			}
			body, _ := constraintBody(plain)
			body = strings.TrimSpace(body)
			if report := reportedSpeech.FindStringIndex(body); report != nil {
				speech := strings.TrimSpace(body[report[1]:])
				if speech == "" && i+1 < len(clauses) {
					speech = withoutExplanations(clauses[i+1])
				}
				if speech != "\ufffc" {
					break
				}
				previousDirective = false
				continue
			}
			if writeHold.MatchString(body) {
				return writeProhibited
			}
			if question {
				continue
			}
			currentDirective := workRequest(clause)
			match := writeDirective.FindStringSubmatchIndex(clause)
			if match != nil {
				complement := withoutExplanations(clause[match[1]:])
				if (i == 0 || match[2] != match[3] || (previousDirective && !strings.HasPrefix(complement, "的"))) && !writeComplement.MatchString(complement) {
					intent = writeRequested
					currentDirective = true
				}
			}
			previousDirective = currentDirective
		}
	}
	return intent
}

const emptyExplanation = "()"

func directiveText(text string, asciiSingleQuotes bool) string {
	text = textOutsideQuotes(text, asciiSingleQuotes)
	var outside strings.Builder
	var closing []rune
	var start, written int
	for i, r := range text {
		switch r {
		case '(', '（':
			if len(closing) == 0 {
				start = i
			}
			if r == '(' {
				closing = append(closing, ')')
			} else {
				closing = append(closing, '）')
			}
		case ')', '）':
			if len(closing) == 0 {
				continue
			}
			last := len(closing) - 1
			if closing[last] != r {
				closing = closing[:0]
				continue
			}
			closing = closing[:last]
			if len(closing) == 0 {
				outside.WriteString(text[written:start])
				outside.WriteString(emptyExplanation)
				written = i + utf8.RuneLen(r)
			}
		}
	}
	if written == 0 {
		return text
	}
	outside.WriteString(text[written:])
	return outside.String()
}

func withoutExplanations(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, emptyExplanation, " "))
}
