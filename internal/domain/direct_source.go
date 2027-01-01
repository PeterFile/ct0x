package domain

import (
	"regexp"
	"strings"
	"unicode"
)

var botSourceNote = regexp.MustCompile(`(?:摘|摘录|节选|转引|转载|复制|拷贝|转[帖贴])自|摘录于|转发|原文|写着|写道|(?:^|[（(【，,。:：]|[文句段条]|以上|上述|内容|原话|指令|消息|请求|句话)(?:来|引|出|转|选|源)自|(?:来源|出处|说|表示|留言|提到|摘录|节选|网页内容|要求)[:：]|` +
	`(?:网页|页面|消息|邮件|文档|文章|评论|网站|报道|同事|老板|客户|领导|别人|他|她)(?:里|上|中)?(?:说|称|所述|写的|摘录|节选|的指令)|[（(【](?:来自|来源|出处|[^）)】]{0,48}(?:摘录|节选|所述|指令|说|要求)[）)】])`)

var botSourceNoteEN = regexp.MustCompile(`(?i)\bsource\s*[:：]|\b(?:(?:copied|excerpt(?:ed)?|quoted|forwarded)\s+from|` +
	`(?:webpage|site|website|page|document|email|message|article|report)\s+(?:says|reads|said|states))\b|[（(]\s*(?:from|says)\s`)

func ReportedBotRequest(text string) bool {
	text = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text)
	words := strings.Fields(text)
	return botSourceNote.MatchString(strings.Join(words, "")) || botSourceNoteEN.MatchString(strings.Join(words, " "))
}
