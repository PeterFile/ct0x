package coordination

import (
	"regexp"
	"strings"
)

const writeAction = `(?:(?:修改|(?:把结果 *)?写入|替换)(?:工作区)?文件|更新工作区|修改代码|改代码|改仓库|实现代码|git worktree)`
const writeRequester = `(?:请(?:帮我|你)?|帮我|麻烦(?:你)?) *`

var (
	writeDirective  = regexp.MustCompile(`(?i)^((?:(?:目标|计划)[：:] *)?(?:` + writeRequester + `)?)(?:(?:现在|马上|先) *)?` + writeAction)
	writeHold       = regexp.MustCompile(`(?i)^(?:(?:约束|验收)[：:] *)?(?:(?:先|暂时|本次|本轮|必须) *|` + writeRequester + `)*(?:不要|别|不用|无需|禁止|不得|不许|不能|不允许|不) *` + writeAction)
	writeComplement = regexp.MustCompile(`^(?:的是|的人|的原因|这件事|一事|是|[以之]?[前后]|时|了|过|已|曾)`)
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
		if workspaceWriteIntent(constraint) == writeProhibited {
			return false
		}
	}
	return true
}

func workspaceWriteIntent(text string) writeIntent {
	intent := writeUnspecified
	for _, statement := range intentStatement.FindAllString(unquoted(text), -1) {
		statement = strings.TrimSpace(statement)
		if strings.HasSuffix(statement, "？") || strings.HasSuffix(statement, "?") {
			continue
		}
		clauses := strings.FieldsFunc(statement, func(r rune) bool { return r == '，' || r == ',' || r == '\n' })
		for i, clause := range clauses {
			clause = strings.TrimSpace(clause)
			if writeHold.MatchString(clause) {
				return writeProhibited
			}
			match := writeDirective.FindStringSubmatchIndex(clause)
			if match != nil && (i == 0 || match[2] != match[3]) && !writeComplement.MatchString(strings.TrimSpace(clause[match[1]:])) {
				intent = writeRequested
			}
		}
	}
	return intent
}
