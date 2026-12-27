package publication

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func Message(scope domain.Scope, in domain.MessageInput) Instruction {
	return requestedPublication(chatPublicationText(scope, in))
}

func Task(in domain.TaskInput) Instruction {
	return requestedPublication(in.Title, in.Description, in.Requirement)
}

func Input(in domain.WorkInput) Instruction {
	return requestedPublication(in.Content, in.Constraint)
}

func (p Instruction) Requested() bool {
	return p.Action != "" || p.Revoke || p.Reason != ""
}

type Instruction struct {
	Action              domain.PublicationAction
	Work                bool
	Revoke              bool
	AmbiguousRepository bool
	Repository          string
	RepositoryAlias     string
	RepositoryCount     int
	All                 bool
	Reason              string
}

const publicationNegation = `(?:不要|别|勿|不许|不再|暂不|不准|取消|撤回|撤销|停止|暂停|禁止|无需|不用|不必|先不|不允许|不需要|我会自己|我自己|\b(?:do\s+not|don't|never|stop|cancel|hold\s+off)\b)`
const publicationRequestPrefix = `(?:(?:请|麻烦|帮我|给我|现在|直接|立即|仅|只|先|再|然后|完成后|完成之后|做好后|做好之后|最后|分别|都|并且?|并|顺便|提交并|一下|please\b|then\b|and\b|now\b)\s*)*`
const publicationChanges = `(?:(?:本次|这次|当前|这些|刚才|此任务|这个任务)(?:的)?)?(?:改动|修改|变更|代码|提交|成果|分支)`
const publicationAddText = `(?:新增|增加|添加|补充|追加|插入)`
const publicationTextCount = `(?:这|下|[几一二两三四五六七八九十0-9]+)\s*`
const publicationLiteralText = `(?:原话|` + publicationTextCount + `[句行段](?:话|文字|文本|内容|正文)?|(?:` + publicationAddText + `.*|更新|修改|调整|这些?|此)\s*(?:文字|文本|内容|正文))`
const publicationTaskPrefix = `^(?:(?:请|帮我|麻烦|先|继续|现在|please\b)\s*)*`
const publicationCommentVerb = `(?:(?:` + publicationTaskPrefix + `|[^\p{Han}]|然后|并且?)` + publicationAddText + `|` + publicationAddText + `\s*(?:此|` + publicationTextCount + `))`
const publicationCommentText = publicationCommentVerb + `.*(?:评审|审阅|评论|意见|注释|批注|备注|笔记)(?:正文)?`
const publicationEnglishComment = `(?:` + publicationTaskPrefix + `|\b(?:and|then)\s+)add\s+.*\b(?:comments?|notes?|annotations?|reviews?)(?:\s+(?:text|body))?(?:\s+(?:to|in|into|on)\b.*)?`
const publicationPullRequest = `(?:pr|pull\s+request)`
const publicationPushText = `(?:(?:提交(?:` + publicationChanges + `)?并)?(?:把|将)?(?:` + publicationChanges + `)?(?:推送(?:一下)?|(?:推|发)到远端|(?:推|发)到远程)(?:` + publicationChanges + `)?(?:到|至)?\s*(?:远端|远程|origin|github)?(?:仓库)?|push(?:\s+(?:(?:the|these|my|our|this)\s+)?(?:changes|commits?|branch))?(?:\s+to\s+origin)?)`
const publicationCreateText = `(?:(?:针对` + publicationChanges + `)?(?:建|创建|开|发起|提|提交|新建)(?:一个|个)?\s*` + publicationPullRequest + `|(?:open|create|submit|raise|send)\s+(?:a\s+)?` + publicationPullRequest + `(?:\s+for\s+(?:this\s+task|these\s+changes))?)`

var (
	leadingMentions              = regexp.MustCompile(`^(?:@[\p{L}\p{N}_.-]+(?:[ \t]+|$))+`)
	publicationWords             = regexp.MustCompile(`(?i)推送|推到|(?:只|仅)推\s+|发到远[端程]|强推|\bpush\b|\bpr\b|pull\s+request`)
	publicationConditions        = regexp.MustCompile(`(?i)如果|若|假如|仅当|只有|仅在|等(?:待|我|你|到|测试|评审)|确认|同意|许可|批准|审核|审查|通过[之以]?后|通过再|测试通过|检查通过|全绿|暂缓|稍后|稍等|以后再|\b(?:if|unless|until|after|before|once|when|wait|pending|later|approval|approved|permission|consent)\b`)
	publicationUnsafe            = regexp.MustCompile(`(?i)[?？：:>“”‘’『』"\[\]]|强推|强制|默认分支|示例|样例|样本|举例|引用|转述|写着|写上|写为|提及|输出以下|下面|原文|翻译|校对|照抄|复述|写道|转发|建议|也许|可能|本地(?:处理|保存|验证)?(?:即可|就好|就行)|(?:留在|限于|仅在|只在|只保留在|只做|只要|仅限)本地|提到|建议|说过|告诉|解释|讨论|如何|怎么|能否|是否|不能|推送通知|脚本|文案|提示词|关键词|命令|教程|例子|\b(?:force|explain|discuss|examples?|samples?|scripts?|buttons?|tutorial|notifications?|without|how|could|would|can|should|translate|proofread|quote|quoted|copy|say|says|said|locally|local only|nothing remotely|maybe|perhaps|possibly)\b`)
	publicationRefusal           = regexp.MustCompile(`(?i)` + publicationNegation + `|不得|不上传|不发布|不可|仅本地|只在本地|\b(?:no|not)\b`)
	publicationRevokeStart       = regexp.MustCompile(`(?i)^(?:(?:请|先|现在|暂时|千万|务必|也|帮我|还是|但|please\b|and\b|but\b)\s*)*` + publicationNegation)
	publicationRevokeWords       = regexp.MustCompile(`(?i)推\s+[a-z0-9_.-]+|推\s*「|发布`)
	publicationRevokeSuffix      = regexp.MustCompile(`」的(?:自动)?(?:发布|推送)$`)
	publicationChangeOfMind      = regexp.MustCompile(`(?i)^(?:我(?:改|改变)主意了|i changed my mind|on second thought)$`)
	publicationNoMerge           = regexp.MustCompile(`(?i)^(?:但|但是|请|也|and\s+|but\s+)?(?:不要|别|不必|不|不用|禁止|do\s+not\s+|don't\s+)(?:自动)?(?:合并|合入|merge)(?:\s*(?:the\s+)?pr)?$`)
	publicationNoPR              = regexp.MustCompile(`(?i)^(?:但|但是|请|也|and\s+|but\s+)?(?:不要|别|不必|不|不用|禁止|do\s+not\s+|don't\s+)` + publicationCreateText + `$`)
	publicationTaskStart         = regexp.MustCompile(`(?i)` + publicationTaskPrefix + `(?:修复|修改|修正|修一下|更新|实现|调整|处理|补充|增加|新增|添加|优化|完善|改进|改正|改用|完成|解决|重构|清理|删除|移除|write\s+(?:a\s+)?tests?\b|fix\b|repair\b|implement\b|update\b|add\b|change\b|improve\b|refactor\b|remove\b)`)
	publicationReplacement       = regexp.MustCompile(`(?i)(?:为|改成|换成|改作|叫作?|名为|写成|变成|(?:文字|文本|内容|正文|标题|名称|按钮|标签)(?:是|成)|` + publicationLiteralText + `|` + publicationCommentText + `|` + publicationEnglishComment + `|\b(?:to|to read|with|as|saying|named|called))\s*$|如下|下列|以下|\b(?:following|below)\b|\b(?:a|this|these|the|one|next)\s+(?:lines?|sentences?|paragraphs?|text)(?:\s+(?:to|in|into)\b.*)?$`)
	publicationWorkEnd           = regexp.MustCompile(`(?i)(?:之?后|然后|并且?|完再|完|(?:\s+and|\s+then)\s+)(?:再)?`)
	publicationPrefix            = regexp.MustCompile(`(?i)^` + publicationRequestPrefix)
	publicationPushOnly          = regexp.MustCompile(`(?i)^` + publicationPushText + `(?:吧|一下| now)?$`)
	publicationPR                = regexp.MustCompile(`(?i)^(?:` + publicationPushText + `\s*(?:然后|再|并且?|和|and)\s*` + publicationRequestPrefix + `)?` + publicationCreateText + `(?:吧| now)?$`)
	publicationNamed             = regexp.MustCompile(`^(?:把|将|给|为)?\s*(?:「([^「」\n]{1,256})」(?:\s*仓库?)?|([\p{Han}a-zA-Z0-9_./-]{1,256}?)(?:(\s*仓库?)|\s*的(?:修改|改动|变更|代码)))\s*(?:的(?:修改|改动|变更|代码))?(?:都)?\s*(.*)$`)
	publicationRepositoryWord    = regexp.MustCompile(`(?i)仓|「|」|只|仅|\b(?:only|just|repos?|repositories|repository)\b`)
	publicationOnlyRepository    = regexp.MustCompile(`(?i)^(?:(?:only|just)\s+(?:the\s+)?([a-z0-9][a-z0-9_.-]*)(?:\s+(?:changes?|repo(?:sitory)?))?|(?:the\s+)?([a-z0-9][a-z0-9_.-]*)\s+(?:only|just))$`)
	publicationShortPush         = regexp.MustCompile(`^推(?:送)?\s+([a-zA-Z0-9][a-zA-Z0-9_.-]*)$`)
	publicationShortCreate       = regexp.MustCompile(`(?i)^(?:给|为)\s+([a-z0-9][a-z0-9_.-]*)\s+(` + publicationCreateText + `)$`)
	publicationEnglishRepository = regexp.MustCompile(`(?i)^(?:the\s+)?(?:repo(?:sitory)?\s+([a-z0-9._-]+)|([a-z0-9._-]+)\s+repo(?:sitory)?)$`)
	publicationQuotedList        = regexp.MustCompile(`「[^「」\n]{1,256}」(?:\s*(?:和|及|、|或)\s*「[^「」\n]{1,256}」)+`)
	publicationMany              = regexp.MustCompile(`^(?:给|为|把|在)?(?:两个?|这两个|全部|所有|每个|各个|所选|选中的)(?:仓库)(?:都|分别)?`)
)

func chatPublicationText(scope domain.Scope, in domain.MessageInput) string {
	body := in.Content
	for i := len(in.AttachmentIDs) - 1; i >= 0; i-- {
		last := strings.LastIndex(body, "\n\n")
		if last < 0 {
			return ""
		}
		file := body[last+2:]
		if !strings.HasPrefix(file, "[") || !strings.HasSuffix(file, "]("+domain.AttachmentURL(scope, in.AttachmentIDs[i])+")") || strings.ContainsAny(file, "\n\r") {
			return ""
		}
		body = body[:last]
	}
	return body
}

func requestedPublication(fields ...string) Instruction {
	text := strings.TrimSpace(strings.Join(fields, "\n"))
	var out Instruction
	if !publicationWords.MatchString(text) && !publicationRevokeWords.MatchString(text) {
		return out
	}
	text = strings.ReplaceAll(text, ". ", "。")
	clauses := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。；;!！\n", r) })
	for i, raw := range clauses {
		clause := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if mention := leadingMentions.FindString(clause); mention != "" {
			if publicationRefusal.MatchString(mention) || publicationWords.MatchString(mention) {
				return Instruction{}
			}
			clause = strings.TrimSpace(clause[len(mention):])
		}
		clauses[i] = clause
	}
	out = publicationCommand(text, clauses)
	if out.Action != "" {
		if utf8.RuneCountInString(out.Repository) > 100 {
			return Instruction{}
		}
		return out
	}
	var work bool
	for i, clause := range clauses {
		if clause == "" || publicationChangeOfMind.MatchString(clause) || publicationNoMerge.MatchString(clause) {
			continue
		}
		if strings.Contains(clause, "`") || publicationUnsafe.MatchString(clause) || publicationConditions.MatchString(clause) {
			break
		}
		if publicationTaskStart.MatchString(clause) {
			parts := publicationWorkEnd.Split(clause, 2)
			if strings.ContainsAny(parts[0], "「」") || publicationReplacement.MatchString(parts[0]) ||
				len(parts) > 1 && publicationReplacement.MatchString(clause) {
				break
			}
			work = true
			if len(parts) == 1 {
				continue
			}
			clause = strings.TrimSpace(parts[1])
		}
		if !publicationRevokeStart.MatchString(clause) {
			if !strings.ContainsAny(clause, "「」") && publicationWords.MatchString(clause) {
				continue
			}
			break
		}
		withdrawal := publicationWithdrawal(clause)
		if !withdrawal.Revoke && i+1 < len(clauses) {
			next := publicationPrefix.ReplaceAllString(clauses[i+1], "")
			if publicationPushOnly.MatchString(next) || publicationPR.MatchString(next) {
				withdrawal = publicationWithdrawal(clause + " " + next)
				i++
			}
		}
		if !withdrawal.Revoke {
			break
		}
		for _, remaining := range clauses[i+1:] {
			if remaining == "" || publicationNoMerge.MatchString(remaining) {
				continue
			}
			if publicationRevokeStart.MatchString(remaining) && publicationWithdrawal(remaining).Revoke {
				if withdrawal.Repository != "" {
					withdrawal.AmbiguousRepository = true
				}
			} else {
				work = true
			}
		}
		withdrawal.Work = work
		return withdrawal
	}
	return out
}

func publicationWithdrawal(clause string) Instruction {
	clause = strings.TrimSpace(strings.TrimSuffix(clause, "了"))
	if publicationNoMerge.MatchString(clause) {
		return Instruction{}
	}
	body := strings.TrimSpace(publicationRevokeStart.ReplaceAllString(clause, ""))
	body = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(body, "的请求"), "的授权"))
	body = strings.TrimPrefix(body, "对")
	body = publicationRevokeSuffix.ReplaceAllString(body, "」推送")
	if tail, ok := strings.CutPrefix(body, "推"); ok && strings.HasPrefix(strings.TrimSpace(tail), "「") {
		body = "推送" + strings.TrimSpace(tail)
	}
	if publicationShortPush.MatchString(body) || strings.HasPrefix(body, "推 ") {
		body = "只" + body
	}
	list := publicationQuotedList.MatchString(body)
	if list {
		body = publicationQuotedList.ReplaceAllString(body, "「仓名」")
	}
	target := publicationCommand(body, []string{body})
	if target.Action != "" && target.Repository != "" && !target.Work {
		if list {
			return Instruction{Revoke: true, AmbiguousRepository: true}
		}
		return Instruction{Revoke: true, Repository: target.Repository, RepositoryAlias: target.RepositoryAlias}
	}
	if strings.ContainsAny(clause, "「」") || !publicationWords.MatchString(body) && !publicationRevokeWords.MatchString(body) {
		return Instruction{}
	}
	return Instruction{Revoke: true}
}

func (p *Instruction) nameRepository(name, alias string) bool {
	if name == "" || p.Repository != "" && (!strings.EqualFold(p.Repository, name) || !strings.EqualFold(p.RepositoryAlias, alias)) {
		return false
	}
	p.Repository, p.RepositoryAlias = name, alias
	return true
}

func (p *Instruction) namedRepository(match []string) bool {
	name := match[1] + match[2]
	alias := ""
	if match[3] == "仓" || match[3] == "仓库" {
		alias = name + match[3]
	}
	return p.nameRepository(name, alias)
}

func (p *Instruction) workScope(clause string) bool {
	if publicationReplacement.MatchString(clause) {
		return false
	}
	p.Work = true
	body := strings.TrimSpace(publicationTaskStart.ReplaceAllString(clause, ""))
	if many := publicationMany.FindString(body); many != "" {
		if strings.Contains(many, "两") {
			p.RepositoryCount = 2
		}
		body = body[len(many):]
	}
	if !publicationRepositoryWord.MatchString(body) {
		return true
	}
	if match := publicationOnlyRepository.FindStringSubmatch(body); match != nil {
		return p.nameRepository(match[1]+match[2], "")
	}
	if match := publicationEnglishRepository.FindStringSubmatch(body); match != nil {
		return p.nameRepository(match[1]+match[2], "")
	}
	match := publicationNamed.FindStringSubmatch(body)
	return match != nil && !publicationRepositoryWord.MatchString(match[4]) && p.namedRepository(match)
}

func publicationCommand(text string, clauses []string) Instruction {
	var out Instruction
	if strings.ContainsAny(text, "`") || publicationUnsafe.MatchString(text) {
		return out
	}
	if publicationConditions.MatchString(text) {
		for _, clause := range clauses {
			if publicationTaskStart.MatchString(clause) && (publicationReplacement.MatchString(clause) ||
				publicationReplacement.MatchString(publicationWorkEnd.Split(clause, 2)[0])) {
				return out
			}
		}
		out.Work = publicationTaskStart.MatchString(text)
		if publicationWords.MatchString(text) {
			out.Reason = "发布条件尚未核实，工作台不会自动推送或创建 PR。条件满足后请在原任务中明确提出。"
		}
		return out
	}
	var noPR bool
	for _, clause := range clauses {
		if clause == "" || publicationNoMerge.MatchString(clause) {
			continue
		}
		if publicationNoPR.MatchString(clause) {
			noPR = true
			continue
		}
		if publicationRefusal.MatchString(strings.ReplaceAll(clause, "分别", "")) {
			return Instruction{}
		}
		if !publicationWords.MatchString(clause) {
			if out.Action != "" || !publicationTaskStart.MatchString(clause) {
				return Instruction{}
			}
			if !out.workScope(clause) {
				return Instruction{}
			}
			continue
		}
		out.All = out.All || strings.Contains(clause, "分别")
		if publicationTaskStart.MatchString(clause) && !strings.HasPrefix(clause, "完成后") && !strings.HasPrefix(clause, "完成之后") {
			boundary := publicationWorkEnd.FindStringIndex(clause)
			if boundary == nil || publicationWords.MatchString(clause[:boundary[0]]) {
				return Instruction{}
			}
			if !out.workScope(clause[:boundary[0]]) {
				return Instruction{}
			}
			clause = strings.TrimSpace(clause[boundary[1]:])
		}
		prefix := publicationPrefix.FindString(clause)
		body := clause[len(prefix):]
		if match := publicationShortCreate.FindStringSubmatch(body); match != nil {
			body = "「" + match[1] + "」" + match[2]
		} else if match := publicationShortPush.FindStringSubmatch(body); match != nil && strings.ContainsAny(prefix, "只仅") {
			body = "「" + match[1] + "」推送"
		} else if strings.HasPrefix(strings.ToLower(body), "push ") {
			if match := publicationOnlyRepository.FindStringSubmatch(strings.TrimSpace(body[len("push "):])); match != nil {
				body = "「" + match[1] + match[2] + "」推送"
			}
		}
		if !publicationPushOnly.MatchString(body) && !publicationPR.MatchString(body) {
			rest, ok := strings.CutPrefix(body, "推送")
			if !ok && strings.ContainsAny(prefix, "只仅") {
				rest, ok = strings.CutPrefix(body, "推 ")
			}
			if ok {
				if named := publicationNamed.FindStringSubmatch(strings.TrimSpace(rest)); named != nil && named[4] == "" {
					body = strings.TrimSpace(rest) + "推送"
				}
			}
		}
		if publicationMany.MatchString(body) {
			out.All = true
			if strings.Contains(publicationMany.FindString(body), "两") {
				out.RepositoryCount = 2
			}
			body = publicationMany.ReplaceAllString(body, "")
		} else if match := publicationNamed.FindStringSubmatch(body); match != nil && !publicationPushOnly.MatchString(body) {
			if !out.namedRepository(match) {
				return Instruction{}
			}
			body = match[4]
		}
		body = publicationPrefix.ReplaceAllString(body, "")
		switch {
		case publicationPR.MatchString(body):
			out.Action = domain.PublicationCreate
		case publicationPushOnly.MatchString(body):
			if out.Action == "" {
				out.Action = domain.PublicationPush
			}
		default:
			return Instruction{}
		}
	}
	if noPR && out.Action != domain.PublicationPush || out.Repository != "" && out.All {
		return Instruction{}
	}
	return out
}
