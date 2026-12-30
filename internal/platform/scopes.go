package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func (s *Service) CreateProject(ctx context.Context, in domain.ProjectInput, m domain.Mutation) (domain.Project, error) {
	return s.createProjectOn(ctx, s.defaultNode, in, m)
}

func (s *Service) createProjectOn(ctx context.Context, target domain.ExecutionNodeID, in domain.ProjectInput, m domain.Mutation) (domain.Project, error) {
	project, err := s.prepareProject(target, in)
	if err != nil {
		return domain.Project{}, err
	}
	return mutate(ctx, s, "create_project", domain.LocalUser, "workspace", m, func(tx domain.Transaction, events *[]domain.Event) (domain.Project, error) {
		if err := insertProject(tx, events, &project); err != nil {
			return project, err
		}
		if in.CreateDefaultChannel {
			channel, err := s.insertChannel(tx, events, project.ID, domain.ChannelInput{Name: "日常"})
			if err != nil {
				return project, err
			}
			project.DefaultChannelID = channel.ID
		}
		return project, nil
	})
}

func (s *Service) prepareProject(target domain.ExecutionNodeID, in domain.ProjectInput) (domain.Project, error) {
	node, err := s.executionNode(target)
	if err != nil {
		return domain.Project{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return domain.Project{}, domain.Invalid
	}
	var rootKey string
	if in.RootPath != "" {
		root, err := s.resolveProjectDirectory(node, in.RootPath)
		if err == documentOverlap {
			return domain.Project{}, err
		}
		if err != nil {
			return domain.Project{}, domain.Problem{Code: domain.Invalid, Message: "项目目录无法解析"}
		}
		if err := s.validateProjectRoot(node.ID, root.Path); err != nil {
			return domain.Project{}, err
		}
		in.RootPath, rootKey = root.Path, root.ResourceKey
	}
	return domain.Project{ProjectInput: in, RootResourceKey: rootKey, NodeID: node.ID}, nil
}

func insertProject(tx domain.Transaction, events *[]domain.Event, project *domain.Project) error {
	workspace, err := tx.Workspace()
	if err != nil {
		return err
	}
	project.ID, project.WorkspaceID, project.CreatedAt = newID(), workspace.ID, now()
	if err := checkProjectBindings(tx, *project); err != nil {
		return err
	}
	if err := tx.InsertProject(*project); err != nil {
		return err
	}
	emit(events, domain.EventProject, domain.Scope{ProjectID: project.ID}, project.ID)
	return nil
}

func (s *Service) CreateChannel(ctx context.Context, project domain.ID, in domain.ChannelInput, m domain.Mutation) (domain.Channel, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return domain.Channel{}, domain.Invalid
	}
	return mutate(ctx, s, "create_channel", domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Channel, error) {
		if _, err := projectForNewChannel(tx, project); err != nil {
			return domain.Channel{}, err
		}
		return s.insertChannel(tx, events, project, in)
	})
}

func createEmptyChannel(tx domain.Transaction, events *[]domain.Event, project domain.ID, in domain.ChannelInput) (domain.Channel, error) {
	channel := domain.Channel{ID: newID(), ProjectID: project, ChannelInput: in, CreatedAt: now()}
	if err := tx.InsertChannel(channel); err != nil {
		return channel, err
	}
	emit(events, domain.EventChannel, domain.Scope{ProjectID: project, ChannelID: channel.ID}, channel.ID)
	return channel, nil
}

func (s *Service) insertChannel(tx domain.Transaction, events *[]domain.Event, project domain.ID, in domain.ChannelInput) (domain.Channel, error) {
	channel, err := createEmptyChannel(tx, events, project, in)
	if err != nil {
		return channel, err
	}
	scope := domain.Scope{ProjectID: project, ChannelID: channel.ID}
	setup, err := s.channelSetup(tx, scope)
	if err != nil {
		return channel, err
	}
	status := s.channelBotProvider(setup.node)
	if status.ID == "" {
		if s.providersKnown(setup.node) {
			_, err = recordMessage(tx, events, scope, domain.Platform, domain.SourcePlatform, "没有可配置的 Agent，请在工作区设置中检查 Agent 后添加管理员。")
		}
		return channel, err
	}
	input := domain.MemberInput{
		Name: "频道管理员", ProviderID: status.ID, Lifecycle: domain.Permanent,
		Role: "负责频道接话、澄清需求和协调成员。按用户要求增员、邀请队友讨论；明确开工后创建任务、按专长派工，跟进进度、汇总结果并报告阻塞。遵守当前频道授权和用户指定的负责人。",
	}
	member, err := saveMember(tx, scope, "", domain.Platform, input, "", domain.CreatedJoin)
	if err != nil {
		return channel, err
	}
	emit(events, domain.EventMember, scope, member.ID)
	notice := "已创建管理员 Bot「" + member.Name + "」，已加入频道"
	if readyProvider(status) {
		channel.DefaultChatMemberID = member.ID
		if err := tx.SaveChannelMetadata(channel); err != nil {
			return channel, err
		}
	} else {
		notice += "。Agent 尚未就绪，请在工作区设置中检查后再接话"
	}
	_, err = recordMessage(tx, events, scope, member.ID, domain.SourcePlatform, notice)
	return channel, err
}

func (s *Service) channelBotProvider(node *executionNode) domain.ProviderStatus {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	statuses := node.statuses
	if node.ID == s.defaultNode {
		statuses = s.providers
	}
	var best domain.ProviderStatus
	for _, status := range statuses {
		if node.ID == s.defaultNode {
			status = s.localAdmission(status)
		}
		if status.ID == "" || status.Transport == domain.TerminalTransport && !status.PTYAgent {
			continue
		}
		if readyProvider(status) && status.MCPToolRoute {
			return status
		}
		if best.ID == "" || !readyProvider(best) && (readyProvider(status) || best.Install != domain.InstallPresent && status.Install == domain.InstallPresent) {
			best = status
		}
	}
	return best
}

func (s *Service) SaveProfile(ctx context.Context, id domain.ID, in domain.ProfileInput, m domain.Mutation) (domain.AgentProfile, error) {
	if strings.TrimSpace(in.Name) == "" || in.ProviderID == "" || !validMemberTools(in.Tools) {
		return domain.AgentProfile{}, domain.Invalid
	}
	in.AccountPolicy = s.checkAccountSelection(ctx, in.AccountPolicy)
	key := id
	if key == "" {
		key = "workspace"
	}
	return mutate(ctx, s, "save_profile", domain.LocalUser, key, m, func(tx domain.Transaction, events *[]domain.Event) (domain.AgentProfile, error) {
		var profile domain.AgentProfile
		if id == "" {
			w, err := tx.Workspace()
			if err != nil {
				return profile, err
			}
			profile = domain.AgentProfile{ID: newID(), WorkspaceID: w.ID, CreatedAt: now()}
		} else {
			var err error
			profile, err = tx.Profile(id)
			if err != nil {
				return profile, err
			}
			if profile.ArchivedAt != nil {
				return profile, domain.Conflict
			}
		}
		if in.Tools == nil {
			in.Tools = profile.Tools
		}
		assigned, err := resolveAssignment(tx, in.ProviderID, profile.AssignedAccount, in.AccountPolicy)
		if err != nil {
			return profile, err
		}
		profile.AssignedAccount = assigned
		if in.AccountPolicy != nil {
			if err := tx.SaveAccountPolicy("profile", profile.ID, assigned); err != nil {
				return profile, err
			}
		}
		in.AccountPolicy = nil
		profile.ProfileInput = in
		profile.UpdatedAt = now()
		emit(events, domain.EventProfile, domain.Scope{}, profile.ID)
		return profile, tx.SaveProfile(profile)
	})
}

func (s *Service) ArchiveProfile(ctx context.Context, id domain.ID, m domain.Mutation) (domain.AgentProfile, error) {
	return mutate(ctx, s, "archive_profile", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.AgentProfile, error) {
		profile, err := tx.Profile(id)
		if err != nil || profile.ArchivedAt != nil {
			return profile, err
		}
		profile.UpdatedAt = now()
		profile.ArchivedAt = &profile.UpdatedAt
		emit(events, domain.EventProfile, domain.Scope{}, id)
		return profile, tx.SaveProfile(profile)
	})
}

func validMemberTools(tools []domain.ToolName) bool {
	for _, tool := range tools {
		if !tool.Valid() {
			return false
		}
	}
	return true
}

func profileTools(profile domain.AgentProfile) ([]domain.ToolName, bool) {
	tools := slices.DeleteFunc(slices.Clone(profile.Tools), func(t domain.ToolName) bool { return t == domain.ToolCreateSkillDraft })
	return tools, validMemberTools(tools) && (len(tools) != 0 || len(profile.Tools) == 0)
}

func fillProfile(in *domain.MemberInput, profile domain.AgentProfile) error {
	if in.Name == "" {
		in.Name = profile.Name
	}
	if in.Role == "" {
		in.Role = profile.Role
	}
	if in.ProviderID == "" {
		in.ProviderID = profile.ProviderID
	}
	if in.Model == "" && !in.UseRunnerModel && in.ProviderID == profile.ProviderID {
		in.Model = profile.Model
	}
	if in.ThinkingLevel == "" && !in.UseRunnerThinkingLevel && in.ProviderID == profile.ProviderID && in.Model == profile.Model {
		in.ThinkingLevel = profile.ThinkingLevel
	}
	if in.Skills == nil {
		in.Skills = profile.Skills
	}
	if in.Tools == nil {
		tools, usable := profileTools(profile)
		if !usable {
			return domain.Forbidden
		}
		in.Tools = tools
	}
	return nil
}

func saveMember(tx domain.Transaction, scope domain.Scope, id, creator domain.ID, in domain.MemberInput, origin domain.ID, join domain.JoinKind) (domain.Member, error) {
	var member domain.Member
	if !validMemberTools(in.Tools) {
		return member, domain.Invalid
	}
	if id != "" {
		var err error
		member, err = tx.Member(scope, id)
		if err != nil {
			return member, err
		}
		if member.Status != domain.MemberActive {
			return member, domain.Conflict
		}
		if in.BotID != "" && in.BotID != member.BotID {
			return member, domain.Conflict
		}
		in.BotID = member.BotID
		if in.BotID == "" {
			in.ProfileID = member.ProfileID
		}
		if in.Tools == nil && in.BotID == "" {
			in.Tools = member.Tools
		}
		if in.Lifecycle == "" {
			in.Lifecycle = member.Lifecycle
		}
		in.TaskID = member.TaskID
	} else {
		if in.Lifecycle == "" {
			in.Lifecycle = domain.Permanent
		}
		member = domain.Member{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, Status: domain.MemberActive,
			JoinKind: join, CreatorID: creator, OwnerID: domain.LocalUser, OriginMessageID: origin, CreatedAt: now()}
	}
	if in.BotID != "" {
		if creator != domain.LocalUser {
			return member, domain.Forbidden
		}
		if err := configureBotMember(tx, &member, &in); err != nil {
			return member, err
		}
	} else if in.BotOverrides != nil {
		return member, domain.Invalid
	} else if in.ProfileID != "" {
		profile, err := tx.Profile(in.ProfileID)
		if err != nil {
			return member, err
		}
		if profile.ArchivedAt != nil && id == "" {
			return member, domain.Conflict
		}
		if id == "" && in.AccountPolicy == nil && (in.ProviderID == "" || in.ProviderID == profile.ProviderID) {
			member.AssignedAccount = profile.AssignedAccount
		}
		if err := fillProfile(&in, profile); err != nil {
			return member, err
		}
	}
	if strings.TrimSpace(in.Name) == "" || in.ProviderID == "" {
		return member, domain.Invalid
	}
	if strings.TrimSpace(in.Role) == "" {
		in.Role = "频道协作成员"
	}
	if in.TaskID != "" {
		if in.Lifecycle != domain.Temporary {
			return member, domain.Forbidden
		}
		if _, err := tx.Task(scope, in.TaskID); err != nil {
			return member, err
		}
	}
	if in.UseRunnerModel && in.Model != "" || in.UseRunnerThinkingLevel && in.ThinkingLevel != "" {
		return member, domain.Invalid
	}
	in.UseRunnerModel, in.UseRunnerThinkingLevel = false, false
	assigned, err := resolveAssignment(tx, in.ProviderID, member.AssignedAccount, in.AccountPolicy)
	if err != nil {
		return member, err
	}
	if assigned.AccountID != "" {
		project, err := tx.Project(scope.ProjectID)
		if err != nil {
			return member, err
		}
		local, err := tx.DefaultExecutionNode()
		if err != nil {
			return member, err
		}
		if project.NodeID != local {
			return member, domain.Problem{Code: domain.Invalid, Message: "本机账号无法用于其他执行节点"}
		}
	}
	if in.AccountPolicy != nil || id == "" && assigned.AccountID != "" {
		if err := tx.SaveAccountPolicy("member", member.ID, assigned); err != nil {
			return member, err
		}
	}
	member.AssignedAccount = assigned
	in.AccountPolicy = nil
	member.MemberInput = in
	return member, tx.SaveMember(member)
}

func (s *Service) SaveMember(ctx context.Context, scope domain.Scope, id domain.ID, in domain.MemberInput, m domain.Mutation) (domain.Member, error) {
	in.AccountPolicy = s.checkAccountSelection(ctx, in.AccountPolicy)
	return mutateScope(ctx, s, "save_member:"+string(id), domain.LocalUser, scope, m, s.memberChange(scope, id, in))
}

func (s *Service) memberChange(scope domain.Scope, id domain.ID, in domain.MemberInput) command[domain.Member] {
	return func(tx domain.Transaction, events *[]domain.Event) (domain.Member, error) {
		kind := domain.ManualJoin
		if in.ProfileID != "" {
			kind = domain.PresetJoin
		}
		member, err := saveMember(tx, scope, id, domain.LocalUser, in, "", kind)
		if err != nil {
			return member, err
		}
		emit(events, domain.EventMember, scope, member.ID)
		if id == "" {
			if err := recordGroupChange(tx, events, scope, member); err != nil {
				return member, err
			}
		}
		_, err = s.refreshAdministrator(tx, events, scope)
		return member, err
	}
}

func (s *Service) LeaveMember(ctx context.Context, scope domain.Scope, id domain.ID, m domain.Mutation) (domain.Member, error) {
	return mutateScope(ctx, s, "leave_member:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Member, error) {
		member, err := tx.Member(scope, id)
		if err != nil || member.Status == domain.MemberLeft {
			return member, err
		}
		member.Status = domain.MemberLeft
		if err := tx.SaveMember(member); err != nil {
			return member, err
		}
		if _, err := s.refreshAdministrator(tx, events, scope); err != nil {
			return member, err
		}
		if err := recordGroupChange(tx, events, scope, member); err != nil {
			return member, err
		}
		if err := freezeAssignedTasks(tx, events, scope, member); err != nil {
			return member, err
		}
		emit(events, domain.EventMember, scope, id)
		emit(events, domain.EventDecision, domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}, id)
		return member, nil
	})
}

func (s *Service) SavePolicy(ctx context.Context, scope domain.Scope, in domain.PolicyInput, m domain.Mutation) (domain.Policy, error) {
	defaultPolicyLimits(&in)
	return mutateScope(ctx, s, "save_policy", domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Policy, error) {
		var p domain.Policy
		previous, err := policy(tx, scope)
		if err != nil {
			return p, err
		}
		if in.DiscussionBudget == 0 {
			c, err := tx.Channel(scope)
			if err != nil {
				return p, err
			}
			if c.BotGroup {
				in.DiscussionBudget = domain.MaxBotGroupMembers
			}
		}
		p = domain.Policy{ID: newID(), Scope: scope, PolicyInput: in, CreatedAt: now()}
		if p.CoordinatorMemberID != "" && previous.CoordinatorMemberID != "" && p.CoordinatorMemberID != previous.CoordinatorMemberID {
			return p, domain.Problem{Code: domain.Conflict, Message: "默认接话人已由频道管理，请在频道设置中改选"}
		}
		if p.CoordinatorMemberID == "" {
			p.CoordinatorMemberID = previous.CoordinatorMemberID
		}
		if p.CoordinatorMemberID != "" {
			c, err := tx.Channel(scope)
			if err != nil {
				return p, err
			}
			if previous.CoordinatorMemberID == "" {
				if err := s.validateAdministrator(tx, scope, p, p.CoordinatorMemberID); err != nil {
					return p, err
				}
				emit(events, domain.EventChannel, scope, c.ID)
			}
			c.DefaultChatMemberID = p.CoordinatorMemberID
			if err := tx.SaveChannelMetadata(c); err != nil {
				return p, err
			}
		}
		if p.Revision, err = tx.NextPolicyRevision(scope); err != nil {
			return p, err
		}
		if err := tx.InsertPolicy(p); err != nil {
			return p, err
		}
		if p.CoordinatorMemberID != "" {
			p.CoordinatorMemberID, err = s.refreshAdministrator(tx, events, scope)
			if err != nil {
				return p, err
			}
		}
		return p, publishPolicyChange(tx, events, p)
	})
}

func (s *Service) projectWorkDir(project domain.Project) string {
	if project.RootPath != "" {
		return project.RootPath
	}
	if project.ID == "" {
		return ""
	}
	return filepath.Join(s.cfg.DataDir, "projects", string(project.ID), "work")
}

func (s *Service) ensureProjectWorkDir(project domain.Project) (string, error) {
	if project.RootPath != "" {
		return project.RootPath, nil
	}
	dir := s.projectWorkDir(project)
	if dir == "" {
		return "", domain.Invalid
	}
	root, err := os.OpenRoot(s.cfg.DataDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	var rel string
	for _, name := range []string{"projects", string(project.ID), "work"} {
		rel = filepath.Join(rel, name)
		if err := root.Mkdir(rel, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err := root.Lstat(rel)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", domain.Problem{Code: domain.PreconditionFailed, Message: "托管项目目录已更换或不再私有"}
		}
	}
	return dir, nil
}

func (s *Service) protectedHostPaths() ([]string, error) {
	blocked, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(blocked)+8)
	out := make([]string, 0, len(blocked)+8)
	add := func(raw string) {
		if raw == "" {
			return
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return
		}
		candidates := []string{abs}
		if real, err := filepath.EvalSymlinks(abs); err == nil && real != abs {
			candidates = append(candidates, real)
		}
		for _, candidate := range candidates {
			if !seen[candidate] {
				seen[candidate] = true
				out = append(out, candidate)
			}
		}
	}
	for _, path := range blocked {
		add(path)
	}
	if specs, ok := s.DriverSpecs(); ok {
		for _, spec := range specs {
			for _, envVar := range spec.ProtectedHomeEnvVars {
				if val := os.Getenv(envVar); val != "" {
					add(val)
				}
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Service) validateProjectRoot(nodeID domain.ExecutionNodeID, rootPath string) error {
	if containsPath(rootPath, s.cfg.DataDir) || containsPath(s.cfg.DataDir, rootPath) ||
		nodeID == s.defaultNode && documentDirectoriesOverlap(rootPath, s.cfg.DataDir) {
		return domain.Problem{Code: domain.Forbidden, Message: "项目目录不能与工作台私有数据重叠"}
	}
	if nodeID != s.defaultNode {
		return nil
	}
	blocked, err := s.protectedHostPaths()
	if err != nil {
		return err
	}
	for _, path := range blocked {
		if documentDirectoriesOverlap(rootPath, path) {
			return domain.Problem{Code: domain.Forbidden, Message: "项目目录不能与宿主机凭据或配置目录重叠"}
		}
	}
	return nil
}

func containsPath(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative)
}
