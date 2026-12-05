package platform

import (
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type routedDirectory struct {
	grantID      domain.ID
	nodeID       domain.ExecutionNodeID
	path         string
	key          string
	projectBound bool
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
		if grant.ProjectID != scope.ProjectID || grant.ChannelID != scope.ChannelID || grant.NodeID != project.NodeID ||
			grant.Status != domain.GrantActive || grant.ResolvedRoot == "" || grant.ResourceKey == "" {
			return target, "该目录授权在当前频道不可用", nil
		}
		target = routedDirectory{grantID: grant.ID, nodeID: grant.NodeID, path: grant.ResolvedRoot, key: grant.ResourceKey}
	}
	if work.Target == routeproposal.CurrentProjectRoot {
		if project.RootPath == "" {
			return target, "当前项目未设置目录，请确认本次工作的具体目录", nil
		}
		target = routedDirectory{nodeID: project.NodeID, path: project.RootPath}
	}
	root, err := resolveExecutionRoot(r, target.nodeID, target.path)
	if err != nil || root.Path != target.path || (target.key != "" && target.key != root.ResourceKey) {
		return routedDirectory{}, "目录不存在或物理身份已变化，请重新确认", nil
	}
	target.key = root.ResourceKey
	target.projectBound = project.RootPath != "" && containsPath(project.RootPath, target.path)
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

func taskRouteTitle(text string) string {
	title := []rune(strings.Join(strings.Fields(text), " "))
	return string(title[:min(len(title), 72)])
}

func routedWork(r domain.Reader, source domain.Message) (routeproposal.Proposal, domain.Message, string, error) {
	route, found, err := messageRouteProposal(r, source)
	if err != nil {
		return routeproposal.Proposal{}, domain.Message{}, "", err
	}
	if !found {
		return routeproposal.Proposal{}, domain.Message{}, "", nil
	}
	if route.Intent != routeproposal.BeginWork {
		return route, domain.Message{}, "", nil
	}
	prior, err := routedObjective(r, source, route.ObjectiveMessageID)
	if err != nil || prior.ID == "" {
		return route, prior, "", err
	}
	earlier, typed, err := messageRouteProposal(r, prior)
	if err != nil {
		return route, prior, "", err
	}
	if !typed || earlier.Intent != routeproposal.RequestWork {
		if route.Workspace.Need != routeproposal.NoWorkspaceNeed {
			return route, prior, "原始目标缺少当前目录授权所需的结构化证据，请重新确认该请求", nil
		}
		return route, prior, "", nil
	}
	if route.Workspace.Need == routeproposal.NoWorkspaceNeed && route.Workspace.Limit == routeproposal.Unchanged {
		route.Workspace = earlier.Workspace
	}
	write := route.Workspace.Need == routeproposal.WorkspaceWrite
	if write || route.Workspace.Need == routeproposal.WorkspaceRead {
		return route, prior, directoryLimitReason(workDirectoryLimit(earlier.Workspace.Limit), write, "原始目标"), nil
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
			p, found, err := messageRouteProposal(r, original)
			if err != nil {
				return domain.Message{}, err
			}
			if found && p.Intent == routeproposal.RequestWork {
				return original, nil
			}
		}
	}
	goal, _, err := effectiveWork(r, source.Scope, domain.Task{}, true)
	if err != nil || goal.Sequence >= source.Sequence {
		return domain.Message{}, err
	}
	return goal, nil
}

func checkedRouteDirectory(r domain.Reader, scope domain.Scope, source domain.Message, write bool) (routedDirectory, error) {
	if source.Scope != scope || source.EffectiveThreadID != scope.ThreadID || source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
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
		if fact.TaskRevision != task.Revision || fact.Kind != domain.ThreadConstraint {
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
		correction, err := r.MessageRouteCorrectionRevision(scope, source.ID)
		if err != nil {
			return "", err
		}
		if correction != 0 || source.Scope != scope || source.EffectiveThreadID != scope.ThreadID {
			return subject + "的原始消息归属已变化，请重新确认目录限制", nil
		}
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
		return "当前任务版本缺少执行话题内已确认的约束", nil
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

func beginsApprovedTopicWork(r domain.Reader, p domain.Policy, source domain.Message, objective domain.ID, op domain.PolicyOperation) (bool, error) {
	answer, err := r.TopicGrantAnswer(source.Scope, p.Revision, op)
	if errors.Is(err, domain.NotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	original, err := authoritySourceCurrent(r, source.Scope, answer)
	if errors.Is(err, domain.PreconditionFailed) {
		return false, nil
	}
	if err != nil || original.ID != objective || original.Scope != source.Scope || original.Sequence >= source.Sequence ||
		original.SourceKind != domain.SourceUser || original.SenderID != domain.LocalUser {
		return false, err
	}
	blocked, err := r.InvestigationSourceBlocked(source.Scope, source.ID, original)
	return err == nil && !blocked, err
}

func continueAuthorizedChatTask(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID, route routeproposal.Proposal) (*domain.Task, error) {
	tasks, err := tx.ThreadTasks(source.Scope)
	if err != nil {
		return nil, err
	}
	var match *domain.TaskDetails
	for _, item := range tasks {
		if item.Status != domain.TaskOpen || (len(recipients) != 0 && !slices.Contains(recipients, item.AssigneeMemberID)) {
			continue
		}
		task, err := tx.Task(source.Scope, item.ID)
		if err != nil {
			return nil, err
		}
		m := task.Mandate
		assignment := task.Assignment
		if m == nil || assignment == nil || m.Scope != source.Scope || assignment.Status != domain.AssignmentActive ||
			assignment.MandateID != m.ID || assignment.MemberID != m.AssigneeMemberID {
			continue
		}
		origin, err := authoritySourceCurrent(tx, m.Scope, m.OriginMessageID)
		if errors.Is(err, domain.PreconditionFailed) {
			continue
		}
		if err != nil {
			return nil, err
		}
		objectiveMatches := true
		for _, anchor := range []domain.ID{source.ReplyToMessageID, route.ObjectiveMessageID} {
			if anchor == "" || anchor == origin.ID || anchor == m.OriginMessageID {
				continue
			}
			objectiveMatches, err = matchesRecordedTaskObjective(tx, source, origin, anchor)
			if err != nil {
				return nil, err
			}
			if !objectiveMatches {
				break
			}
		}
		if !objectiveMatches {
			continue
		}
		_, err = taskAuthority(tx, source.Scope, task)
		if errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.Forbidden) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if origin.ID != "" {
			blocked, err := tx.InvestigationSourceBlocked(source.Scope, source.ID, origin)
			if err != nil {
				return nil, err
			}
			if blocked {
				continue
			}
		}
		allowed, err := preservesTaskDirectory(tx, task, source.Scope, route.Workspace)
		if err != nil {
			return nil, err
		}
		if !allowed {
			continue
		}
		if match != nil {
			return nil, nil
		}
		match = &task
	}
	if match == nil {
		return nil, nil
	}
	_, err = addWorkInput(tx, events, source.Scope, match.ID, domain.WorkInput{Content: source.Content}, source)
	return &match.Task, err
}

func matchesRecordedTaskObjective(r domain.Reader, source, origin domain.Message, objective domain.ID) (bool, error) {
	recorded, err := r.TaskTextSources(origin.Scope, origin.ID)
	if errors.Is(err, domain.NotFound) {
		return false, nil
	}
	if err != nil || recorded.ObjectiveMessageID != objective {
		return false, err
	}
	_, revision, err := currentTaskTextSource(r, source, objective)
	if errors.Is(err, domain.PreconditionFailed) {
		return false, nil
	}
	return err == nil && revision == recorded.ObjectiveRevision, err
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
	if err := checkDirectoryRequestGrants(r, scope, origin, task.WorkspaceWrite, pinned); err != nil {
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
	if !task.WorkspaceWrite && !readPreparationAllowed(p) && !matchesTopicGrant(p.TopicRead, member, grants) {
		return nil, directoryPrecondition("当前策略未允许新负责人读取原任务目录")
	}
	return grants, nil
}
