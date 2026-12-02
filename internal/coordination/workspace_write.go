package coordination

import (
	"regexp"
	"strings"
)

const writeAction = `(?:(?:修改|(?:把结果 *)?写入|替换)(?:工作区)?文件|更新工作区|修改代码|改代码|改仓库|实现代码|git worktree)`
const writeRequester = `(?:请(?:帮我|你)?|帮我|麻烦(?:你)?) *`

var (
	writeDirective = regexp.MustCompile(`(?i)^((?:(?:目标|计划)[：:] *)?(?:` + writeRequester + `)?)(?:(?:现在|马上|先) *)?` + writeAction)
	writeHold      = regexp.MustCompile(`(?i)^(?:(?:先|暂时|本次|本轮|必须) *|` + writeRequester + `)*` +
		`(?:(?:不要|别|不用|无需|禁止|严禁|不得|不许|不能|不允许|不) *(?:` + writeAction + `|写入(?:目录|工作区)?$)|(?:保持|仅限)只读)`)
	writeComplement = regexp.MustCompile(`^(?:的是|的人|的原因|这件事|一事|是|[以之]?[前后]|时|了|过|已|曾)`)
	reportedSpeech  = regexp.MustCompile(`(?:说(?:过|了)?|称|提到|写道)[：:]?$`)
)

type writeIntent int

const (
	writeUnspecified writeIntent = iota
	writeRequested
	writeProhibited
)

func WorkspaceWriteRequested(text string, constraints ...string) bool {
	if workspaceWriteIntent(text) != writeRequested {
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
	for _, statement := range intentStatement.FindAllString(unquoted(text), -1) {
		statement = strings.TrimSpace(statement)
		if strings.HasSuffix(statement, "？") || strings.HasSuffix(statement, "?") {
			continue
		}
		clauses := strings.FieldsFunc(statement, func(r rune) bool { return r == '，' || r == ',' || r == '\n' })
		previousDirective := false
		for i, clause := range clauses {
			clause = strings.TrimSpace(clause)
			body, _ := constraintBody(clause)
			if writeHold.MatchString(body) {
				return writeProhibited
			}
			currentDirective := workRequest(clause)
			match := writeDirective.FindStringSubmatchIndex(clause)
			if match != nil {
				complement := strings.TrimSpace(clause[match[1]:])
				if (i == 0 || match[2] != match[3] || (previousDirective && !strings.HasPrefix(complement, "的"))) && !writeComplement.MatchString(complement) {
					intent = writeRequested
					currentDirective = true
				}
			}
			previousDirective = currentDirective && !reportedSpeech.MatchString(clause)
		}
	}
	return intent
}
