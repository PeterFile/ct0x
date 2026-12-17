package platform

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var coordinationClause = regexp.MustCompile(`^(?:(?:用户|提问者)(?:刚才|这次)?(?:想让|要求|让|请)(?:我们|大家|各位)(?:一起|分别|各自|来|先)*(?:讨论|商量|分析|交流|完成|回答)|` +
	`(?:我(?:们)?)?(?:已经?|正在|还在)(?:邀请|等待|征求|联系|通知|询问|转交|转发|(?:把|将)?.{0,48}(?:发给|转给|交给))|` +
	`(?:接下来|稍后)?我(?:们)?(?:先|将|准备)(?:梳理|查阅|阅读|查看|检查)(?:一版|一下|代码|项目文件|文件|资料|仓库)$|` +
	`(?:等|待).{1,20}(?:补充|发言|回应|答复|回复|反馈|回信)(?:之?后|完|再)|(?:下面|以下|接下来)是我(?:们)?的(?:意见|判断|看法|观点)$)`)

func discussionBody(text string) string {
	if before, body, tagged := strings.Cut(text, "<opinion>"); tagged && !strings.ContainsAny(before, "`>") {
		opinion, _, complete := strings.Cut(body, "</opinion>")
		if !complete {
			return ""
		}
		return strings.TrimSpace(opinion)
	}
	if strings.ContainsAny(text, "`>“”\"") {
		return text
	}
	var out strings.Builder
	for len(text) > 0 {
		end := strings.IndexAny(text, "。；！？!?;\n")
		if end < 0 {
			end = len(text)
		}
		sentence := text[:end]
		for {
			i := strings.IndexAny(sentence, "，,：:")
			clause := sentence
			if i >= 0 {
				clause = sentence[:i]
			}
			if !coordinationClause.MatchString(strings.TrimSpace(clause)) {
				break
			}
			if i < 0 {
				sentence = ""
				break
			}
			_, width := utf8.DecodeRuneInString(sentence[i:])
			sentence = strings.TrimSpace(sentence[i+width:])
		}
		n := 0
		if end < len(text) {
			_, n = utf8.DecodeRuneInString(text[end:])
		}
		if sentence != "" || end == 0 {
			out.WriteString(sentence)
			out.WriteString(text[end : end+n])
		}
		text = text[end+n:]
	}
	return strings.TrimSpace(out.String())
}
