package platform

import (
	"regexp"
	"strings"
)

var discussionApostropheWord = regexp.MustCompile(`[\p{Latin}0-9_]+(?:['’][\p{Latin}0-9_]+)+`)
var discussionLiteral = regexp.MustCompile("(?s:```.*?(?:```|\\z))|[sS]'|" + directoryQuotes.String())
var discussionQuote = regexp.MustCompile(`(?m)^[ \t]*>.*`)

const coordinationFollowup = `(?:我们?)?再(?:说|讨论|回复|总结|汇总|(?:整理|合并|给出)(?:结论|意见))`

const waitingClause = `(?:我们?)?(?:正在|还在|先|再)?(?:等待?|待)[^，,：:\x00]{1,20}(?:补充|发言|回应|答复|回复|反馈|回信)` +
	`(?:(?:之?后|完)?(?:[，,]\s*)?` + coordinationFollowup + `)?`

const genericSolicitation = `(?:请|麻烦)?(?:你们?|您|大家|各位)?(?:帮忙|帮我|再|也)*` +
	`(?:(?:看看|看一下|确认一下|检查一下)?(?:还?有没有|是否还?有|有无)(?:什么|哪些)?(?:遗漏|疏漏|漏项|补充|漏掉的|要补充的)|` +
	`(?:(?:如|如果|若)?有(?:遗漏|疏漏|漏项)请)?(?:看看|补充(?:一下)?|确认一下|说说看))(?:吗|呢|吧)?(?:[，,]\s*` + coordinationFollowup + `)?`

var discussionPreamble = regexp.MustCompile(`^(?:\s*(?:` + waitingClause + `|` +
	`(?:用户|提问者)(?:刚才|这次)?(?:想让|要求|让|请)(?:我们|大家|各位)(?:一起|分别|各自|来|先)*(?:讨论|商量|分析|交流|完成|回答)[^，,：:\x00]*|` +
	`(?:我们?)?(?:已经?|正在|还在)(?:邀请|等待|征求|联系|通知|询问|转交|转发|(?:把|将)?[^，,：:\x00]{0,48}(?:发给|转给|交给))[^，,：:\x00]*|` +
	`(?:接下来|稍后)?我们?(?:先|将|准备)(?:梳理|查阅|阅读|查看|检查)(?:一版|一下|代码|项目文件|文件|资料|仓库)|` +
	`(?:下面|以下|接下来)是我们?的(?:意见|判断|看法|观点)|` +
	genericSolicitation + `)\s*(?:[，,：:]\s*|$))+`)

var trailingWait = regexp.MustCompile(`(?:[，,]\s*` + waitingClause + `\s*)+$`)

func discussionBody(text string) string {
	const openTag, closeTag = "<opinion>", "</opinion>"
	mask := func(s string) string { return strings.Repeat("\x00", len(s)) }
	masked := text
	if strings.ContainsAny(text, "'’") {
		masked = discussionApostropheWord.ReplaceAllStringFunc(text, func(word string) string {
			word = strings.ReplaceAll(word, "'", "_")
			return strings.ReplaceAll(word, "’", strings.Repeat("_", len("’")))
		})
	}
	masked = discussionLiteral.ReplaceAllStringFunc(masked, func(literal string) string {
		if literal == "s'" || literal == "S'" {
			return literal
		}
		return mask(literal)
	})
	masked = discussionQuote.ReplaceAllStringFunc(masked, func(line string) string {
		depth := 0
		for i := range line {
			switch {
			case strings.HasPrefix(line[i:], openTag):
				depth++
			case strings.HasPrefix(line[i:], closeTag):
				if depth == 0 {
					return mask(line[:i]) + closeTag + mask(line[i+len(closeTag):])
				}
				depth--
			}
		}
		return mask(line)
	})
	if i := strings.Index(masked, openTag); i >= 0 {
		text, masked = text[i:], masked[i:]
		body, _, complete := strings.Cut(masked, closeTag)
		start := strings.LastIndex(body, openTag) + len(openTag)
		if complete {
			return strings.TrimSpace(text[start:len(body)])
		}
		text, masked = text[start:], masked[start:]
	}
	const stops = "。；！？!?;\n"
	var out strings.Builder
	for len(text) > 0 {
		end := strings.IndexAny(masked, stops)
		if end < 0 {
			end = len(text)
		}
		start := len(discussionPreamble.FindString(masked[:end]))
		stop := end - len(trailingWait.FindString(masked[start:end]))
		next := len(text) - len(strings.TrimLeft(masked[end:], stops))
		if start < stop || end == 0 {
			out.WriteString(text[start:stop])
			out.WriteString(text[end:next])
		}
		text, masked = text[next:], masked[next:]
	}
	return strings.TrimSpace(out.String())
}
