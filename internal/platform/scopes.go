package platform

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) CreateProject(ctx context.Context, in domain.ProjectInput, m domain.Mutation) (domain.Project, error) {
	return s.createProjectOn(ctx, s.defaultNode, in, m)
}

func (s *Service) createProjectOn(ctx context.Context, target domain.ExecutionNodeID, in domain.ProjectInput, m domain.Mutation) (domain.Project, error) {
	node, err := s.executionNode(target)
	if err != nil {
		return domain.Project{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return domain.Project{}, domain.Invalid
	}
	if in.PolicyTier == "" {
		in.PolicyTier = domain.ChatOnly
	}
	if in.RootPath != "" {
		root, err := node.ResolveRoot(in.RootPath)
		if err != nil {
			return domain.Project{}, domain.Problem{Code: domain.Invalid, Message: "项目目录无法解析"}
		}
		in.RootPath = root.Path
	}
	return mutate(ctx, s, "create_project", domain.LocalUser, "workspace", m, func(tx domain.Transaction, events *[]domain.Event) (domain.Project, error) {
		workspace, err := tx.Workspace()
		if err != nil {
			return domain.Project{}, err
		}
		project := domain.Project{ID: newID(), WorkspaceID: workspace.ID, ProjectInput: in, NodeID: node.ID, CreatedAt: now()}
		if err := tx.InsertProject(project); err != nil {
			return project, err
		}
		emit(events, domain.EventProject, domain.Scope{ProjectID: project.ID}, project.ID)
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

func (s *Service) CreateChannel(ctx context.Context, project domain.ID, in domain.ChannelInput, m domain.Mutation) (domain.Channel, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return domain.Channel{}, domain.Invalid
	}
	return mutateScope(ctx, s, "create_channel", domain.LocalUser, domain.Scope{ProjectID: project}, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Channel, error) {
		return s.insertChannel(tx, events, project, in)
	})
}

func (s *Service) insertChannel(tx domain.Transaction, events *[]domain.Event, project domain.ID, in domain.ChannelInput) (domain.Channel, error) {
	channel := domain.Channel{ID: newID(), ProjectID: project, ChannelInput: in, CreatedAt: now()}
	if err := tx.InsertChannel(channel); err != nil {
		return channel, err
	}
	scope := domain.Scope{ProjectID: project, ChannelID: channel.ID}
	emit(events, domain.EventChannel, scope, channel.ID)
	setup, err := s.channelSetup(tx, scope)
	if err != nil {
		return channel, err
	}
	profile, err := s.chooseZeroMemberProfile(tx, setup, nil)
	if err != nil || profile.ID == "" {
		return channel, err
	}
	member, err := saveMember(tx, scope, "", domain.Platform, domain.MemberInput{ProfileID: profile.ID}, "", domain.PresetJoin)
	if err != nil {
		return channel, err
	}
	emit(events, domain.EventMember, scope, member.ID)
	channel.DefaultChatMemberID = member.ID
	return channel, tx.SaveChannelMetadata(channel)
}

func (s *Service) SaveProfile(ctx context.Context, id domain.ID, in domain.ProfileInput, m domain.Mutation) (domain.AgentProfile, error) {
	if strings.TrimSpace(in.Name) == "" || in.ProviderID == "" {
		return domain.AgentProfile{}, domain.Invalid
	}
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

func profileTools(profile domain.AgentProfile) ([]domain.ToolName, bool) {
	tools := slices.DeleteFunc(slices.Clone(profile.Tools), requiresExplicitToolGrant)
	return tools, len(tools) != 0 || len(profile.Tools) == 0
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
	if in.ThinkingLevel == "" {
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
	if id != "" {
		var err error
		member, err = tx.Member(scope, id)
		if err != nil {
			return member, err
		}
		if member.Status != domain.MemberActive {
			return member, domain.Conflict
		}
		in.ProfileID = member.ProfileID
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
	if in.ProfileID != "" {
		profile, err := tx.Profile(in.ProfileID)
		if err != nil {
			return member, err
		}
		if profile.ArchivedAt != nil && id == "" {
			return member, domain.Conflict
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
	if in.UseRunnerModel && in.Model != "" {
		return member, domain.Invalid
	}
	in.UseRunnerModel = false
	member.MemberInput = in
	return member, tx.SaveMember(member)
}

func (s *Service) SaveMember(ctx context.Context, scope domain.Scope, id domain.ID, in domain.MemberInput, m domain.Mutation) (domain.Member, error) {
	return mutateScope(ctx, s, "save_member:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Member, error) {
		kind := domain.ManualJoin
		if in.ProfileID != "" {
			kind = domain.PresetJoin
		}
		member, err := saveMember(tx, scope, id, domain.LocalUser, in, "", kind)
		if err != nil {
			return member, err
		}
		emit(events, domain.EventMember, scope, member.ID)
		_, err = s.refreshAdministrator(tx, events, scope)
		return member, err
	})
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
		if err := freezeAssignedTasks(tx, events, scope, member); err != nil {
			return member, err
		}
		emit(events, domain.EventMember, scope, id)
		emit(events, domain.EventDecision, domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}, id)
		return member, nil
	})
}

func (s *Service) SavePolicy(ctx context.Context, scope domain.Scope, in domain.PolicyInput, m domain.Mutation) (domain.Policy, error) {
	if in.NetworkMode != nil {
		if err := validateNetworkMode(*in.NetworkMode); err != nil {
			return domain.Policy{}, err
		}
	}
	defaultPolicyLimits(&in)
	return mutateScope(ctx, s, "save_policy", domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Policy, error) {
		var p domain.Policy
		previous, err := policy(tx, scope)
		if err != nil {
			return p, err
		}
		p = domain.Policy{ID: newID(), Scope: scope, PolicyInput: in, CreatedAt: now()}
		if p.Tier == "" {
			p.Tier = previous.Tier
		}
		switch {
		case p.NetworkMode == nil:
			p.NetworkMode = previous.NetworkMode
		case *p.NetworkMode == "":
			p.NetworkMode = nil
		}
		p.EffectiveNetworkMode, err = policyNetworkMode(tx, p)
		if err != nil {
			return p, err
		}
		if err := validateInvestigationRule(tx, scope, p); err != nil {
			return p, err
		}
		if p.AutoVerifierMemberID != "" && (p.Enabled || p.AutoVerifierMemberID != previous.AutoVerifierMemberID) {
			if err := validateAutomaticVerifier(tx, scope, p); err != nil {
				return p, err
			}
		}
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

func (s *Service) SaveGrant(ctx context.Context, scope domain.Scope, id domain.ID, in domain.GrantInput, m domain.Mutation) (domain.WorkspaceGrant, error) {
	var signals []domain.Turn
	result, err := mutateScope(ctx, s, "save_grant:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.WorkspaceGrant, error) {
		var g domain.WorkspaceGrant
		node, err := s.projectExecutionNode(tx, scope.ProjectID)
		if err != nil {
			return g, err
		}
		root, err := node.ResolveRoot(in.Root)
		if err != nil {
			return g, domain.Problem{Code: domain.Invalid, Message: "授权目录无法解析"}
		}
		if containsPath(root.LocalPath, s.cfg.DataDir) || containsPath(s.cfg.DataDir, root.LocalPath) {
			return g, domain.Forbidden
		}
		g = domain.WorkspaceGrant{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, GrantInput: in,
			ResolvedRoot: root.Path, ResourceKey: root.ResourceKey, NodeID: node.ID, Status: domain.GrantActive, CreatedAt: now()}
		if id != "" {
			signals, err = revokeWorkspaceAccess(tx, events, scope, id, g.CreatedAt)
			if err != nil {
				return g, err
			}
			emit(events, domain.EventDecision, domain.Scope{ProjectID: g.ProjectID, ChannelID: g.ChannelID}, id)
		}
		emit(events, domain.EventGrant, scope, g.ID)
		return g, tx.InsertGrant(g)
	})
	if err == nil {
		s.signalCancellation(ctx, signals)
	}
	return result, err
}

func (s *Service) RevokeGrant(ctx context.Context, scope domain.Scope, id domain.ID, m domain.Mutation) (domain.WorkspaceGrant, error) {
	var signals []domain.Turn
	result, err := mutateScope(ctx, s, "revoke_grant:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.WorkspaceGrant, error) {
		g, err := tx.Grant(scope, id)
		if err != nil || g.Status == domain.GrantRevoked {
			return g, err
		}
		at := now()
		signals, err = revokeWorkspaceAccess(tx, events, scope, id, at)
		if err != nil {
			return g, err
		}
		g.Status, g.RevokedAt = domain.GrantRevoked, &at
		emit(events, domain.EventGrant, scope, id)
		emit(events, domain.EventDecision, domain.Scope{ProjectID: g.ProjectID, ChannelID: g.ChannelID}, id)
		return g, nil
	})
	if err == nil {
		s.signalCancellation(ctx, signals)
	}
	return result, err
}

func (s *Service) GrantArtifactRead(ctx context.Context, scope domain.Scope, in domain.ArtifactReadGrantInput, m domain.Mutation) (domain.ArtifactReadGrant, error) {
	return mutateScope(ctx, s, "grant_artifact", domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ArtifactReadGrant, error) {
		var g domain.ArtifactReadGrant
		if in.RecipientMemberID == "" || in.ArtifactID == "" || in.VersionID == "" {
			return g, domain.Invalid
		}
		source, err := in.SourceChannel.Resolve(scope)
		if err != nil {
			return g, err
		}
		member, err := tx.Member(scope, in.RecipientMemberID)
		if err != nil {
			return g, err
		}
		if member.Status != domain.MemberActive {
			return g, domain.Forbidden
		}
		if _, err := tx.ArtifactVersion(source.Scope(), domain.ArtifactRef{ArtifactID: in.ArtifactID, VersionID: in.VersionID}); err != nil {
			return g, err
		}
		in.SourceChannel = source
		g = domain.ArtifactReadGrant{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
			ArtifactReadGrantInput: in, Status: domain.GrantActive, CreatedAt: now()}
		emit(events, domain.EventGrant, scope, g.ID)
		return g, tx.InsertArtifactGrant(g)
	})
}

func (s *Service) ArtifactGrants(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.ArtifactReadGrant], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ArtifactReadGrant], error) {
		return r.ArtifactGrants(scope, q)
	})
}

func (s *Service) RevokeArtifactRead(ctx context.Context, scope domain.Scope, id domain.ID, m domain.Mutation) (domain.ArtifactReadGrant, error) {
	return mutateScope(ctx, s, "revoke_artifact_grant:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ArtifactReadGrant, error) {
		g, err := tx.ArtifactGrantRecord(scope, id)
		if err != nil || g.Status == domain.GrantRevoked {
			return g, err
		}
		at := now()
		if err := tx.RevokeArtifactGrant(scope, id, at); err != nil {
			return g, err
		}
		g.Status, g.RevokedAt = domain.GrantRevoked, &at
		emit(events, domain.EventGrant, scope, id)
		return g, nil
	})
}

func containsPath(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative)
}
