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
		err = s.Scan(&w.ID, &w.Name, &w.TeamHostID)
		return
	}, `SELECT id, name, COALESCE((SELECT value FROM schema_meta WHERE key='team_host_id'), '')
		FROM workspaces WHERE id = ? AND is_default = 1`, defaultWorkspaceID)
}

const projectSelect = `SELECT id, workspace_id, name, description, root_path, root_resource_key, node_id, created_at, archived_at,
	EXISTS(SELECT 1 FROM unassigned_projects WHERE project_id=projects.id)
	FROM projects WHERE workspace_id = ?`

func scanProject(s scanner) (p domain.Project, err error) {
	err = s.Scan(&p.ID, &p.WorkspaceID, &p.Name, &p.Description, &p.RootPath, &p.RootResourceKey, &p.NodeID, when(&p.CreatedAt), maybeWhen(&p.ArchivedAt), &p.Unassigned)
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
	err := r.exec(`INSERT INTO projects(id, workspace_id, name, description, root_path, root_resource_key, node_id, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.WorkspaceID, p.Name, p.Description, p.RootPath, p.RootResourceKey, p.NodeID, stamp(p.CreatedAt))
	if err != nil || !p.Unassigned {
		return err
	}
	return r.exec(`INSERT INTO unassigned_projects(project_id) VALUES(?)`, p.ID)
}

const administratorEligibility = ` AND m.project_id=c.project_id AND m.channel_id=c.id
 AND m.status='active' AND m.task_id IS NULL AND (cp.allowed_worker_ids_json IS NULL
 OR json_array_length(cp.allowed_worker_ids_json)=0 OR m.id IN (SELECT value FROM json_each(cp.allowed_worker_ids_json)))`

const channelAdministrator = `COALESCE(
 (SELECT m.id FROM channel_members m WHERE m.id=c.default_chat_member_id` + administratorEligibility + `),
 (SELECT m.id FROM channel_members m WHERE m.id=cp.coordinator_member_id
 AND NOT EXISTS(SELECT 1 FROM bot_groups WHERE channel_id=c.id)` + administratorEligibility + `),'')`

const channelList = `SELECT c.id, c.project_id, c.name, c.lookup_name, c.description, c.created_at, c.archived_at, ` + channelAdministrator + `,
 EXISTS(SELECT 1 FROM bot_groups WHERE channel_id=c.id)
 FROM channel_labels c LEFT JOIN channel_policies cp ON cp.channel_id=c.id AND cp.project_id=c.project_id AND ` + currentPolicy

const channelSelect = channelList + ` WHERE c.project_id = ?`

func scanChannel(s scanner) (c domain.Channel, err error) {
	err = s.Scan(&c.ID, &c.ProjectID, &c.Name, &c.LookupName, &c.Description, when(&c.CreatedAt), maybeWhen(&c.ArchivedAt), &c.DefaultChatMemberID, &c.BotGroup)
	if c.Name == c.LookupName {
		c.LookupName = ""
	}
	return
}

func (r repository) Channels(projectID domain.ID, q domain.PageQuery) (domain.Page[domain.Channel], error) {
	return readPage(r, scanChannel, q, func(c domain.Channel) []string { return []string{channelLookupName(c), string(c.ID)} },
		channelSelect, "c.lookup_name, c.id", projectID)
}

func (r repository) Channel(scope domain.Scope) (domain.Channel, error) {
	return readOne(r, scanChannel, channelSelect+` AND c.id = ?`, scope.ProjectID, scope.ChannelID)
}

func (r repository) ChannelByName(projectID domain.ID, name string) (domain.Channel, error) {
	return readOne(r, scanChannel, channelSelect+` AND c.lookup_name = ?`, projectID, name)
}

func (r repository) InsertChannel(c domain.Channel) error {
	return r.exec(`INSERT INTO channels(id, project_id, name, description, created_at,default_chat_member_id) VALUES(?, ?, ?, ?, ?, ?)`,
		c.ID, c.ProjectID, c.Name, c.Description, stamp(c.CreatedAt), nullZero(c.DefaultChatMemberID))
}

const profileSelect = `SELECT id, workspace_id, name, role, provider_id, model, thinking_level, skills_json, tools_json,
	created_at, updated_at, archived_at,
 COALESCE((SELECT account_id FROM account_policies WHERE owner_kind='profile' AND owner_id=agent_profiles.id),'')
 FROM agent_profiles WHERE workspace_id = ?`

func scanProfile(s scanner) (p domain.AgentProfile, err error) {
	err = s.Scan(&p.ID, &p.WorkspaceID, &p.Name, &p.Role, &p.ProviderID, &p.Model, &p.ThinkingLevel,
		jsonInto(&p.Skills), jsonInto(&p.Tools), when(&p.CreatedAt), when(&p.UpdatedAt), maybeWhen(&p.ArchivedAt), &p.AssignedAccount.AccountID)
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
		tools_json, created_at, updated_at, archived_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, role=excluded.role, provider_id=excluded.provider_id,
		model=excluded.model, thinking_level=excluded.thinking_level, skills_json=excluded.skills_json,
		tools_json=excluded.tools_json,
		updated_at=excluded.updated_at, archived_at=excluded.archived_at WHERE workspace_id=excluded.workspace_id`,
		domain.NotFound, p.ID, p.WorkspaceID, p.Name, p.Role, p.ProviderID, p.Model, p.ThinkingLevel,
		jsonArray(p.Skills), jsonArray(p.Tools), stamp(p.CreatedAt), stamp(p.UpdatedAt), optionalTime(p.ArchivedAt))
}

const memberRows = `SELECT id, project_id, channel_id, name, role, provider_id, model, thinking_level, lifecycle,
	creator_id, owner_id, status, join_kind, COALESCE(preset_template_id,''), skills_json, tools_json, tool_revision,
	COALESCE(task_id,''), COALESCE(origin_message_id,''), created_at,
 COALESCE((SELECT account_id FROM account_policies WHERE owner_kind='member' AND owner_id=channel_members.id),''),
 COALESCE(bot_id,''),overrides_json,avatar_json,
 COALESCE((SELECT defaults_json->>'$.public_role' FROM bots WHERE id=bot_members.bot_id),'')
	FROM channel_members LEFT JOIN bot_members ON bot_members.member_id=channel_members.id`

const memberSelect = memberRows + ` WHERE project_id=? AND channel_id=?`

func scanMember(s scanner) (m domain.Member, err error) {
	err = s.Scan(&m.ID, &m.ProjectID, &m.ChannelID, &m.Name, &m.Role, &m.ProviderID, &m.Model, &m.ThinkingLevel,
		&m.Lifecycle, &m.CreatorID, &m.OwnerID, &m.Status, &m.JoinKind, &m.ProfileID, jsonInto(&m.Skills),
		jsonInto(&m.Tools), &m.ToolRevision, &m.TaskID, &m.OriginMessageID, when(&m.CreatedAt), &m.AssignedAccount.AccountID,
		&m.BotID, jsonInto(&m.BotOverrides), jsonInto(&m.Avatar), &m.BotPublicRole)
	return
}

func (r repository) Members(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Member], error) {
	query := memberSelect + ` AND status='active'`
	args := []any{s.ProjectID, s.ChannelID}
	return readPage(r, scanMember, q, func(m domain.Member) []string { return []string{string(m.ID)} }, query, "id", args...)
}

func (r repository) ChatRecruits(source domain.Message) ([]domain.Member, error) {
	return readList(r, scanMember, memberSelect+`
		AND task_id IS NULL AND join_kind='create' AND created_at>=?
		AND (SELECT json_extract(a.payload_json,'$.root_message_id') FROM audit_events a
			WHERE a.project_id=channel_members.project_id AND a.channel_id=channel_members.channel_id
			AND a.entity_type='member' AND a.entity_id=channel_members.id AND a.event_type='team_member'
			AND a.actor_id=channel_members.creator_id ORDER BY a.seq LIMIT 1)=?
		LIMIT 2`, source.ProjectID, source.ChannelID, stamp(source.CreatedAt), source.ID)
}

func (r repository) MemberDirectory(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Member], error) {
	return readPage(r, func(row scanner) (domain.Member, error) {
		m, err := scanMember(row)
		if err != nil || m.Status == domain.MemberActive {
			return m, err
		}
		return domain.Member{
			ID: m.ID, ProjectID: m.ProjectID, ChannelID: m.ChannelID, Status: m.Status, JoinKind: m.JoinKind, CreatedAt: m.CreatedAt,
			MemberInput: domain.MemberInput{Name: m.Name, Role: m.Role, Lifecycle: m.Lifecycle, BotID: m.BotID}, Avatar: m.Avatar,
		}, nil
	}, q, func(m domain.Member) []string { return []string{string(m.ID)} }, memberSelect, "id", s.ProjectID, s.ChannelID)
}

func (r repository) Member(s domain.Scope, id domain.ID) (domain.Member, error) {
	query := memberSelect + ` AND id=?`
	args := []any{s.ProjectID, s.ChannelID, id}
	return readOne(r, scanMember, query, args...)
}

func (r repository) SaveMember(m domain.Member) error {
	if err := r.checkGroupMember(m); err != nil {
		return err
	}
	err := r.change(`INSERT INTO channel_members(id, project_id, channel_id, name, role, provider_id, model, thinking_level,
		lifecycle, creator_id, owner_id, status, join_kind, preset_template_id, skills_json, tools_json,
		task_id, origin_message_id, created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, role=excluded.role, provider_id=excluded.provider_id,
		model=excluded.model, thinking_level=excluded.thinking_level, lifecycle=excluded.lifecycle, status=excluded.status,
		skills_json=excluded.skills_json, tools_json=excluded.tools_json, task_id=excluded.task_id,
		tool_revision=tool_revision+(tools_json<>excluded.tools_json)
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id`, domain.NotFound,
		m.ID, m.ProjectID, m.ChannelID, m.Name, m.Role, m.ProviderID, m.Model, m.ThinkingLevel, m.Lifecycle, m.CreatorID,
		m.OwnerID, m.Status, m.JoinKind, nullZero(m.ProfileID), jsonArray(m.Skills), jsonArray(m.Tools), nullZero(m.TaskID), nullZero(m.OriginMessageID), stamp(m.CreatedAt))
	if err != nil || m.BotID == "" {
		return err
	}
	return r.bindBot(m)
}

const currentPolicy = `cp.is_current=1`

const policySelect = `SELECT cp.id, cp.project_id, cp.channel_id, cp.revision, cp.enabled, cp.allow_preparation,
	cp.allow_zero_member_preset, cp.allow_zero_member_create,
	COALESCE(cp.preferred_profile_id,''), cp.default_provider_id, cp.default_model, ` + channelAdministrator + `,
	cp.allowed_worker_ids_json, cp.max_invite_hops, cp.max_members, cp.discussion_budget, cp.created_at
	FROM channel_policies cp JOIN channels c ON c.project_id=cp.project_id AND c.id=cp.channel_id WHERE cp.project_id=? AND cp.channel_id=? AND ` + currentPolicy

func scanPolicy(s scanner) (p domain.Policy, err error) {
	err = s.Scan(&p.ID, &p.ProjectID, &p.ChannelID, &p.Revision, &p.Enabled, &p.AllowPreparation,
		&p.AllowZeroMemberPreset, &p.AllowZeroMemberCreate,
		&p.PreferredProfileID, &p.DefaultProviderID, &p.DefaultModel, &p.CoordinatorMemberID, jsonInto(&p.AllowedWorkerIDs),
		&p.MaxInviteHops, &p.MaxMembers, &p.DiscussionBudget, when(&p.CreatedAt))
	return
}

func (r repository) Policy(s domain.Scope) (domain.Policy, error) {
	return readOne(r, scanPolicy, policySelect,
		s.ProjectID, s.ChannelID)
}

func (r repository) NextPolicyRevision(s domain.Scope) (int64, error) {
	return readOne(r, func(row scanner) (revision int64, err error) {
		err = row.Scan(&revision)
		return
	}, `SELECT COALESCE(MAX(revision),0)+1 FROM channel_policies WHERE project_id=? AND channel_id=?`, s.ProjectID, s.ChannelID)
}

func (r repository) InsertPolicy(p domain.Policy) error {
	if err := r.exec(`UPDATE channel_policies SET is_current=0 WHERE project_id=? AND channel_id=? AND is_current=1`,
		p.ProjectID, p.ChannelID); err != nil {
		return err
	}
	return r.exec(`INSERT INTO channel_policies(id,project_id,channel_id,revision,enabled,allow_preparation,
		allow_zero_member_preset,allow_zero_member_create,preferred_profile_id,
		default_provider_id,default_model,coordinator_member_id,allowed_worker_ids_json,max_invite_hops,
		max_members,discussion_budget,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.ProjectID, p.ChannelID, p.Revision, p.Enabled, p.AllowPreparation,
		p.AllowZeroMemberPreset, p.AllowZeroMemberCreate, nullZero(p.PreferredProfileID),
		p.DefaultProviderID, p.DefaultModel, nil, jsonArray(p.AllowedWorkerIDs),
		p.MaxInviteHops, p.MaxMembers, p.DiscussionBudget, stamp(p.CreatedAt))
}
