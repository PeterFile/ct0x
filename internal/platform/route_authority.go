package platform

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type routedDirectory struct {
	grantID      domain.ID
	nodeID       domain.ExecutionNodeID
	path         string
	key          string
	projectBound bool
	projectRoot  bool
}

func (target routedDirectory) matches(grant domain.WorkspaceGrant) bool {
	return target.key != "" && (target.grantID == "" || target.grantID == grant.ID) &&
		target.nodeID == grant.NodeID && target.path == grant.ResolvedRoot && target.key == grant.ResourceKey
}

func directoryTarget(r domain.Reader, scope domain.Scope, work routeproposal.Workspace) (routedDirectory, string, error) {
	switch work.Target {
	case routeproposal.CurrentProjectRoot, routeproposal.CandidateRoot:
	case routeproposal.OutsideRoot:
		return routedDirectory{}, "请求涉及当前项目范围之外的目录，请在对应项目发起", nil
	default:
		return routedDirectory{}, "请确认本次工作的具体目录", nil
	}
	project, err := r.Project(scope.ProjectID)
	if err != nil {
		return routedDirectory{}, "", err
	}
	if project.NodeID == "" {
		return routedDirectory{}, "当前项目目录所在的执行节点不可用", nil
	}
	var target routedDirectory
	if work.Target == routeproposal.CandidateRoot {
		if work.RootID == "" {
			return target, "请确认本次工作的具体目录", nil
		}
		grant, err := r.Grant(scope, work.RootID)
		if errors.Is(err, domain.NotFound) {
			return target, "该目录授权在当前频道不可用", nil
		}
		if err != nil {
			return target, "", err
		}
		if grant.TaskOnly || grant.ProjectID != scope.ProjectID || grant.ChannelID != scope.ChannelID || grant.NodeID != project.NodeID ||
			grant.Status != domain.GrantActive || grant.ResolvedRoot == "" || grant.ResourceKey == "" {
			return target, "该目录授权在当前频道不可用", nil
		}
		target = routedDirectory{grantID: grant.ID, nodeID: grant.NodeID, path: grant.ResolvedRoot, key: grant.ResourceKey}
	}
	if work.Target == routeproposal.CurrentProjectRoot {
		if project.RootPath == "" {
			return target, "当前项目没有文件夹，可以继续讨论。需要读取或修改文件时，请从对应文件夹打开项目。", nil
		}
		target = routedDirectory{nodeID: project.NodeID, path: project.RootPath}
	}
	root, err := resolveExecutionRoot(r, target.nodeID, target.path)
	if err != nil || root.Path != target.path || (target.key != "" && target.key != root.ResourceKey) {
		return routedDirectory{}, "目录不存在或物理身份已变化，请重新确认", nil
	}
	target.key = root.ResourceKey
	target.projectBound = project.RootPath != "" && containsPath(project.RootPath, target.path)
	target.projectRoot = project.RootPath != "" && target.path == project.RootPath
	return target, "", nil
}

func workDirectoryLimit(limit routeproposal.DirectoryLimit) domain.WorkDirectoryLimit {
	switch limit {
	case routeproposal.ReadOnly:
		return domain.WorkReadOnly
	case routeproposal.NoAccess:
		return domain.WorkNoDirectory
	default:
		return domain.WorkDirectoryUnchanged
	}
}

func directoryLimitReason(limit domain.WorkDirectoryLimit, write bool, subject string) string {
	switch {
	case limit == domain.WorkNoDirectory:
		return subject + "不允许访问工作区"
	case write && limit == domain.WorkReadOnly:
		return subject + "不允许修改工作区"
	default:
		return ""
	}
}

func stricterDirectoryLimit(a, b domain.WorkDirectoryLimit) domain.WorkDirectoryLimit {
	switch {
	case a == domain.WorkNoDirectory || b == domain.WorkNoDirectory:
		return domain.WorkNoDirectory
	case a == domain.WorkReadOnly || b == domain.WorkReadOnly:
		return domain.WorkReadOnly
	default:
		return domain.WorkDirectoryUnchanged
	}
}

var directoryQuotes = regexp.MustCompile("“[^”\\n]*”|‘[^’\\n]*’|「[^」\\n]*」|『[^』\\n]*』|\"[^\"\\n]*\"|'[^'\\n]*'|`[^`\\n]*`")
var directoryReadDenial = regexp.MustCompile(`(不要|不许|禁止|不准|请勿|不得|暂不)(访问|读取|打开|读)((任何|所有|任意)?文件|工作区|本地目录|目录)|` +
	`(只|仅)(引用|依据|使用|根据)(现有的)?(群消息|频道消息)|(?i:\b(do not|don't) (read|access|open) (the |any )?(workspace|repository|files)\b)`)
var directoryWriteDenial = regexp.MustCompile(`(不要|不许|禁止|不准|请勿|不得|暂不)(写入(文件|工作区|目录)?|写回文件|保存文件|修改((任何|所有|任意)?文件|工作区|目录))|` +
	`(文件|工作区|目录)[^，,]{0,16}(不许|禁止|不得)(更改|修改|写入|写回|保存)`)
var directoryReadOnly = regexp.MustCompile(`只读`)
var directoryReadOnlyInvestigation = regexp.MustCompile(`^(调查|检查|查看|分析|核对|读取)`)
var independentDirectoryWrite = regexp.MustCompile(`(?:^|[，,])\s*((?:(?:请|然后|随后|再|并|现在)\s*)+(?:修改(?:文件|代码|配置)|写入文件|保存文件|写回文件)|(?:修改文件|修改配置)(?:恢复|改为|名(?:称)?|编码|内容))`)

const userApproval = `(我(确认|批准)(方案)?|(收到|得到|获得)我的(批准|确认))`
const directoryChange = `(写入|写回文件|保存文件|修改(文件|代码|工作区|目录))`

var directoryWriteApprovalGate = regexp.MustCompile(`(动手|开工|变更|写入|修改文件)前(必须|须|需要)(先)?(收到|得到|获得)?(我的批准|我确认)|(` +
	`(等|仅在|只有在)?` + userApproval + `(后|之后|以后)|(如果|若)` + userApproval +
	`)\s*[，,]?\s*(才可以|才可|才能|才|再|请)?` + directoryChange)

var ungrantedDirectoryDenial = regexp.MustCompile(`(若|如果)目录没有授权\s*[，,]\s*(请)?(先)?(` +
	directoryReadDenial.String() + "|" + directoryWriteDenial.String() + "|" + directoryReadOnly.String() + ")")

var directorySentences = regexp.MustCompile(`[^。；！!？?;\n]+[？?]?`)
var reportedDirectoryPrefix = regexp.MustCompile(`(旧例|例句|仅举例)\s*[：:]|(上次|昨天|当时|之前|值班人|同事)(说过?|称|提到)\s*[，,：:]|` +
	`^\s*((上次|之前|以往)的(要求|规定|规则|约束)(是|为)|(请)?(解释|说明|讨论|复盘)(为什么|为何)?\s*(以前|之前|上次))`)
var directorySourceBoundary = regexp.MustCompile(reportedDirectoryPrefix.String() + `|(但|不过|[，,])\s*(本轮|本次|这次|现在)`)
var directoryExample = regexp.MustCompile(`[(（]\s*(旧例|例句|仅举例)\s*[。；，：:;,]`)
var currentExampleTail = regexp.MustCompile(`[。；，：:;,！？!?\n]\s*(但(是)?|不过)?\s*(本轮|本次|这次|现在)`)
var publicationCondition = regexp.MustCompile(`(如果|若)(要|需要)?发布(通告|公告)?\s*[，,]`)

func withoutHistoricalDirectoryExamples(text string) string {
	var out strings.Builder
	for {
		example := directoryExample.FindStringIndex(text)
		if example == nil {
			out.WriteString(text)
			return out.String()
		}
		body := text[example[1]:]
		depth := 1
		end := strings.IndexFunc(body, func(r rune) bool {
			switch r {
			case '(', '（':
				depth++
			case ')', '）':
				depth--
			}
			return depth == 0
		})
		if end < 0 {
			out.WriteString(text)
			return out.String()
		}
		out.WriteString(text[:example[0]])
		out.WriteByte(' ')
		if tail := currentExampleTail.FindStringIndex(body[:end]); tail != nil {
			out.WriteString(body[tail[0]:end])
		}
		_, width := utf8.DecodeRuneInString(body[end:])
		text = body[end+width:]
	}
}

func explicitDirectoryLimit(text string) domain.WorkDirectoryLimit {
	limit := domain.WorkDirectoryUnchanged
	unquoted := withoutHistoricalDirectoryExamples(directoryQuotes.ReplaceAllString(text, " "))
	unquoted = ungrantedDirectoryDenial.ReplaceAllString(unquoted, " ")
	investigationReadOnly := false
	for _, sentence := range directoryRequestSentences(unquoted) {
		if currentDirectoryDirective(sentence, directoryReadDenial) {
			return domain.WorkNoDirectory
		}
		if currentDirectoryDirective(sentence, directoryWriteDenial) || currentDirectoryDirective(sentence, directoryWriteApprovalGate) {
			limit = domain.WorkReadOnly
		}
		if investigationReadOnly && hasIndependentDirectoryWrite(sentence) {
			investigationReadOnly = false
		}
		for _, occurrence := range directoryReadOnly.FindAllStringIndex(sentence, -1) {
			if !currentDirectoryMatch(sentence, occurrence[0], occurrence[1]) {
				continue
			}
			rest := sentence[occurrence[1]:]
			if directoryReadOnlyInvestigation.MatchString(rest) {
				investigationReadOnly = !hasIndependentDirectoryWrite(rest)
			} else {
				limit = domain.WorkReadOnly
			}
		}
	}
	if investigationReadOnly {
		return domain.WorkReadOnly
	}
	return limit
}

func directoryRequestSentences(text string) []string {
	sentences := directorySentences.FindAllString(text, -1)
	if !publicationCondition.MatchString(text) {
		return sentences
	}
	localEdit := false
	var independent []string
	for _, sentence := range sentences {
		sentence = strings.TrimSpace(sentence)
		if condition := publicationCondition.FindStringIndex(sentence); condition != nil && condition[0] == 0 {
			tail := sentence[condition[1]:]
			current := currentExampleTail.FindStringIndex(tail)
			if current == nil {
				continue
			}
			sentence = tail[current[0]:]
		}
		if strings.Contains(sentence, "发布") {
			return sentences
		}
		localEdit = localEdit || hasIndependentDirectoryWrite(sentence)
		independent = append(independent, sentence)
	}
	if localEdit {
		return independent
	}
	return sentences
}

func currentDirectoryDirective(sentence string, directive *regexp.Regexp) bool {
	for _, match := range directive.FindAllStringIndex(sentence, -1) {
		if currentDirectoryMatch(sentence, match[0], match[1]) {
			return true
		}
	}
	return false
}

func currentDirectoryMatch(sentence string, start, end int) bool {
	following := strings.TrimSpace(sentence[end:])
	if bare := strings.TrimRight(following, "？?"); bare == "吗" || (bare == "" && following != "") {
		return false
	}
	following = strings.TrimLeft(following, "，, \t")
	if strings.HasPrefix(following, "是上次的要求") || strings.HasPrefix(following, "那是上次的要求") ||
		strings.HasPrefix(following, "是上次的规定") || strings.HasPrefix(following, "是旧例") {
		return false
	}
	boundaries := directorySourceBoundary.FindAllString(sentence[:start], -1)
	return len(boundaries) == 0 || !reportedDirectoryPrefix.MatchString(boundaries[len(boundaries)-1])
}

func hasIndependentDirectoryWrite(sentence string) bool {
	sentence = strings.TrimSpace(sentence)
	if strings.HasSuffix(sentence, "？") || strings.HasSuffix(sentence, "?") {
		return false
	}
	for _, action := range independentDirectoryWrite.FindAllStringSubmatchIndex(sentence, -1) {
		if currentDirectoryMatch(sentence, action[2], action[3]) {
			return true
		}
	}
	return false
}

func taskRouteTitle(text string) string {
	title := []rune(strings.Join(strings.Fields(text), " "))
	return string(title[:min(len(title), 72)])
}

func routedWork(r domain.Reader, source domain.Message) (routeproposal.Proposal, domain.Message, string, error) {
	route, found, err := taskRouteSource(r, source)
	if err != nil {
		return routeproposal.Proposal{}, domain.Message{}, "", err
	}
	if !found {
		return routeproposal.Proposal{}, domain.Message{}, "", nil
	}
	return resolveRoutedWork(r, source, route)
}

func resolveRoutedWork(r domain.Reader, source domain.Message, route routeproposal.Proposal) (routeproposal.Proposal, domain.Message, string, error) {
	var prior domain.Message
	previousLimit := domain.WorkDirectoryUnchanged
	if route.Intent == routeproposal.ContinueTask || route.ObjectiveMessageID != "" {
		var err error
		prior, err = routedObjective(r, source, route.ObjectiveMessageID)
		if err != nil {
			return route, prior, "", err
		}
		if prior.ID != "" {
			previousLimit = explicitDirectoryLimit(prior.Content)
			earlier, typed, err := taskRouteSource(r, prior)
			if err != nil {
				return route, prior, "", err
			}
			if typed && earlier.Intent == routeproposal.NewWork {
				if route.Workspace.Need == routeproposal.NoWorkspaceNeed && route.Workspace.Limit == routeproposal.Unchanged {
					route.Workspace = earlier.Workspace
				}
				previousLimit = stricterDirectoryLimit(previousLimit, workDirectoryLimit(earlier.Workspace.Limit))
			}
		}
	}
	write := route.Workspace.Need == routeproposal.WorkspaceWrite
	if write || route.Workspace.Need == routeproposal.WorkspaceRead {
		if reason := directoryLimitReason(explicitDirectoryLimit(source.Content), write, "本次请求"); reason != "" {
			return route, prior, reason, nil
		}
		return route, prior, directoryLimitReason(previousLimit, write, "原始目标"), nil
	}
	return route, prior, "", nil
}

func routedObjective(r domain.Reader, source domain.Message, proposed domain.ID) (domain.Message, error) {
	recorded, err := r.TaskTextSources(source.Scope, source.ID)
	if err == nil && recorded.ObjectiveMessageID != "" {
		previous, revision, err := currentTaskTextSource(r, source, recorded.ObjectiveMessageID)
		if err == nil && (previous.Sequence >= source.Sequence || (recorded.GoalSummary != "" && revision != recorded.ObjectiveRevision)) {
			return domain.Message{}, taskTextStale
		}
		return previous, err
	}
	if err != nil && !errors.Is(err, domain.NotFound) {
		return domain.Message{}, err
	}
	if proposed != "" {
		previous, _, err := currentTaskTextSource(r, source, proposed)
		if err == nil && previous.Sequence >= source.Sequence {
			return domain.Message{}, taskTextStale
		}
		return previous, err
	}
	if source.ReplyToMessageID != "" {
		original, err := r.Message(source.Scope, source.ReplyToMessageID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return domain.Message{}, err
		}
		if original.Sequence < source.Sequence && original.SenderID == domain.LocalUser && original.SourceKind == domain.SourceUser && original.Scope == source.Scope {
			p, found, err := taskRouteSource(r, original)
			if err != nil {
				return domain.Message{}, err
			}
			if found && p.Intent == routeproposal.NewWork {
				return original, nil
			}
		}
	}
	return domain.Message{}, nil
}

func checkedRouteDirectory(r domain.Reader, scope domain.Scope, source domain.Message, write bool) (routedDirectory, error) {
	if source.Scope != scope || source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
		return routedDirectory{}, domain.PreconditionFailed
	}
	route, _, block, err := routedWork(r, source)
	if err != nil {
		return routedDirectory{}, err
	}
	if route.Intent == "" {
		return routedDirectory{}, directoryPrecondition("原始目录请求缺少结构化证据，请重新确认该请求")
	}
	if block == "" {
		block = directoryLimitReason(workDirectoryLimit(route.Workspace.Limit), write, "原始请求")
	}
	if block != "" {
		return routedDirectory{}, directoryPrecondition(block)
	}
	if (write && route.Workspace.Need != routeproposal.WorkspaceWrite) ||
		(!write && route.Workspace.Need != routeproposal.WorkspaceRead && route.Workspace.Need != routeproposal.WorkspaceWrite) {
		return routedDirectory{}, directoryPrecondition("原始请求未确认所需的目录操作")
	}
	target, block, err := directoryTarget(r, scope, route.Workspace)
	if err != nil {
		return routedDirectory{}, err
	}
	return target, directoryPrecondition(block)
}

func checkDirectoryRequestGrants(r domain.Reader, scope domain.Scope, source domain.Message, write bool, grants []domain.ID) error {
	return checkBoundDirectoryGrants(r, scope, source, write, grants, false)
}

func checkBoundDirectoryGrants(r domain.Reader, scope domain.Scope, source domain.Message, write bool, grants []domain.ID, transferred bool) error {
	if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
		return nil
	}
	target, err := checkedRouteDirectory(r, scope, source, write)
	if err != nil {
		return err
	}
	if len(grants) != 1 {
		return directoryPrecondition("目录授权必须绑定本次请求的确切范围")
	}
	if transferred {
		target.grantID = ""
	}
	grant, err := r.Grant(scope, grants[0])
	if errors.Is(err, domain.NotFound) || (err == nil && (!target.matches(grant) || grant.Status != domain.GrantActive ||
		(write && grant.GrantInput.Scope != domain.ReadWrite))) {
		return directoryPrecondition("目录授权与本次请求的确切范围不一致")
	}
	return err
}

func currentDirectoryConstraint(r domain.Reader, scope domain.Scope, task domain.Task, write bool, subject string) (string, error) {
	facts, err := r.DirectoryConstraintSources(scope, task.ID)
	if err != nil {
		return "", err
	}
	var count int
	for _, fact := range facts {
		if fact.TaskRevision != task.Revision || fact.Kind != domain.FactConstraint {
			continue
		}
		source, err := r.Message(scope, fact.SourceMessageID)
		if errors.Is(err, domain.NotFound) {
			return subject + "的原始消息不在当前范围，请重新确认目录限制", nil
		}
		if err != nil {
			return "", err
		}
		if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
			continue
		}
		count++
		proposal, found, err := messageRouteProposal(r, source)
		if err != nil {
			return "", err
		}
		if found && proposal.Intent == routeproposal.AddConstraint {
			if reason := directoryLimitReason(workDirectoryLimit(proposal.Workspace.Limit), write, subject); reason != "" {
				return reason, nil
			}
			continue
		}
		limit, err := r.WorkInputDirectoryLimit(scope, source.ID)
		if errors.Is(err, domain.NotFound) {
			return subject + "没有可核验的目录限制，请重新确认当前约束", nil
		}
		if err != nil {
			return "", err
		}
		if !validWorkDirectoryLimit(limit) {
			return subject + "的目录限制不可用，请重新确认当前约束", nil
		}
		if reason := directoryLimitReason(limit, write, subject); reason != "" {
			return reason, nil
		}
	}
	if task.Revision > 1 && count == 0 {
		return "当前任务版本缺少已确认的约束", nil
	}
	return "", nil
}

func validWorkDirectoryLimit(limit domain.WorkDirectoryLimit) bool {
	switch limit {
	case domain.WorkDirectoryUnchanged, domain.WorkReadOnly, domain.WorkNoDirectory:
		return true
	default:
		return false
	}
}

func preservesTaskDirectory(r domain.Reader, task domain.TaskDetails, scope domain.Scope, workspace routeproposal.Workspace) (bool, error) {
	grants := task.Mandate.GrantIDs
	if len(grants) == 0 {
		return workspace.Need == routeproposal.NoWorkspaceNeed, nil
	}
	if directoryLimitReason(workDirectoryLimit(workspace.Limit), task.WorkspaceWrite, "本次请求") != "" ||
		(task.WorkspaceWrite && workspace.Need == routeproposal.WorkspaceRead) ||
		(!task.WorkspaceWrite && workspace.Need == routeproposal.WorkspaceWrite) {
		return false, nil
	}
	if workspace.Need == routeproposal.NoWorkspaceNeed {
		return workspace.Target == routeproposal.NoTarget, nil
	}
	target, reason, err := directoryTarget(r, scope, workspace)
	if err != nil || reason != "" || len(grants) != 1 {
		return false, err
	}
	grant, err := r.Grant(scope, grants[0])
	if errors.Is(err, domain.NotFound) {
		return false, nil
	}
	return err == nil && target.matches(grant) && usableGrant(grant, task.Assignment.MemberID, task.WorkspaceWrite), err
}

func handoverDirectoryGrants(r domain.Reader, scope domain.Scope, p domain.Policy, task domain.TaskDetails, member domain.ID) ([]domain.ID, error) {
	if !policyWorkerAllowed(p, member) {
		return nil, domain.Forbidden
	}
	pinned := task.Mandate.GrantIDs
	if len(pinned) == 0 && !task.WorkspaceWrite {
		return []domain.ID{}, nil
	}
	if len(pinned) == 0 || task.Mandate.Scope != scope {
		return nil, directoryPrecondition("无法核验原任务的确切目录授权")
	}
	origin, err := authoritySourceCurrent(r, scope, task.Mandate.OriginMessageID)
	if err != nil {
		return nil, err
	}
	if err := checkBoundDirectoryGrants(r, scope, origin, task.WorkspaceWrite, pinned, task.Mandate.AuthorityGeneration > 1 && task.Mandate.AuthorityKind == domain.ExplicitAuthority); err != nil {
		return nil, err
	}
	available, err := workspaceGrants(r, scope, member, task.WorkspaceWrite)
	if err != nil {
		return nil, err
	}
	grants := make([]domain.ID, 0, len(pinned))
	for _, id := range pinned {
		previous, err := r.Grant(scope, id)
		if errors.Is(err, domain.NotFound) || (err == nil && !usableGrant(previous, task.Mandate.AssigneeMemberID, false)) {
			return nil, directoryPrecondition("原有目录授权已失效，请重新确认")
		}
		if err != nil {
			return nil, err
		}
		var match domain.ID
		for _, grant := range available {
			if grant.NodeID != previous.NodeID || grant.ResourceKey != previous.ResourceKey || grant.ResolvedRoot != previous.ResolvedRoot {
				continue
			}
			if match != "" {
				return nil, directoryPrecondition("新负责人有多条匹配的目录授权，请先确认范围")
			}
			match = grant.ID
		}
		if match == "" {
			return nil, directoryPrecondition("新负责人缺少原任务目录的授权")
		}
		if _, err := checkedGrantRoot(r, previous); err != nil {
			return nil, err
		}
		grants = append(grants, match)
	}
	if task.WorkspaceWrite && !policyWriteAllowed(p, member, grants) {
		return nil, directoryPrecondition("当前策略未允许新负责人写入原任务目录")
	}
	if !task.WorkspaceWrite && !readPreparationAllowed(p) {
		return nil, directoryPrecondition("当前策略未允许新负责人读取原任务目录")
	}
	return grants, nil
}
