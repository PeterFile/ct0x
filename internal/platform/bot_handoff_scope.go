package platform

import (
	"regexp"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

type handoffScope uint8

const (
	ordinaryHandoff handoffScope = iota
	plannedHandoff
	refusedHandoff
)

var handoffPlanRequired = domain.Problem{Code: domain.Invalid, Message: "多人分工或共享文件需要整份确认，未发送。单人交接请只写一位收件人的文字任务。"}

const handoffShared = `(?:共享|共用|交接) *(?:的 *)?(?:工作区|工作目录|目录|文件夹?|空间)|/workspace\b|\b(?:shared|handoff) (?:workspace|folder|directory|files?)\b`
const handoffOrdinal = `(?:第 *[一二三四五六七八九十\p{Nd}]+|(?:下|最后) *[一1１]?) *步`
const handoffAssign = `[指委分改]派`
const handoffAssignTo = `(?:` + handoffAssign + `|派|分配) *给 *`
const handoffActorWord = `(?:请|让|由|安排|通知)`
const handoffRoles = `按(?:照)?(?:公开|各自)?职责(?:分工|分配|安排|派工)|\b(?:assign|divide|split)\b[^.;]{0,60}\bby role\b`

var (
	handoffPlanStart = regexp.MustCompile(`(?i)^(?:请|帮我|请你|please\s+)?(?:` + handoffRoles + `|(?:在|往|向|用|写入|in\s+)(?:` + handoffShared + `))`)
	handoffPlanWork  = regexp.MustCompile(`(?i)` + handoffShared + `|` + handoffRoles + `|第[一二三四五六七八九十0-9]+位|接力(?:交付|分工|处理|完成)`)
	handoffTransfer  = regexp.MustCompile(`(?i)交\s*给|交由|转交|转给|发给|发(?:送|消息)给|委托|` + handoffAssignTo + `|给[^，,。；;]{1,120}发(?:送|条)?消息` +
		`|\b(?:ask|tell|invite|instruct)\s+@?[\p{L}\p{N} ._-]{1,120}\s+(?:to|for)\b` +
		`|\b(?:and|then|afterwards?)\s+(?:have|let)\s+|\b(?:send|forward|pass|assign|hand|delegate|give)\b[^,;.]{0,80}\bto\b`)
	handoffBack = regexp.MustCompile(`(?:发给|交给|转给|发送给|` + handoffAssignTo + `)我(?:[。！!，,；;]|$)|(?i:\bto me(?:[.,!?;]|$))` +
		`|(?:` + repeatedWork.String() + `) *` + handoffAssignTo + `我 *的`)
	handoffStep       = regexp.MustCompile(`(?i)` + handoffOrdinal + `|[，,。；;、→]|->|\.\s+|然后|接着|随后|最后|再|后|并且?|同时|\b(?:then|next|afterwards?|finally)\b`)
	handoffArrow      = regexp.MustCompile(`(?:→|->)\s*\p{L}`)
	handoffLabel      = regexp.MustCompile(`^([\p{L}][\p{L}\p{N} _.·-]{0,119})(?:[:：]|负责(?:[^的]|$)|由[\p{L}\p{N} _.·-]{1,120}来[^的])`)
	handoffModifier   = regexp.MustCompile(`((?:^|[，,。；;、]) *(?:请 *)?(?:` + repeatedWork.String() + `) *)` + handoffOrdinal + `( *由[\p{L}\p{N} _.·-]{1,120}负责的)`)
	handoffActor      = regexp.MustCompile(`^(?:` + handoffActorWord + `|` + handoffAssign + ` *[^ 给的])`)
	handoffToMention  = regexp.MustCompile(`(?:^|` + handoffActorWord + `) *$`)
	handoffCourtesy   = regexp.MustCompile(`^请 *(?:你|您|` + repeatedWork.String() + `)`)
	handoffRoleTitle  = regexp.MustCompile(`(?i)^(?:员|师|专员|同事|助手|负责人|人员|bot)`)
	handoffTeamMember = regexp.MustCompile(`^(?:另?一|每)[个位名]负责`)
	handoffPossessive = regexp.MustCompile(`^(?:[\p{L}\p{N}_.·-]{1,120} *的|[\p{Latin} ._-]{1,120}(?: +的|['’]s\b))`)
)

func classifyHandoff(text, body string) handoffScope {
	standalone := body == ""
	if standalone {
		if !handoffPlanStart.MatchString(text) {
			return ordinaryHandoff
		}
		body = text
	}
	body = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case r == '＠':
			return '@'
		case unicode.IsSpace(r):
			return ' '
		}
		return r
	}, body)
	if withheldHandoff.MatchString(body) {
		return refusedHandoff
	}
	if standalone || handoffPlanWork.MatchString(body) || handoffTransfer.MatchString(handoffBack.ReplaceAllString(body, "")) {
		if strings.ContainsAny(body, "“”「」\"") {
			return refusedHandoff
		}
		return plannedHandoff
	}
	if handoffArrow.MatchString(body) {
		return refusedHandoff
	}
	clauses := handoffModifier.ReplaceAllString(body, "$1$2")
	for i, part := range handoffStep.Split(clauses, -1) {
		part = strings.TrimSpace(part)
		for before, after, ok := strings.Cut(part, "@"); ok; before, after, ok = strings.Cut(after, "@") {
			if (handoffToMention.MatchString(before) || handoffLabel.MatchString(after)) && !handoffPossessive.MatchString(after) {
				return plannedHandoff
			}
		}
		if i == 0 {
			continue
		}
		if strings.HasPrefix(part, "：") || strings.HasPrefix(part, ":") {
			return refusedHandoff
		}
		if handoffActor.MatchString(part) {
			courtesy := handoffCourtesy.FindString(part)
			if courtesy == "" || handoffRoleTitle.MatchString(part[len(courtesy):]) {
				return plannedHandoff
			}
		}
		if label := handoffLabel.FindStringSubmatch(part); label != nil {
			if handoffTeamMember.MatchString(part) && directTeamRequest.MatchString(body) {
				continue
			}
			switch strings.TrimSpace(label[1]) {
			case "时间", "日期", "备注", "提示", "说明", "注意":
			default:
				return refusedHandoff
			}
		}
	}
	return ordinaryHandoff
}
