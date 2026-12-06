package store

import "agentworkspace/internal/domain"

func (r repository) DefaultExecutionNode() (domain.ExecutionNodeID, error) {
	return readOne(r, func(s scanner) (node domain.ExecutionNodeID, err error) {
		err = s.Scan(&node)
		return
	}, `SELECT id FROM execution_nodes WHERE is_default=1`)
}

func (r repository) InsertExecutionNode(node domain.ExecutionNodeID) error {
	return r.exec(`INSERT INTO execution_nodes(id, is_default) VALUES(?,0)`, node)
}

func (r repository) Workspace() (domain.Workspace, error) {
	return readOne(r, func(s scanner) (w domain.Workspace, err error) {
		err = s.Scan(&w.ID, &w.Name)
		return
	}, `SELECT id, name FROM workspaces WHERE id = ? AND is_default = 1`, defaultWorkspaceID)
}

const projectSelect = `SELECT id, workspace_id, name, description, root_path, node_id, default_policy_tier, created_at, archived_at
	FROM projects WHERE workspace_id = ?`

func scanProject(s scanner) (p domain.Project, err error) {
	err = s.Scan(&p.ID, &p.WorkspaceID, &p.Name, &p.Description, &p.RootPath, &p.NodeID, &p.PolicyTier, when(&p.CreatedAt), maybeWhen(&p.ArchivedAt))
	return
}

func (r repository) Projects(q domain.PageQuery) (domain.Page[domain.Project], error) {
	return readPage(r, scanProject, q, func(p domain.Project) []string { return timeKey(p.CreatedAt, p.ID) },
		projectSelect, "created_at, id", defaultWorkspaceID)
}

func (r repository) Project(id domain.ID) (domain.Project, error) {
	return readOne(r, scanProject, projectSelect+` AND id = ?`, defaultWorkspaceID, id)
}

func (r repository) InsertProject(p domain.Project) error {
	return r.exec(`INSERT INTO projects(id, workspace_id, name, description, root_path, node_id, default_policy_tier, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.WorkspaceID, p.Name, p.Description, p.RootPath, p.NodeID, p.PolicyTier, stamp(p.CreatedAt))
}

const channelSelect = `SELECT id, project_id, name, description, created_at, archived_at FROM channels WHERE project_id = ?`

func scanChannel(s scanner) (c domain.Channel, err error) {
	err = s.Scan(&c.ID, &c.ProjectID, &c.Name, &c.Description, when(&c.CreatedAt), maybeWhen(&c.ArchivedAt))
	return
}

func (r repository) Channels(projectID domain.ID, q domain.PageQuery) (domain.Page[domain.Channel], error) {
	return readPage(r, scanChannel, q, func(c domain.Channel) []string { return []string{c.Name, string(c.ID)} },
		channelSelect, "name, id", projectID)
}

func (r repository) Channel(scope domain.Scope) (domain.Channel, error) {
	return readOne(r, scanChannel, channelSelect+` AND id = ?`, scope.ProjectID, scope.ChannelID)
}

func (r repository) ChannelByName(projectID domain.ID, name string) (domain.Channel, error) {
	return readOne(r, scanChannel, channelSelect+` AND name = ?`, projectID, name)
}

func (r repository) InsertChannel(c domain.Channel) error {
	return r.exec(`INSERT INTO channels(id, project_id, name, description, created_at) VALUES(?, ?, ?, ?, ?)`,
		c.ID, c.ProjectID, c.Name, c.Description, stamp(c.CreatedAt))
}

const profileSelect = `SELECT id, workspace_id, name, role, provider_id, model, thinking_level, skills_json, tools_json,
	permission_requirements_json, created_at, updated_at, archived_at FROM agent_profiles WHERE workspace_id = ?`

func scanProfile(s scanner) (p domain.AgentProfile, err error) {
	err = s.Scan(&p.ID, &p.WorkspaceID, &p.Name, &p.Role, &p.ProviderID, &p.Model, &p.ThinkingLevel,
		jsonInto(&p.Skills), jsonInto(&p.Tools), jsonInto(&p.PermissionRequirements), when(&p.CreatedAt), when(&p.UpdatedAt), maybeWhen(&p.ArchivedAt))
	return
}

func (r repository) Profiles(q domain.PageQuery) (domain.Page[domain.AgentProfile], error) {
	return readPage(r, scanProfile, q, func(p domain.AgentProfile) []string { return []string{p.Name, string(p.ID)} },
		profileSelect+` AND archived_at IS NULL`, "name, id", defaultWorkspaceID)
}

func (r repository) Profile(id domain.ID) (domain.AgentProfile, error) {
	return readOne(r, scanProfile, profileSelect+` AND id = ?`, defaultWorkspaceID, id)
}

func (r repository) SaveProfile(p domain.AgentProfile) error {
	return r.change(`INSERT INTO agent_profiles(id, workspace_id, name, role, provider_id, model, thinking_level, skills_json,
		tools_json, permission_requirements_json, created_at, updated_at, archived_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, role=excluded.role, provider_id=excluded.provider_id,
		model=excluded.model, thinking_level=excluded.thinking_level, skills_json=excluded.skills_json,
		tools_json=excluded.tools_json, permission_requirements_json=excluded.permission_requirements_json,
		updated_at=excluded.updated_at, archived_at=excluded.archived_at WHERE workspace_id=excluded.workspace_id`,
		domain.NotFound, p.ID, p.WorkspaceID, p.Name, p.Role, p.ProviderID, p.Model, p.ThinkingLevel,
		jsonArray(p.Skills), jsonArray(p.Tools), jsonArray(p.PermissionRequirements), stamp(p.CreatedAt), stamp(p.UpdatedAt), optionalTime(p.ArchivedAt))
}

const memberSelect = `SELECT id, project_id, channel_id, name, role, provider_id, model, thinking_level, lifecycle,
	creator_id, owner_id, status, workspace, join_kind, COALESCE(preset_template_id,''), skills_json, tools_json,
	COALESCE(thread_id,''), COALESCE(task_id,''), COALESCE(origin_message_id,''), created_at
	FROM channel_members WHERE project_id=? AND channel_id=?`

func scanMember(s scanner) (m domain.Member, err error) {
	err = s.Scan(&m.ID, &m.ProjectID, &m.ChannelID, &m.Name, &m.Role, &m.ProviderID, &m.Model, &m.ThinkingLevel,
		&m.Lifecycle, &m.CreatorID, &m.OwnerID, &m.Status, &m.Workspace, &m.JoinKind, &m.ProfileID, jsonInto(&m.Skills),
		jsonInto(&m.Tools), &m.ThreadID, &m.TaskID, &m.OriginMessageID, when(&m.CreatedAt))
	return
}

func (r repository) Members(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Member], error) {
	query := memberSelect + ` AND status='active'`
	args := []any{s.ProjectID, s.ChannelID}
	if s.ThreadID != "" {
		query += ` AND (thread_id IS NULL OR thread_id=?)`
		args = append(args, s.ThreadID)
	}
	return readPage(r, scanMember, q, func(m domain.Member) []string { return []string{string(m.ID)} }, query, "id", args...)
}

func (r repository) Member(s domain.Scope, id domain.ID) (domain.Member, error) {
	query := memberSelect + ` AND id=?`
	args := []any{s.ProjectID, s.ChannelID, id}
	if s.ThreadID != "" {
		query += ` AND (thread_id IS NULL OR thread_id=?)`
		args = append(args, s.ThreadID)
	}
	return readOne(r, scanMember, query, args...)
}

func (r repository) SaveMember(m domain.Member) error {
	return r.change(`INSERT INTO channel_members(id, project_id, channel_id, name, role, provider_id, model, thinking_level,
		lifecycle, creator_id, owner_id, status, workspace, join_kind, preset_template_id, skills_json, tools_json,
		thread_id, task_id, origin_message_id, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, role=excluded.role, provider_id=excluded.provider_id,
		model=excluded.model, thinking_level=excluded.thinking_level, lifecycle=excluded.lifecycle, status=excluded.status, workspace=excluded.workspace,
		skills_json=excluded.skills_json, tools_json=excluded.tools_json, thread_id=excluded.thread_id, task_id=excluded.task_id
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id`, domain.NotFound,
		m.ID, m.ProjectID, m.ChannelID, m.Name, m.Role, m.ProviderID, m.Model, m.ThinkingLevel, m.Lifecycle, m.CreatorID,
		m.OwnerID, m.Status, m.Workspace, m.JoinKind, nullZero(m.ProfileID), jsonArray(m.Skills), jsonArray(m.Tools),
		nullZero(m.ThreadID), nullZero(m.TaskID), nullZero(m.OriginMessageID), stamp(m.CreatedAt))
}

const currentPolicy = `cp.is_current=1 AND (
	COALESCE(json_extract(cp.investigation_scope_json,'$.topic_write.inherits_channel'),
		json_extract(cp.investigation_scope_json,'$.topic_read.inherits_channel'),0)=0
	OR COALESCE(json_extract(cp.investigation_scope_json,'$.topic_write.channel_policy_id'),
		json_extract(cp.investigation_scope_json,'$.topic_read.channel_policy_id'),'')=COALESCE((
		SELECT base.id FROM channel_policies base WHERE base.project_id=cp.project_id AND base.channel_id=cp.channel_id
		AND base.thread_id IS NULL AND base.is_current=1),''))`

type policyRules struct {
	TopicWrite           *domain.TopicGrantAuthorization `json:"topic_write,omitempty"`
	TopicRead            *domain.TopicGrantAuthorization `json:"topic_read,omitempty"`
	Investigation        *domain.InvestigationRule       `json:"investigation,omitempty"`
	AutoVerifierMemberID domain.ID                       `json:"auto_verifier_member_id,omitempty"`
	NetworkMode          *domain.NetworkMode             `json:"network_mode,omitempty"`
}

const policySelect = `SELECT cp.id, cp.project_id, cp.channel_id, COALESCE(cp.thread_id,''), cp.revision, cp.tier, cp.enabled, cp.allow_preparation,
	cp.allow_auto_text, cp.allow_workspace_changes, cp.allow_zero_member_preset, cp.allow_zero_member_create,
	COALESCE(cp.preferred_profile_id,''), cp.default_provider_id, cp.default_model, COALESCE(cp.coordinator_member_id,''),
	cp.allowed_worker_ids_json, cp.max_admissions, cp.max_invite_hops, cp.max_members, cp.discussion_budget, cp.created_at,
	COALESCE(cp.preauthorization_message_id,''), cp.investigation_scope_json
	FROM channel_policies cp WHERE cp.project_id=? AND cp.channel_id=? AND ` + currentPolicy

func scanPolicy(s scanner) (p domain.Policy, err error) {
	var rules policyRules
	err = s.Scan(&p.ID, &p.ProjectID, &p.ChannelID, &p.ThreadID, &p.Revision, &p.Tier, &p.Enabled, &p.AllowPreparation,
		&p.AllowAutoText, &p.AllowWorkspaceChanges, &p.AllowZeroMemberPreset, &p.AllowZeroMemberCreate,
		&p.PreferredProfileID, &p.DefaultProviderID, &p.DefaultModel, &p.CoordinatorMemberID, jsonInto(&p.AllowedWorkerIDs),
		&p.MaxAdmissions, &p.MaxInviteHops, &p.MaxMembers, &p.DiscussionBudget, when(&p.CreatedAt), &p.OriginMessageID, jsonInto(&rules))
	p.TopicWrite, p.TopicRead, p.Investigation = rules.TopicWrite, rules.TopicRead, rules.Investigation
	p.AutoVerifierMemberID = rules.AutoVerifierMemberID
	p.NetworkMode = rules.NetworkMode
	return
}

func (r repository) Policy(s domain.Scope) (domain.Policy, error) {
	return readOne(r, scanPolicy, policySelect+` AND (cp.thread_id IS NULL OR cp.thread_id=?) ORDER BY cp.thread_id DESC LIMIT 1`,
		s.ProjectID, s.ChannelID, nullZero(s.ThreadID))
}

func (r repository) TopicGrantAnswer(s domain.Scope, revision int64, op domain.PolicyOperation) (domain.ID, error) {
	return readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT cp.preauthorization_message_id FROM channel_policies cp
		JOIN decisions d ON d.answer_reply_message_id=cp.preauthorization_message_id AND d.project_id=cp.project_id
			AND d.channel_id=cp.channel_id AND d.thread_id=cp.thread_id
		WHERE cp.project_id=? AND cp.channel_id=? AND cp.thread_id=? AND cp.revision<=?
			AND d.kind='authorization' AND d.answer_actor_id='user' AND d.question_json->>'policy_operation'=?
		ORDER BY cp.revision DESC LIMIT 1`, s.ProjectID, s.ChannelID, s.ThreadID, revision, op)
}

func (r repository) NextPolicyRevision(s domain.Scope) (int64, error) {
	return readOne(r, func(row scanner) (revision int64, err error) {
		err = row.Scan(&revision)
		return
	}, `SELECT COALESCE(MAX(revision),0)+1 FROM channel_policies WHERE project_id=? AND channel_id=?`, s.ProjectID, s.ChannelID)
}

func (r repository) InsertPolicy(p domain.Policy) error {
	if err := r.exec(`UPDATE channel_policies SET is_current=0 WHERE project_id=? AND channel_id=? AND thread_id IS ? AND is_current=1`,
		p.ProjectID, p.ChannelID, nullZero(p.ThreadID)); err != nil {
		return err
	}
	return r.exec(`INSERT INTO channel_policies(id,project_id,channel_id,thread_id,revision,tier,enabled,allow_preparation,
		allow_auto_text,allow_workspace_changes,allow_zero_member_preset,allow_zero_member_create,preferred_profile_id,
		default_provider_id,default_model,coordinator_member_id,allowed_worker_ids_json,max_admissions,max_invite_hops,
		max_members,discussion_budget,created_at,preauthorization_message_id,investigation_scope_json)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.ProjectID, p.ChannelID, nullZero(p.ThreadID), p.Revision, p.Tier, p.Enabled, p.AllowPreparation,
		p.AllowAutoText, p.AllowWorkspaceChanges, p.AllowZeroMemberPreset, p.AllowZeroMemberCreate, nullZero(p.PreferredProfileID),
		p.DefaultProviderID, p.DefaultModel, nullZero(p.CoordinatorMemberID), jsonArray(p.AllowedWorkerIDs), p.MaxAdmissions,
		p.MaxInviteHops, p.MaxMembers, p.DiscussionBudget, stamp(p.CreatedAt), nullZero(p.OriginMessageID),
		asJSON(policyRules{TopicWrite: p.TopicWrite, TopicRead: p.TopicRead, Investigation: p.Investigation, AutoVerifierMemberID: p.AutoVerifierMemberID, NetworkMode: p.NetworkMode}))
}
