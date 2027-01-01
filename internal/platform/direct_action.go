package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func directInputOrigin(ctx context.Context, in domain.DirectMessageInput) domain.DirectInputOrigin {
	if remote.DeviceID(ctx) != "" {
		return domain.DirectRemoteInput
	}
	if !in.LocalInput {
		return domain.DirectUnverifiedInput
	}
	return domain.DirectLocalInput
}

type directActionKind string

const (
	planSkill   directActionKind = "plan_skill"
	planRoutine directActionKind = "plan_routine"
	createTeam  directActionKind = "create_team"
	planTeam    directActionKind = "plan_team"
	suggestTeam directActionKind = "suggest_team"
)

type directAction struct {
	routine       domain.DirectRoutineInput
	kind          directActionKind
	count         int
	names         []string
	task          string
	privateMemory []string
}

func (a directAction) planning() bool {
	return a.kind == createTeam || a.kind == planTeam || a.kind == planRoutine || a.kind == planSkill
}

const teamPrefix = `(?i)^(?:(?:请你?|麻烦你?|帮我|帮忙|给我|你来|我需要你|替我|现在|直接|自动|按需|为我|马上|立即|please)\s*)*`

const teamClause = `(?:专门|用来|用于|目标|分工|分别|负责|处理|管理|做|写|帮助?|取名|名叫|名为|叫|名字|另?一个|另?一位|每个|每位|作为|for\b|to\b|named\b|that\b|who\b)[^，,。；;！？!?\r\n]+`
const teamNameLabel = `(?:名叫|叫[作做]?|名为|取名为?|名字是|named\b)`

var (
	teamPlanner       = regexp.MustCompile(`(?i)^/?dr\s+eggbot(?:$|[\s:：，,。])`)
	directTeamRequest = regexp.MustCompile(teamPrefix + `(?:创建|新建|建立|建|新增|组建|搭建|设立|create\b|build\b|set up\b)\s*`)
	teamPreview       = regexp.MustCompile(teamPrefix + `(?:先)?(?:规划|设计|推荐|建议|策划|plan\b|suggest\b)\s*`)
	teamSubject       = regexp.MustCompile(`(?i)^[\p{L}\p{N}_.· +、-]{0,52}?(?:bots?\b|机器人|助手|智能体)\s*(?:团队方案|团队|小组|team\b)?\s*(?:[，,:：、]?\s*` + teamClause + `(?:[，,]\s*` + teamClause + `)*)?$`)
	teamUnclear       = regexp.MustCompile(`(?i)[不勿没若吗呢？?]|(?:^|[^分识区特级性类鉴个])别|假设|假如|如果|撤回|暂缓|暂停|确认|先问|先告诉|先告知|先征|先让|先预|先拟|批准|同意|是否|能否|再决定|等我|稍后|通过后|取消|停止|只要|仅|先看|先给|以后|示例|例子|举例|例如|原话|转述|复述|引述|引用|(?:再|才)(?:执行|操作|创建|新建|建队|开始|动手|做)|[等待].*(?:通知|点头|指示)|这(?:句|段)话|此为|说的|预览|草拟|模拟|演示|群聊|\b(?:if|unless|when|once|wait|later|no|not|never|stop|example|quote|before|after|approval|explain|preview)\b`)
	teamOtherObject   = regexp.MustCompile(`(?i)^(?:[一两二三四五六七八九十0-9]*[份封段篇条句行张本页]|文档|评论|注释|笔记|报告|文件|目录|群组|按钮|界面|需求|模板|教程|示意图|[a-z]+\s+(?:guide|post|report|article|file)\b)|转发|暗示|写着|原文|样例|标题为|提到|展示|包含|提示词|不要|假想|倘若|尚未|还未|讲解`)
	teamNameHint      = regexp.MustCompile(`(?i)` + teamNameLabel)
	teamQuotedName    = regexp.MustCompile(`(?i)(` + teamNameLabel + `)\s*(?:“([\p{L}\p{N}_.· -]{1,40})”|「([\p{L}\p{N}_.· -]{1,40})」|"([\p{L}\p{N}_.· -]{1,40})")`)
	teamNamed         = regexp.MustCompile(`(?i)` + teamNameLabel + `\s*([\p{L}\p{N}_.· -]{1,40}?)(?:的\s*(?:bot|机器人|助手|智能体))?\s*(?:[,，。.!！]|$)`)
	teamSize          = regexp.MustCompile(`(?i)^(?:([一两二三四五六七八九十百0-9]+)\s*(?:个|名|位|只|款)|([0-9]+|a|an|one|two|three|four|five|six)\s+)`)
	teamCollection    = regexp.MustCompile(`(?i)^一[组队批]|团队|小组|多个|几[个位名]|\bteam\b|\bbots\b`)
	teamUnit          = regexp.MustCompile(`(?i)^(?:一个|一支|a\b|one\b).*?(?:bot|机器人|助手|智能体)\s*(?:团队|小组|team\b)`)
	repeatedWork      = regexp.MustCompile(`(?i)调研|总结|整理|汇总|分析|核对|检查|审查|审校|校对|同步|编写|撰写|生成|导出|收集|翻译|记录|查询|发布|review|check|summarize|generate|analyze|collect|translate`)
	taskPeriod        = regexp.MustCompile(`今天|今日|本周|这周|本月|昨天|昨日|上周|上月|(?:20[0-9]{2}年)?[0-9]{1,2}月[0-9]{1,2}日`)
)

var (
	specialistPrefix  = regexp.MustCompile(teamPrefix)
	specialistPeriod  = regexp.MustCompile(`\s*(?:` + taskPeriod.String() + `)\s*的?\s*`)
	specialistSubject = regexp.MustCompile(`^[\p{L}\p{N}]+(?: [\p{L}\p{N}]+)*$`)
	specialistTitle   = regexp.MustCompile(`(?i)(?:专员|小助手|助手|助理|负责人|分析师|编辑|bot|specialist|assistant)$`)
	specialistNoun    = regexp.MustCompile(`^(?:报表|报告|账单|数据|销售数据|邮件|文档|记录|订单|资料|文案)$`)
)

func (a directAction) allowsSpecialist(bot domain.PlannedBot) bool {
	if len(a.privateMemory) == 0 {
		return true
	}
	specialist := memoryComparable(bot.Name + bot.Role)
	for _, private := range a.privateMemory {
		if strings.Contains(specialist, private) {
			return false
		}
	}
	task := strings.TrimSpace(specialistPeriod.ReplaceAllString(a.task, ""))
	task = strings.TrimRight(strings.TrimPrefix(task, specialistPrefix.FindString(task)), " 。.!！")
	verb := repeatedWork.FindStringIndex(task)
	if verb == nil || verb[0] != 0 || strings.TrimSpace(strings.TrimPrefix(bot.Role, "负责")) != task {
		return false
	}
	subject := strings.TrimSpace(task[verb[1]:])
	title := specialistTitle.FindString(bot.Name)
	stem := strings.TrimSpace(strings.TrimSuffix(bot.Name, title))
	if title == "" || !specialistSubject.MatchString(stem) || !specialistSubject.MatchString(subject) {
		return false
	}
	return stem == subject || strings.HasSuffix(subject, " "+stem) || specialistNoun.MatchString(stem) && strings.HasSuffix(subject, stem)
}

func reportedBotRequest(text string) bool {
	return domain.ReportedBotRequest(text)
}

func canSuggestBot(content string) bool {
	if !directTaskEligible(content) || !repeatedWork.MatchString(content) || teamUnclear.MatchString(content) {
		return false
	}
	if routineCadence.MatchString(routineTrim(content)) && routineContact.MatchString(content) {
		return false
	}
	text := strings.Join(strings.Fields(content), " ")
	mention := strings.HasPrefix(text, "@") && strings.IndexAny(text[1:], " ：:") > 0
	return !mention && !handoffAddress.MatchString(text) && !handoffMessage.MatchString(text)
}

func directTaskKey(c domain.DirectChat, origin domain.DirectInputOrigin, in domain.DirectMessageInput) string {
	if origin != domain.DirectLocalInput || c.Branch != nil || in.ReplyToMessageID != "" || len(in.AttachmentIDs) != 0 || !canSuggestBot(in.Content) || requestedTeam(in.Content).kind != "" {
		return ""
	}
	task := strings.ToLower(strings.Join(strings.Fields(in.Content), " "))
	task = strings.Trim(taskPeriod.ReplaceAllString(task, ""), " ，,。.!！")
	if utf8.RuneCountInString(task) < 6 {
		return ""
	}
	return hash(task)
}

func requestedTeam(text string) directAction {
	text = strings.TrimSpace(text)
	if reportedBotRequest(text) {
		return directAction{}
	}
	if teamPlanner.MatchString(text) {
		return directAction{kind: planTeam}
	}
	prefix := teamPreview.FindString(text)
	preview := prefix != ""
	if !preview {
		prefix = directTeamRequest.FindString(text)
	}
	if prefix == "" {
		return directAction{}
	}
	text = teamQuotedName.ReplaceAllString(text, "$1 $2$3$4")
	object := strings.TrimRight(strings.TrimPrefix(text, prefix), " 。!！.")
	if !teamSubject.MatchString(object) || teamOtherObject.MatchString(object) ||
		teamUnclear.MatchString(text) || strings.ContainsAny(text, "「」『』“”‘’\"'<>\x60[]{}\n\r#/\\") {
		return directAction{}
	}
	if preview || strings.Contains(text, "方案") {
		return directAction{kind: planTeam}
	}
	action := directAction{kind: createTeam, count: 1}
	for _, named := range teamNamed.FindAllStringSubmatch(object, maxTeamSize) {
		action.names = append(action.names, strings.TrimSpace(named[1]))
	}
	if len(action.names) != len(teamNameHint.FindAllStringIndex(object, maxTeamSize+1)) {
		return directAction{kind: planTeam}
	}
	if teamUnit.MatchString(object) {
		action.count = 0
	} else if size := teamSize.FindStringSubmatch(object); size != nil {
		n := strings.ToLower(size[1] + size[2])
		count, _ := strconv.Atoi(n)
		if count == 0 {
			count = map[string]int{"一": 1, "二": 2, "两": 2, "三": 3, "四": 4, "五": 5, "六": 6,
				"a": 1, "an": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6}[n]
		}
		if count < 1 || count > maxTeamSize {
			return directAction{kind: planTeam}
		}
		action.count = count
	} else if teamCollection.MatchString(object) {
		action.count = 0
	}
	return action
}

func verifiedDirectProposalTurn(turn domain.DirectTurn, chat, message domain.ID) bool {
	receipt := turn.Receipt
	return turn.BrowserRead == nil && turn.Origin == domain.DirectLocalInput && turn.ChatID == chat &&
		turn.ReplyMessageID == message && turn.State == domain.RunSucceeded && turn.AcceptedAt != nil && !turn.AcceptedAt.IsZero() &&
		receipt != nil && receipt.State == domain.RunSucceeded && receipt.AcceptedAt != nil && receipt.AcceptedAt.Equal(*turn.AcceptedAt) &&
		receipt.FinishedAt != nil && !receipt.FinishedAt.Before(*turn.AcceptedAt) && receipt.Provider != nil &&
		!receipt.Provider.ObservedAt.IsZero() && receipt.Provider.Outcome == domain.ModelResponse &&
		receipt.Interruption == "" && receipt.WriteEvidence != domain.WriteInputNotSent
}

func directActionForInput(r domain.Reader, j directJob, msg domain.Message) (directAction, error) {
	if j.turn.SkillDraftVersion != nil {
		if !j.turn.SkillDraftVersion.Equal(j.bot.UpdatedAt) || j.chat.ProjectID != "" || j.chat.Handoff ||
			j.turn.BrowserRead != nil || j.turn.Origin != domain.DirectLocalInput || j.chat.Branch != nil || len(j.files) != 0 ||
			msg.SourceKind != domain.SourceUser || msg.SenderID != domain.LocalUser || msg.ReplyToMessageID != "" ||
			msg.InheritedAuthor != "" || msg.Sequence != j.turn.ContextThrough {
			return directAction{}, domain.Forbidden
		}
		return directAction{kind: planSkill}, nil
	}
	if j.chat.Handoff || j.turn.BrowserRead != nil || j.turn.Origin != domain.DirectLocalInput || j.chat.Branch != nil || len(j.files) != 0 ||
		msg.SourceKind != domain.SourceUser || msg.SenderID != j.chat.OwnerID || msg.ReplyToMessageID != "" ||
		msg.InheritedAuthor != "" || msg.Sequence != j.turn.ContextThrough {
		return directAction{}, nil
	}
	action := requestedTeam(msg.Content)
	if publicBotText(msg.Content) != msg.Content {
		return directAction{}, nil
	}
	if action.kind != "" {
		return action, nil
	}
	return routineAction(r, j, msg)
}

func (action directAction) instructions() string {
	if action.kind == planSkill {
		return " Draft one reusable skill from the user's description. Do not do the work, use tools, access files, request credentials or claim the skill is installed. Reply in the user's language. Return only Markdown. First line: # short-lowercase-name using lowercase ASCII letters, digits and hyphens, at most 64 characters. Next nonempty line: a single sentence describing when to use the skill. Then give clear instructions, checks and actions that need the user's approval. Never grant permissions or bypass existing restrictions."
	}
	if action.kind == planRoutine {
		return routinePrompt(action.routine)
	}
	const format = ` Return ONLY a single JSON object in this exact form: {"reply":"short answer","proposal":{"kind":"create_team","bots":[{"name":"short unique Bot name","role":"one-line job description"}]}}. If no proposal is appropriate, use {"reply":"answer or question","proposal":null}. The proposal may only include names and responsibilities, never credentials, private memories, tools, account settings or permissions. Do not claim creation, activation, scheduling or dispatch. The platform validates the proposal. Use the user's language.`
	if action.kind == suggestTeam {
		return " This user has repeated the same work. Do the requested work first with your usual capabilities, include the full answer in reply, then propose one specialist Bot to take it on if useful. Your proposal needs explicit review." + format
	}
	return " You are the dr eggbot team planner. Do not call tools. Only when the last user input requests Bots or team planning, propose one to six new specialist Bots. Respect the requested count, names, and duties. For a complex goal divide responsibilities and specify each handoff in the roles. Quoted, hypothetical or negated requests do not ask for creation." + format
}

func decodeActionObject(raw []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return false
	}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}') && len(fields) == 0 && d.Decode(new(any)) == io.EOF
}

func actionReply(text string) (string, json.RawMessage, bool) {
	var reply string
	var proposal json.RawMessage
	if !decodeActionObject([]byte(text), map[string]any{"reply": &reply, "proposal": &proposal}) || strings.TrimSpace(reply) == "" ||
		domain.RedactInlineSecrets(reply) != reply || strings.Contains(reply, "[已脱敏]") {
		return "", nil, false
	}
	if string(proposal) == "null" {
		proposal = nil
	}
	return strings.TrimSpace(reply), proposal, true
}
