package coordination

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	workspaceWriteAction = `(?:更新工作区|改仓库|git worktree)`
	codeSample           = `(?:示例|样例|范例|例子|片段|块)`
	codeWriteAction      = `(?:修改|改|实现)代码(?:( *的? *` + codeSample + `)( *(?:文件|` + writeExplicitFile + `))?)?`
	writeAction          = `(?:(?:修改|(?:把结果 *)?写入|替换)(?:工作区)?文件|` + codeWriteAction + `|` + workspaceWriteAction + `)`
	writeRequester       = `(?:请(?:帮我|你)?|帮我|麻烦(?:你)?) *`
	writeManner          = `(?:按(?:照)?|依照|遵照|照|根据|依据) *(?:(?:原有|现有|已有|既有|既定|上述|此前|之前|双方|已经?|原) *的? *)*` +
		`(?:(?:约定|定|商定|确定|确认|批准|通过) *的? *)?(?:约定|协议|方案|计划|要求|规则|规范|步骤|流程|顺序)`
	currentWork        = `(?:现在|这次|本次|这轮|本轮)`
	writeTime          = `(?:` + currentWork + `|马上|暂时)`
	writeOpeningOrder  = `(?:先|依次|逐项)`
	writeRelativeOrder = `(?:然后|接着|随后|再)`
	writeSequencer     = `(?:` + writeOpeningOrder + `|` + writeRelativeOrder + `)`
	writeModifier      = `(?:(?:` + writeTime + `|` + writeSequencer + `|` + writeManner + `) *)`
	writeRequestLead   = writeModifier + `*(` + writeRequester + `)?` + writeModifier + `*`
	writeDenialTail    = ` *(?:(?:擅自|直接|实际) *|` + writeModifier + `)*`
	writeDenial        = directoryDenialMarker + writeDenialTail
	writeObjectSuffix  = `(?: *的? *(?:内容|结构|配置|编码))?`
	writeConjunction   = `(?:以及|并且|并)`

	writeJoin       = ` *(?:` + writeConjunction + `|或者|和|与|及|或|、) *`
	writeEdit       = `(?:(?:(?:把|将) *(?:结果|改动|修改|变更|内容|代码) *)?(?:写入|写回|回写|保存到)|写入|写回|回写|写|保存|修改|改动|更改|改写|改|编辑|替换|更新|删除|创建|覆盖|实现|触碰|碰|动)`
	writeEditList   = writeEdit + `(?:` + writeJoin + writeEdit + `)*`
	writeAttribute  = `(?:内容|结构|(?:默认)?配置|编码|权限|名称|路径|格式|默认值)`
	writeNameChars  = `\p{L}\p{M}\p{N}_`
	writeStemPart   = `[` + writeNameChars + `-]+`
	writePathChar   = `[` + writeNameChars + `.-]`
	writePathPrefix = `(?:` + writePathChar + `*/)`
	writeBareName   = `(?-i:[\w-]+)`
	writeExtension  = `\.` + writeBareName
	writeDottedName = `(?:\.?` + writeStemPart + `(?:\.` + writeStemPart + `)*)?` + writeExtension
	writeFileName   = `(?:` + writeDottedName + `|` + writeBareName + `)`
	quotedPathPart  = writePathChar + `+(?: +` + writePathChar + `+)*`

	inlineFileToken     = "\ufff9"
	inlineBareNameToken = "\ufffa"
	writeFilePath       = writePathPrefix + `*` + writeFileName
	writeFileRef        = `(?:` + writeFilePath + `|` + inlineFileToken + `|` + inlineBareNameToken + `)`
	writeFileRefs       = writeFileRef + `(?:` + writeJoin + writeFileRef + `)*`
	writeExplicitFile   = `(?:` + writePathPrefix + `+` + writeFileName + `|` + writeDottedName + `|` + inlineFileToken + `)`
	writeNamedFile      = `(?:` + writeExplicitFile + `|` + inlineBareNameToken + `)`
	writeNamedFiles     = writeNamedFile + `(?:` + writeJoin + writeNamedFile + `)*`
	writeSectionKind    = `(?:步骤|说明|章节|小节|段落|标题|表格|列表|示例|链接|条目|注释|` + writeAttribute + `)`
	writeSectionLabel   = `(?:安装|部署|配置|使用|启动|运行|构建|升级|迁移|测试|核对|验收|排查|故障|接口|环境|参数)`
	writeFileSection    = ` *[内中里](?:面)? *的? *(?:(?:\x{fffc}|` + inlineBareNameToken + `) *(?:` + writeSectionKind + `)?|` +
		`(?:` + writeSectionLabel + ` *|` + writeBareName + ` *)*` + writeSectionKind + `)`
	writeFileSectionOpt = `(?:` + writeFileSection + `)?`

	writeTarget = `(?:` + resourceQuantifier + `)?(?:(?:工作区|项目|本地|磁盘) *(?:[上内中里] *)?的? *)?` +
		`(?:(?:源?文件|配置(?:文件)?)(?: *` + writeFileRefs + writeFileSectionOpt + `)?|源?代码|源码|目录|工作区|仓库|` + writeNamedFile + writeFileSectionOpt + `)` +
		`(?: *(?:[内中里] *)?的? *` + writeAttribute + `(?:` + writeJoin + writeAttribute + `)*)?`
	writeTargets     = writeTarget + `(?:` + writeJoin + writeTarget + `)*`
	writeTargetScope = ` *(?:(?:都|也|均|一律) *|` + writeModifier + `)*`
	writeMutation    = `(?:(?:在工作区 *)?` + writeEditList + ` *` + writeTargets +
		`|对 *` + writeTargets + ` *(?:进行|作|做)? *(?:任何|任意)? *` + writeEditList + `)`
	writeDiskAction  = `(?:落盘|写盘|存盘|写入磁盘|保存到(?:磁盘|本地|工作区|仓库|文件)|git worktree)`
	writeTransfer    = `(?:写入|写回|回写)`
	writeSave        = `保存(?: *(?:改动|更改|修改|变更))?`
	writeRestriction = `(?:` + writeDenial + `(?:` + writeMutation + `(?:` + writeJoin + `(?:` + writeDenial + `)?` + writeMutation + `)*|` + writeTransfer + `|` + writeDiskAction + `)` +
		`|` + writeTargets + writeTargetScope + writeDenial + writeEditList + `)`
	writePreserveAction = `(?:保持|维持) *`
	writePreserveState  = `(?:原样|不变|现状)`
	writePreservation   = `(?:` + writeTargets + writeTargetScope + writePreserveAction + writePreserveState +
		`|` + writePreserveAction + writeTargets + ` *` + writePreserveState + `)`
	writeOutputOnly   = `(?:只(?:能)?|仅(?:限|可|能)?) *`
	writeOutputAction = `(?:展示|显示|列出|贴出|给出|输出|提供) *`
	replyOnlyOutput   = writeOutputOnly + `在 *(?:回复|答复|回答)(?:[里中内])? *` + writeOutputAction + `(.*?)`
	chatOnlyOutput    = writeOutputOnly + `在 *(?:聊天|对话)(?:[里中内])? *` + writeOutputAction +
		`(?:(?:修改|改动|更新)后 *的? *)?(?:源?代码|补丁|diff|差异|代码改动|修改结果)`
	writePurposeVerb      = `(?:保持|保留|恢复|修复|避免|确保)`
	writePurposeAction    = `(?:` + writePurposeVerb + `|` + workInspection + `|解决|防止|提高|降低|减少|加快|优化|改善|保证|支持|兼容|完成|复核)`
	writePurposeArgument  = ` *[^ 了过()（）][^()（）]*`
	bareWritePurpose      = writePurposeVerb + writePurposeArgument
	explicitWritePurpose  = `(?:(?:以便|以免|以求|用来|用于|为了) *[^()（）]+|(?:以|来) *` + writePurposeAction + writePurposeArgument + `)`
	writeTailObject       = `(?:` + writeFileRefs + ` *)?` + writeObjectSuffix + ` *`
	writeSectionTail      = writeFileRefs + writeFileSection + ` *(?:` + explicitWritePurpose + `)?`
	directedPurposeObject = `(?:` + workCheckTarget + `|` + writeAttribute +
		`|命令|原问题|现状|原样|样本|(?:` + writeSectionLabel + `) *(?:速度|性能|时间|流程|步骤|问题)?)`
	directedBarePurpose = writePurposeVerb + ` *` + directedPurposeObject
	directedPurpose     = `(?:以便|以免|以求|用来|用于|为了|以|来) *(?:` + writePurposeAction + ` *` + directedPurposeObject +
		`|回归验证|` + workTest + `)`
	restrictionPurpose = `(?:以 *[^ 前后内外及()（）]|来|用来|用于|为了|` + writePurposeVerb + `) *[^()（）]+`
	writeElaboration   = `(?: *等(?:内容|资源)?)?(?: *(?:(?:[：:]|包括|包含|尤其是|特别是|例如|比如) *` + writeTargets +
		`|((?:[内中里] *(?:面 *)?的?|的) *[^()（）]+)` +
		`|(` + restrictionPurpose + `)))?`

	approvalIntro       = `(?:(?:请|暂时|` + currentWork + `) *)*`
	approvalActionMode  = `(?:(?:实际|正式|直接|开始|着手) *|` + writeModifier + `)*`
	approvalExecuteVerb = `(?:执行|实施)`
	approvalWorkRef     = `(?:(?:(?:这|那)[个项]?|该|(?:本次|当前|剩余|后续) *的?) *)?(?:方案|计划|改动|修改|(?:修复|修补)(?: *步骤)?)`
	approvalExecution   = `(?:动手|开工|开始做|` + approvalExecuteVerb + `(?: *` + approvalWorkRef + `)?)`
	approvalAction      = `(?:修改|改动|落盘|写入|写回|` + writeSave + `|` + writeMutation + `|` + approvalExecution + `)`
	approvalResult      = `(?:(?:先|亲自|明确|正式|书面) *)*(?:确认|同意|批准|回复|通过|审[批核]通过|审阅|拍板|点头|授权|许可)`
	approvalTopic       = `(?:(?:本次|这次|当前) *的? *)?(?:方案|计划|改动|变更|请求|操作)`
	approvalTopicOpt    = `(?: *` + approvalTopic + `)?`
	approvalActor       = `(?:我(?:们)?|人工|用户|本人|审批人|评审(?:人)?|(?:项目)?负责人)`
	approvalOutcome     = `(?:` + approvalActor + ` *的? *` + approvalResult + `|确认|批准|同意|授权|审批(?:通过)?)`
	approvalReceipt     = `(?:得到|获(?:得)?|取得|收到|经(?:过)?)`
	approvalSignal      = `(?:(?:(?:由|让) *)?` + approvalActor + ` *` + approvalResult + ` *(?:了 *)?|` + approvalReceipt + ` *` + approvalOutcome + `)`
	approvalWait        = `(?:等(?:待|到)?|待) *[^，,\n]{0,16}?` + approvalResult
	approvalNeed        = `(?:必须|务必|须|需(?:要)?|要)`
	approvalRequired    = `(?:(?:` + approvalNeed + ` *)+(?:先 *)?|先 *)(?:` + approvalSignal + `|` + approvalWait + `)`
	approvalMissing     = `(?:尚未|未|还?没(?:有)?)`
	approvalUnconfirmed = approvalActor + ` *(?:` + approvalMissing + `|不) *` + approvalResult
	approvalIf          = `(?:如果|假如|若|要是)`
	approvalAfter       = `(?:[之以]?后 *)`
	approvalSequencer   = `(?:再|就|才(?:能|可以|可|准许?|允许)?|方(?:可|能)) *`
	approvalSequence    = `(?:` + approvalSequencer + `|请 *)`
	approvalActionLead  = `^(?:你(?:们)? *)?(?:` + approvalSequence + `)?(?:请 *)?`
	approvalActionStart = approvalActionLead + `(?:在 *)?` + approvalActionMode
	approvalEnd         = ` *(?:吧 *)?[.!！]?$`
	workInspection      = `(?:核对|检查|验证|测试|查看|读取)`
	workCommunication   = `(?:通知|告知|告诉|提醒|汇报|通告|公告|回复|答复|说明|反馈|群消息|消息|邮件|发(?:送|出|布)?)`
	workOtherAction     = `(?:` + workInspection + `|` + workCommunication + `|` + writeOutputAction + `|运行|提交|推送|` + approvalExecuteVerb + `)`
	workTest            = `(?:(?:本地|前端|后端|单元|集成|回归|全量|端到端) *)*测试`
	workRunTest         = `(?:运行|执行) *(?:` + workTest + `|\x{fffc})`
	workCheckTarget     = `(?:` + writeTargets + `|结果|默认值|差异|日志|` + workTest + `)`
	earlierTime         = `(?:上次|上一?轮|此前|先前|之前|以前|当时|原来)`
	previousTime        = `(?:` + earlierTime + `|旧)`
	restrictionKind     = `(?:要求|规定|约定|指令|口径|限制|说明|规则)`
	pastRestrictionText = `(?:是|属于) *` + previousTime + ` *的? *` + restrictionKind
)

var (
	writeQuote = regexp.MustCompile("(?m:^[\\t\\p{Zs}]*>[^\\n]*)|(`+|" +
		`“[^”\r\n]*”|‘[^’\r\n]*’|「[^」\r\n]*」|『[^』\r\n]*』|"[^"\r\n]*")`)
	quotedWriteFile   = regexp.MustCompile(`^(?:(?:` + quotedPathPart + `)?/)*(?:` + quotedPathPart + `)?` + writeExtension + `$`)
	bareBacktickFile  = regexp.MustCompile(`^` + writePathPrefix + `*` + writeBareName + `$`)
	writeDirective    = regexp.MustCompile(`(?i)^(?:(目标|计划)[：:] *)?` + writeRequestLead + writeAction)
	bareWriteTail     = regexp.MustCompile(`(?i)^(?:` + writeTailObject + `(?:` + explicitWritePurpose + `|` + bareWritePurpose + `)?|` + writeSectionTail + `)` + approvalEnd)
	closedWriteTail   = regexp.MustCompile(`(?i)^(?:` + writeNamedFiles + ` *)?` + writeObjectSuffix + approvalEnd)
	directedWriteTail = regexp.MustCompile(`(?i)^(?:` + writeTailObject + `(?:` + directedPurpose + `|` + directedBarePurpose + `)?|` +
		writeFileRefs + writeFileSection + ` *(?:` + directedPurpose + `)?)` + approvalEnd)
	writeHold = regexp.MustCompile(`(?i)^(?:必须 *|` + writeModifier + `|` + writeRequester + `)*(?:` +
		writeRestriction + writeElaboration +
		`|` + writePreservation +
		`|(?:(?:保持|仅限|全程) *)?只读(?:模式)?` +
		`|` + writeOutputOnly + `(?:交|提交|出|给出|提供|输出|讨论) *(?:变更|修改|实施|修复)? *(?:方案|计划)` +
		`|` + replyOnlyOutput + `|` + chatOnlyOutput +
		`)(?: *吧)? *[.!！]?$`)
	attributeComplement  = regexp.MustCompile(`^的 *(?:是|人|原因|话|做法|说法|方法|方式|规定|要求)|[时前后] *(?:先|要|才|再|请|就|须)`)
	pastRestriction      = regexp.MustCompile(pastRestrictionText)
	parentheticalExample = regexp.MustCompile(`^(?:例如|比如|(?:(?:这是|以下是|此为) *)?` +
		`(?:旧例|(?:仅|只)?举例|仅供(?:参考|对照|核对)|(?:` + previousTime + `|历史) *的? *(?:` + restrictionKind + `|例子|示例|记录))(?:[[:space:]，,：:。.!！；;]|$))`)
	currentWriteScope = regexp.MustCompile(`^(?:` + writeRequester + `)?` + currentWork)
	writeComplement   = regexp.MustCompile(`^(?:(?:\x{fffc}|` + writeFileRefs + writeFileSectionOpt + `) *)?(?:` +
		`的是|的人|的原因|这件事|一事|是|[以之]?[前后]|时|了|过|已|曾|` +
		writeObjectSuffix + ` *(?:(?:又|再次|仍(?:然)?|还是|刚才|刚刚) *)*(?:` +
		`(?:失败|出错|报错|被拒绝|(?:没(?:有|能)?|未(?:能)?|不)(?:成功|生效))(?:$|[ .!！:：]|了|后|时|过|并|但|的原因)|` +
		`(?:遇到|出现|提示)了? *(?:权限(?:不足|问题)|错误|异常|冲突)))`)
	reportedSpeech        = regexp.MustCompile(`(?:说(?:过|了)?|(?:^|[^名简别俗对])称|提到|写道)(?: *[：:]|$)`)
	leadingContrast       = regexp.MustCompile(`^` + contrastConnector + ` *`)
	leadingConjunction    = regexp.MustCompile(`^` + writeConjunction + ` *`)
	leadingWriteOrder     = regexp.MustCompile(`^(?:(?:` + writeTime + `|` + writeManner + `) *)*(?:(` + writeOpeningOrder + `)|` + writeRelativeOrder + `)`)
	leadingWriteTime      = regexp.MustCompile(`^` + writeModifier + `*` + writeTime)
	writeClauseSpan       = regexp.MustCompile(`[^，,\n]+`)
	workActionToken       = regexp.MustCompile(writeNamedFile + `|(` + writeJoin + `)`)
	fusedWorkJoin         = regexp.MustCompile(writeConjunction)
	verbJoin              = regexp.MustCompile(`^并(?:且)?$`)
	workActionHead        = regexp.MustCompile(approvalActionStart + `(?:` + approvalAction + `|` + writeDiskAction + `|` + workOtherAction + `|` + writePurposeVerb + `)`)
	workExecution         = regexp.MustCompile(approvalActionStart + approvalExecuteVerb + ` *[` + writeNameChars + ` -]+` + approvalEnd)
	workJoinLead          = regexp.MustCompile(`^` + writeJoin)
	workCompanion         = regexp.MustCompile(approvalActionStart + `(?:` + workRunTest + `|` + workInspection + `(?: *` + workCheckTarget + `)?|` + bareWritePurpose + `)` + approvalEnd)
	directedWorkCompanion = regexp.MustCompile(`(?i)^` + writeRequestLead + `(?:` + workRunTest + `|` + workInspection + ` *` + workCheckTarget + `|` + directedBarePurpose + `)` + approvalEnd)

	workspaceWriteDenial = directoryDenial{
		actionAndTarget: regexp.MustCompile(`(?i)^` + writeDenialTail + `(?:` + writeMutation + `|` + writeDiskAction +
			`|(?:` + writeTransfer + `|` + writeSave + `) *(?:吧 *)?[.!！]?$)`),
		target:     regexp.MustCompile(`(?i)` + writeTargets),
		actionOnly: regexp.MustCompile(`(?i)^` + writeDenialTail + writeEditList + writeElaboration + ` *(?:吧 *)?[.!！]?$`),
	}

	approvalThen      = regexp.MustCompile(`^` + approvalSequence)
	approvalWrite     = regexp.MustCompile(approvalActionStart + approvalAction + approvalEnd)
	approvalWriteSpan = regexp.MustCompile(`(?i)` + approvalActionStart + `(?:(?:` + approvalExecuteVerb + ` *)?` + writeMutation +
		`|(?:(?:把|将) *[^，,\n]{1,24}? *)?` + writeDiskAction + `)`)
	approvalOtherAction = regexp.MustCompile(approvalActionStart + workOtherAction)
	approvalInquiry     = regexp.MustCompile(`^(?:` + writeRequester + `)*(?:判断|核对|查明|分析|评估|询问|确认|说明)[^，,\n]*(?:是否|为何|为什么|能否)`)
	approvalRuleName    = regexp.MustCompile(`(?:规定|约定|要求) *$`)
	approvalAuthority   = regexp.MustCompile(`(?i)` + approvalSignal + `|` + approvalUnconfirmed + `|批准|审批|授权|许可|after (?:i |we )?(?:confirm|approve)\b`)
	approvalActionLink  = regexp.MustCompile(`(` + approvalAfter + `)|` + approvalSequencer)
	approvalTopicOnly   = regexp.MustCompile(`^` + approvalTopic + `$`)
	approvalCompleted   = regexp.MustCompile(`(?:已(?:经)?|业已|曾经?|无须|不需要|不必再|无需再|不用再) *$`)
	approvalNeedStart   = regexp.MustCompile(`^` + approvalNeed)
	approvalDenial      = regexp.MustCompile(`^(?:否则 *)?(?:你(?:们)? *)?(?:就 *)?` + writeDenial)
	pastApproval        = regexp.MustCompile(`^(?:这|那|此)? *(?:仅|只)? *` + pastRestrictionText)
	writeBeforeApproval = regexp.MustCompile(` *(?:[之以]?前 *(?:请 *)?(?:` + approvalRequired + `|` + approvalSignal + `|` + approvalWait + `)|` +
		`(?:的 *)?前提 *是 *` + approvalSignal + `|` + approvalRequired + `)` + approvalTopicOpt + approvalEnd)
	approvalGates = []struct {
		condition      *regexp.Regexp
		actionMatches  func(string) bool
		implicitAction bool
		requiresAfter  bool
	}{
		{regexp.MustCompile(`(?i)` + approvalIntro + `(?:` + approvalRequired + `|` + approvalWait +
			`|after (?:i |we )?(?:confirm|approve)\b *)`), approvalWriteAction, true, false},
		{regexp.MustCompile(approvalIntro + `(?:只有(?:在)?|仅(?:限)?在|只在|` + approvalIf + `) *` + approvalSignal), approvalWriteAction, false, false},
		{regexp.MustCompile(approvalIntro + `(?:除非 *` + approvalSignal +
			`|(?:(?:在|` + approvalIf + `) *)?(?:` + approvalMissing + ` *(?:` + approvalReceipt + ` *)?` + approvalOutcome +
			`|` + approvalUnconfirmed + `) *(?:[之以]?前 *)?` +
			`|(?:在 *)?` + approvalSignal + approvalTopicOpt + ` *[之以]?前 *)`), func(action string) bool {
			return approvalNoWriteAction(action) || workspaceWriteDenial.matches(action)
		}, false, false},
		{regexp.MustCompile(approvalIntro + `(?:` + approvalSignal + `|(?:我|人工)? *` + approvalResult + `)`), approvalWriteAction, true, true},
	}
)

type writeIntent int

const (
	writeUnspecified writeIntent = iota
	writeRequested
	writeProhibited
	writeUnclear
)

type writeOrder int

const (
	unorderedWrite writeOrder = iota
	openingWrite
	relativeWrite
)

func writeOrderAtHead(text string) writeOrder {
	order := leadingWriteOrder.FindStringSubmatchIndex(text)
	if order == nil {
		return unorderedWrite
	}
	if order[2] >= 0 {
		return openingWrite
	}
	return relativeWrite
}

type approvalEffect int

const (
	noApprovalEffect approvalEffect = iota
	approvalConditional
	approvalBlocksWrite
)

func WorkspaceWriteRequested(sources []string, constraints ...string) bool {
	requested := false
	for _, source := range sources {
		switch workspaceWriteIntent(source, writeSource) {
		case writeProhibited, writeUnclear:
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
	return workspaceWriteIntent(text, writeConstraint) == writeProhibited
}

type writeContext int

const (
	writeSource writeContext = iota
	writeConstraint
	writeParenthetical
)

type writeText struct {
	outside string
	groups  []writeGroup
}

type writeGroup struct {
	start, end int
	offset     int
	body       writeText
}

type writeClause struct {
	start, end  int
	plain       string
	joinedCount int
}

type writeClauses []writeClause

func writeStatementClauses(statement string) writeClauses {
	spans := writeClauseSpan.FindAllStringIndex(statement, -1)
	clauses := make(writeClauses, len(spans))
	end := len(clauses)
	for i := len(clauses) - 1; i >= 0; i-- {
		start, stop := spans[i][0], spans[i][1]
		plain := withoutExplanations(statement[start:stop])
		clauses[i] = writeClause{start: start, end: stop, plain: plain, joinedCount: end - i}
		if !workJoinLead.MatchString(plain) {
			end = i
		}
	}
	return clauses
}

func (clauses writeClauses) first() string {
	if len(clauses) == 0 {
		return ""
	}
	return clauses[0].plain
}

func (clauses writeClauses) coordinated() (writeClauses, string) {
	if len(clauses) == 0 {
		return nil, ""
	}
	end := clauses[0].joinedCount
	return clauses[:end], clauses[end:].first()
}

func (clauses writeClauses) actionText() string {
	if len(clauses) < 2 {
		return clauses.first()
	}
	var text strings.Builder
	for i, clause := range clauses {
		if i > 0 {
			text.WriteByte(' ')
		}
		text.WriteString(clause.plain)
	}
	return text.String()
}

func workspaceWriteIntent(text string, context writeContext) writeIntent {
	return groupWriteText(textOutsideQuotes(tokenizeWriteFiles(text), true)).intent(context)
}

func (input writeText) intent(context writeContext) writeIntent {
	var markedConstraint bool
	for {
		body, mode := constraintBody(strings.TrimSpace(input.outside))
		markedConstraint = mode != NotConstraint
		if (context == writeSource && !markedConstraint) || len(input.groups) != 1 ||
			strings.TrimRightFunc(strings.TrimSpace(body), func(r rune) bool {
				return unicode.IsSpace(r) || strings.ContainsRune("。.!！；;", r)
			}) != emptyExplanation {
			break
		}
		if context == writeSource {
			context = writeConstraint
		}
		input = input.groups[0].body
	}

	groups := input.groups
	takeGroupsBefore := func(end int) []writeGroup {
		i := 0
		for i < len(groups) && groups[i].offset < end {
			i++
		}
		taken := groups[:i]
		groups = groups[i:]
		return taken
	}
	intent := writeUnspecified
	activeRequest, sawRequest, inExample := false, false, false
	previousDirective := false
	for _, span := range intentStatement.FindAllStringIndex(input.outside, -1) {
		statement := strings.TrimLeftFunc(input.outside[span[0]:span[1]], unicode.IsSpace)
		offset := span[1] - len(statement)
		statement, question := beforeQuestion(strings.TrimRightFunc(statement, unicode.IsSpace))
		if question {
			previousDirective = false
		}
		if question && statement == "" {
			activeRequest = false
			continue
		}
		clauses := writeStatementClauses(statement)
		started, conditional := false, false
		var readExcluded bool
		for i, segment := range clauses {
			start, end := offset+segment.start, offset+segment.end
			followup := clauses[i+1:]
			next := followup.first()
			takeGroupsBefore(start)
			nested := takeGroupsBefore(end)
			clause := strings.TrimSpace(input.outside[start:end])
			plain := segment.plain
			linkedDirective := false
			if previousDirective {
				if join := leadingConjunction.FindStringIndex(clause); join != nil {
					clause = clause[join[1]:]
					plain = withoutExplanations(clause)
					linkedDirective = true
				}
			}
			if !started && plain != "" {
				activeRequest, started = false, true
			}
			body, mode := constraintBody(plain)
			body = strings.TrimSpace(body)
			head := conditionalHead(body)
			if context == writeParenthetical && parentheticalExample.MatchString(restrictionBody(body)) {
				inExample = true
				continue
			}
			if inExample {
				if i != 0 || !currentWriteScope.MatchString(head) {
					continue
				}
				inExample = false
			}
			if question && conditionalClause.MatchString(head) {
				if workspaceWriteApproval(head, followup, readExcluded) == approvalBlocksWrite {
					return writeProhibited
				}
				break
			}
			if report := reportedSpeech.FindStringIndex(body); report != nil {
				activeRequest = false
				previousDirective = false
				speech := strings.TrimSpace(body[report[1]:])
				if speech == "" {
					speech = next
				}
				if speech != "\ufffc" && speech != inlineFileToken && speech != inlineBareNameToken {
					break
				}
				continue
			}
			parts := restrictionClauses(body, func(fragment string) bool {
				return workspaceWriteDenial.matches(fragment) || workspaceWriteApproval(fragment, nil, false) != noApprovalEffect
			})
			conditionAt := -1
			for j, part := range parts {
				singleClause := len(parts) == 1 || j > 0
				if singleClause && !conditional && conditionAt == -1 {
					limitHead := conditionalHead(part)
					approval := workspaceWriteApproval(limitHead, followup, readExcluded)
					if approval == approvalBlocksWrite {
						return writeProhibited
					}
					if approval == approvalConditional || conditionalClause.MatchString(limitHead) {
						conditionAt = j
						if len(parts) > 1 {
							conditionAt--
						}
					}
					readExcluded = readExcluded || workspaceReadLimited(limitHead, next, singleClause && conditionAt == -1)
				}
				if workspaceWriteLimited(restrictionBody(part), next, singleClause && !conditional && conditionAt == -1) {
					return writeProhibited
				}
			}
			if !question && conditionAt == 0 {
				conditional, activeRequest, previousDirective = true, false, false
			}
			order := writeOrderAtHead(clause)
			sequenced := order != unorderedWrite
			ordered := i == 0 && order == openingWrite || sequenced && previousDirective
			currentDirective := !conditional && (workRequestAt(clause, ordered) || startDirective.MatchString(plain))
			activeRequest = activeRequest || currentDirective
			match := writeDirective.FindStringSubmatch(clause)
			if match != nil {
				directive, objective, requester, sample, file := match[0], match[1], match[2], match[3], match[4]
				complement := withoutExplanations(clause[len(directive):])
				explicit := objective != "" || requester != ""
				directed := ordered || (!leadingWriteTime.MatchString(clause) && (linkedDirective || i > 0 && previousDirective))
				if writeComplement.MatchString(complement) || !explicit &&
					(sequenced && !ordered || !completeBareWrite(complement, directed)) {
					activeRequest, currentDirective = false, false
				} else if !conditional && (i == 0 || explicit || ordered || (previousDirective && !strings.HasPrefix(complement, "的"))) {
					if !question && context == writeSource && (sample == "" || file != "") {
						intent = writeRequested
					}
					activeRequest = true
					currentDirective = true
				}
			}
			if !question && conditionAt > 0 {
				conditional = true
				activeRequest = false
				currentDirective = false
			}
			sawRequest = sawRequest || activeRequest
			if context != writeSource || markedConstraint || mode != NotConstraint || activeRequest {
				prefix := start
				for _, group := range nested {
					if plain != "" && strings.TrimSpace(input.outside[prefix:group.offset]) == "" {
						prefix = group.offset + len(emptyExplanation)
						continue
					}
					if group.body.intent(writeParenthetical) == writeProhibited {
						return writeProhibited
					}
				}
			}
			if plain != "" {
				previousDirective = !question && currentDirective
			}
		}
	}
	if context == writeSource && sawRequest && strings.ContainsAny(withoutExplanations(input.outside), "()（）") {
		return writeUnclear
	}
	return intent
}

func tokenizeWriteFiles(text string) string {
	var tokenized strings.Builder
	var written int
	for at := 0; at < len(text); {
		span := writeQuote.FindStringSubmatchIndex(text[at:])
		if span == nil {
			break
		}
		start, end := at+span[0], at+span[1]
		at = end
		if span[2] < 0 {
			continue
		}
		opener, width := utf8.DecodeRuneInString(text[start:end])
		replacement := inlineFileToken
		if opener == '`' {
			close, closeEnd := matchingBackticks(text, start, end)
			if close < 0 {
				continue
			}
			at = closeEnd
			file := text[end:close]
			if end-start != 1 || (!quotedWriteFile.MatchString(file) && !bareBacktickFile.MatchString(file)) {
				replacement = "\ufffc"
			} else if !strings.ContainsAny(file, "./") {
				replacement = inlineBareNameToken
			}
		} else {
			_, closingWidth := utf8.DecodeLastRuneInString(text[start:end])
			if !quotedWriteFile.MatchString(text[start+width : end-closingWidth]) {
				continue
			}
		}
		tokenized.WriteString(text[written:start])
		tokenized.WriteString(replacement)
		written = at
	}
	if written == 0 {
		return text
	}
	tokenized.WriteString(text[written:])
	return tokenized.String()
}

func matchingBackticks(text string, start, end int) (int, int) {
	width := end - start
	fenced := false
	if width >= 3 {
		before := text[strings.LastIndexByte(text[:start], '\n')+1 : start]
		info, _, _ := strings.Cut(text[end:], "\n")
		fenced = strings.TrimSpace(before) == "" && !strings.ContainsRune(info, '`')
	}
	for at := end; ; {
		next := strings.IndexByte(text[at:], '`')
		if next < 0 {
			if fenced {
				return len(text), len(text)
			}
			return -1, -1
		}
		close := at + next
		at = len(text) - len(strings.TrimLeft(text[close:], "`"))
		if !fenced && at-close == width {
			return close, at
		}
		if fenced && at-close >= width {
			before := text[strings.LastIndexByte(text[:close], '\n')+1 : close]
			after, _, _ := strings.Cut(text[at:], "\n")
			if strings.TrimSpace(before) == "" && strings.TrimSpace(after) == "" {
				return close, at
			}
		}
	}
}

const emptyExplanation = "()"

func directiveText(text string, asciiSingleQuotes bool) string {
	return maskExplanations(textOutsideQuotes(text, asciiSingleQuotes))
}

func groupWriteText(text string) writeText {
	var roots, pending []writeGroup
	scanParentheses(text, func(start, end int, outer bool) {
		i := len(pending)
		for i > 0 && pending[i-1].start > start {
			i--
		}
		_, openingWidth := utf8.DecodeRuneInString(text[start:])
		_, closingWidth := utf8.DecodeLastRuneInString(text[:end])
		body := maskWriteText(text, start+openingWidth, end-closingWidth, slices.Clone(pending[i:]))
		pending = pending[:i]
		group := writeGroup{start: start, end: end, body: body}
		if outer {
			roots = append(roots, group)
		} else {
			pending = append(pending, group)
		}
	})
	return maskWriteText(text, 0, len(text), roots)
}

func maskWriteText(text string, start, end int, groups []writeGroup) writeText {
	if len(groups) == 0 {
		return writeText{outside: text[start:end]}
	}
	var outside strings.Builder
	for i, group := range groups {
		outside.WriteString(text[start:group.start])
		groups[i].offset = outside.Len()
		outside.WriteString(emptyExplanation)
		start = group.end
	}
	outside.WriteString(text[start:end])
	return writeText{outside: outside.String(), groups: groups}
}

func maskExplanations(text string) string {
	var outside strings.Builder
	var written int
	scanParentheses(text, func(start, end int, outer bool) {
		if outer {
			outside.WriteString(text[written:start])
			outside.WriteString(emptyExplanation)
			written = end
		}
	})
	if written == 0 {
		return text
	}
	outside.WriteString(text[written:])
	return outside.String()
}

func scanParentheses(text string, visit func(start, end int, outer bool)) {
	type opening struct {
		start int
		close rune
	}
	var stack []opening
	for i, r := range text {
		switch r {
		case '(', '（':
			close := ')'
			if r == '（' {
				close = '）'
			}
			stack = append(stack, opening{i, close})
		case ')', '）':
			if len(stack) == 0 {
				continue
			}
			last := len(stack) - 1
			open := stack[last]
			if open.close != r {
				stack = stack[:0]
				continue
			}
			stack = stack[:last]
			visit(open.start, i+utf8.RuneLen(r), last == 0)
		}
	}
}

func withoutExplanations(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, emptyExplanation, " "))
}

func conditionalHead(body string) string {
	return restrictionBody(strings.TrimSpace(leadingContrast.ReplaceAllString(body, "")))
}

func workspaceWriteLimited(clause, next string, allowFragment bool) bool {
	if hold := writeHold.FindStringSubmatch(clause); hold != nil {
		if attributeComplement.MatchString(hold[1] + hold[3]) {
			return false
		}
	} else if !allowFragment || !workspaceWriteDenial.matches(clause) {
		return false
	}
	return !historicalDirectoryLimit(clause, next)
}

func workActions(text string) []string {
	var actions []string
	start := 0
	tokens := workActionToken.FindAllStringSubmatchIndex(text, -1)
	for i, token := range tokens {
		if token[2] < 0 {
			if strings.TrimSpace(text[start:token[0]]) == "" {
				if join := workJoinWithinName(text[token[0]:token[1]]); join != nil {
					actions = append(actions, strings.TrimSpace(text[start:token[0]+join[0]]))
					start = token[0] + join[1]
				}
			}
			continue
		}
		if i+1 < len(tokens) && tokens[i+1][0] == token[1] && tokens[i+1][2] < 0 {
			separator := strings.TrimSpace(text[token[0]:token[1]])
			if !verbJoin.MatchString(separator) || !completeActionsAroundJoin(text[start:token[0]], text[token[1]:tokens[i+1][1]]) {
				continue
			}
		} else if !workActionHead.MatchString(text[token[1]:]) {
			continue
		}
		actions = append(actions, strings.TrimSpace(text[start:token[0]]))
		start = token[1]
	}
	return append(actions, strings.TrimSpace(text[start:]))
}

func workJoinWithinName(text string) []int {
	if !workActionHead.MatchString(text) && !leadingConjunction.MatchString(text) {
		return nil
	}
	for _, join := range slices.Backward(fusedWorkJoin.FindAllStringIndex(text, -1)) {
		first := text[:join[0]]
		if completeActionsAroundJoin(first, text[join[1]:]) && !strings.ContainsRune(first, '/') {
			return join
		}
	}
	return nil
}

func completeActionsAroundJoin(first, next string) bool {
	if !singleApprovalWriteAction(next) {
		return false
	}
	first = strings.TrimSpace(first)
	return first == "" || singleApprovalWriteAction(first) || workCompanion.MatchString(first) || workExecution.MatchString(first)
}

func completeBareWrite(complement string, directed bool) bool {
	if !directed {
		return closedWriteTail.MatchString(complement)
	}
	if directedWriteTail.MatchString(complement) {
		return true
	}
	actions := workActions(complement)
	if len(actions) < 2 || !directedWriteTail.MatchString(actions[0]) {
		return false
	}
	for _, action := range actions[1:] {
		if !completeWriteAction(action, directedWriteTail) && !directedWorkCompanion.MatchString(action) {
			return false
		}
	}
	return true
}

func approvalWriteAction(action string) bool {
	return slices.ContainsFunc(workActions(action), singleApprovalWriteAction)
}

func singleApprovalWriteAction(action string) bool {
	return completeWriteAction(action, bareWriteTail)
}

func completeWriteAction(action string, tail *regexp.Regexp) bool {
	action = strings.TrimSpace(action)
	if approvalWrite.MatchString(action) {
		return true
	}
	span := approvalWriteSpan.FindStringIndex(action)
	if span == nil {
		return false
	}
	suffix := strings.TrimSpace(action[span[1]:])
	return tail.MatchString(suffix) && !writeComplement.MatchString(suffix)
}

func approvalNoWriteAction(action string) bool {
	prefix := approvalDenial.FindStringIndex(action)
	return prefix != nil && approvalWriteAction(action[prefix[1]:])
}

func inactiveApproval(text string) bool {
	return liftedLimit.MatchString(text) || approvalCompleted.MatchString(text)
}

func currentApprovalScope(clause, prefix string) bool {
	rule := approvalRuleName.ReplaceAllString(prefix, "")
	return !conditionalClause.MatchString(prefix) && !parentheticalExample.MatchString(clause) &&
		!pastLimitIntroduction.MatchString(clause) && !discussedLimit.MatchString(clause) &&
		(!pastLimitTime.MatchString(prefix) || currentLimitTime.MatchString(prefix)) &&
		!questionedLimit.MatchString(prefix) && !approvalInquiry.MatchString(prefix) &&
		!inactiveApproval(rule)
}

func approvalActionScope(action string, requiresAfter bool) (string, bool) {
	if !requiresAfter && (approvalWriteAction(action) || approvalNoWriteAction(action) || approvalThen.MatchString(action)) {
		return action, false
	}
	const maxApprovalObjectRunes = 24
	for _, boundary := range approvalActionLink.FindAllStringSubmatchIndex(action, maxApprovalObjectRunes+1) {
		if utf8.RuneCountInString(action[:boundary[0]]) > maxApprovalObjectRunes {
			break
		}
		if requiresAfter && boundary[2] < 0 {
			continue
		}
		tail := strings.TrimSpace(action[boundary[1]:])
		if tail == "" || approvalThen.MatchString(tail) || approvalDenial.MatchString(tail) ||
			approvalOtherAction.MatchString(tail) || singleApprovalWriteAction(workActions(tail)[0]) {
			return tail, true
		}
	}
	if approvalTopicOnly.MatchString(action) {
		action = ""
	}
	return action, false
}

func workspaceWriteApproval(clause string, followup writeClauses, requireAction bool) approvalEffect {
	clause = strings.TrimSpace(strings.TrimRight(clause, ".!！"))
	next := followup.first()
	if historicalDirectoryLimit(clause, next) {
		return noApprovalEffect
	}
	joined, following := followup.coordinated()
	ordered := clause
	if strings.HasSuffix(clause, "前") && !pastApproval.MatchString(conditionalHead(following)) {
		ordered += " " + next
	}
	if match := writeBeforeApproval.FindStringIndex(ordered); match != nil {
		action := strings.TrimSpace(ordered[:match[0]])
		if currentApprovalScope(clause, action) && approvalWriteAction(action) {
			return approvalBlocksWrite
		}
	}
	firstMatch := len(clause)
	effect := noApprovalEffect
	for _, gate := range approvalGates {
		match := gate.condition.FindStringIndex(clause)
		if match == nil || match[0] >= firstMatch {
			continue
		}
		action, linked := approvalActionScope(strings.TrimSpace(clause[match[1]:]), gate.requiresAfter)
		if gate.requiresAfter && !linked {
			continue
		}
		firstMatch = match[0]
		prefix := strings.TrimSpace(clause[:match[0]])
		cue := clause[match[0]:match[1]]
		explicitAuthority := approvalAuthority.MatchString(cue)
		needInScope := prefix + approvalNeedStart.FindString(cue)
		if !currentApprovalScope(clause, prefix) || inactiveApproval(needInScope) || prefix != "" && !explicitAuthority {
			effect = noApprovalEffect
			continue
		}
		if action == "" || workJoinLead.MatchString(next) {
			continued := joined.actionText()
			if action != "" || !gate.implicitAction || linked || approvalThen.MatchString(next) || gate.actionMatches(continued) {
				if pastApproval.MatchString(conditionalHead(following)) {
					effect = noApprovalEffect
					continue
				}
				if action == "" {
					action = continued
				} else {
					action += " " + continued
				}
			}
		}
		effect = approvalConditional
		bareHold := action == "" && gate.implicitAction && !requireAction &&
			!strings.HasSuffix(prefix, "前") && (!approvalOtherAction.MatchString(prefix) || approvalWriteAction(prefix))
		if gate.actionMatches(action) || bareHold {
			effect = approvalBlocksWrite
		}
	}
	return effect
}
