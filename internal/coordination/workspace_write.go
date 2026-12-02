package coordination

import (
	"regexp"
	"strings"
)

const writeAction = `(?:(?:修改|(?:把结果 *)?写入|替换)(?:工作区)?文件|更新工作区|修改代码|改代码|改仓库|实现代码|git worktree)`

var (
	writeDirective = regexp.MustCompile(`(?i)^(?:(?:目标|计划)[：:] *)?(?:(?:请(?:帮我|你)?|帮我|麻烦(?:你)?) *)?(?:(?:现在|马上|先) *)?` + writeAction)
	writeHold      = regexp.MustCompile(`(?i)^(?:(?:约束|验收)[：:] *)?(?:(?:请|先|暂时|本次|本轮) *)*(?:不要|别|不用|无需|禁止|不得|不许|不能|不允许) *` + writeAction)
)

func WorkspaceWriteRequested(text string) bool {
	writes := false
	for _, statement := range intentStatement.FindAllString(unquoted(text), -1) {
		statement = strings.TrimSpace(statement)
		if strings.HasSuffix(statement, "？") || strings.HasSuffix(statement, "?") {
			continue
		}
		for _, clause := range strings.FieldsFunc(statement, func(r rune) bool { return r == '，' || r == ',' || r == '\n' }) {
			clause = strings.TrimSpace(clause)
			if writeHold.MatchString(clause) {
				return false
			}
			writes = writes || writeDirective.MatchString(clause)
		}
	}
	return writes
}
