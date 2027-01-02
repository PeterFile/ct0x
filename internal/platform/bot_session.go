package platform

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

type botSessionRef struct {
	WorkspaceID  domain.ID
	NodeID       domain.ExecutionNodeID
	BotID        domain.ID
	Conversation botConversation
	Generation   int64 `json:"-"`
}

type botConversation interface {
	sessionScope(*domain.Member) (domain.Scope, bool)
}

type channelConversation struct {
	domain.Scope
	MemberID domain.ID
	TaskID   domain.ID
}

func (c channelConversation) sessionScope(member *domain.Member) (domain.Scope, bool) {
	return c.Scope, member != nil && member.ID == c.MemberID && (member.TaskID == "" || member.TaskID == c.TaskID)
}

type subareaConversation struct {
	domain.Scope
	MemberID  domain.ID
	SubareaID domain.ID
}

func (c subareaConversation) sessionScope(member *domain.Member) (domain.Scope, bool) {
	return c.Scope, member != nil && member.ID == c.MemberID && member.TaskID == "" && c.SubareaID != ""
}

type directConversation struct {
	ProjectID      domain.ID
	OwnerID        domain.ID
	ConversationID domain.ID
}

func (c directConversation) sessionScope(member *domain.Member) (domain.Scope, bool) {
	return domain.Scope{ProjectID: c.ProjectID}, member == nil && c.OwnerID != "" && c.ConversationID != ""
}

type branchConversation struct {
	directConversation
	ParentID         domain.ID
	ParentGeneration int64
	AnchorID         domain.ID
}

func (c branchConversation) sessionScope(member *domain.Member) (domain.Scope, bool) {
	scope, ok := c.directConversation.sessionScope(member)
	return scope, ok && c.ParentID != "" && c.ParentID != c.ConversationID && c.ParentGeneration > 0 && c.AnchorID != ""
}

const nativeConflictRevision = "native_conflict"

type sessionProgress struct {
	revision  string
	nativeID  string
	delivered int64
}

type botSessionData struct {
	ref        botSessionRef
	bot        domain.Bot
	member     *domain.Member
	progress   sessionProgress
	status     domain.ProviderStatus
	route      domain.ExecutionRoute
	singleUse  domain.ID
	nativeNode domain.ExecutionNodeID
	skills     func(domain.PageQuery) (domain.Page[domain.SkillSnapshot], error)
	references func(botSessionRef, domain.Scope) []botSessionReference
}

type preparedBotSession struct {
	previousRoster map[domain.ID]string
	role           string
	model          domain.BotModel
	skillIDs       []domain.ID
	references     []botSessionReference
	botRevision    string
	inheritedModel string
	generation     int64
	progress       sessionProgress
	resume         bool
	toolPrefix     string
	singleUse      domain.ID
}

type sessionContinuation struct {
	reason        sessionReason
	contactMode   domain.BotContactMode
	revision      string
	nativeID      string
	afterSequence int64
	rotate        bool
}

func prepareBotSession(expected botSessionRef, read func() (botSessionData, error)) (preparedBotSession, error) {
	var result preparedBotSession
	data, err := read()
	if err != nil {
		return result, err
	}
	ref := data.ref
	if ref.WorkspaceID == "" || ref.NodeID == "" || ref.Conversation == nil ||
		ref.WorkspaceID != expected.WorkspaceID || ref.NodeID != expected.NodeID ||
		ref.BotID != expected.BotID || ref.Conversation != expected.Conversation {
		return result, domain.Forbidden
	}
	if ref.Generation <= 0 || ref.Generation != expected.Generation {
		return result, domain.PreconditionFailed
	}
	scope, valid := ref.Conversation.sessionScope(data.member)
	if !valid || data.member == nil && ref.BotID == "" {
		return result, domain.Forbidden
	}
	var selected []string
	var overrides *domain.BotOverrides
	if member := data.member; member != nil {
		if member.Status != domain.MemberActive || member.ID == "" || member.BotID != ref.BotID ||
			scope.ProjectID == "" || scope.ChannelID == "" || member.ProjectID != scope.ProjectID || member.ChannelID != scope.ChannelID {
			return result, domain.Forbidden
		}
		result.toolPrefix = toolRevisionPrefix(*member)
		result.role, selected, overrides = member.Role, member.Skills, member.BotOverrides
		if strings.TrimSpace(result.role) == "" {
			result.role = "Channel teammate"
		}
	}
	if ref.BotID != "" {
		if data.bot.ID != ref.BotID || data.bot.WorkspaceID != ref.WorkspaceID {
			return preparedBotSession{}, domain.Forbidden
		}
		defaults := resolveBotDefaults(data.bot, overrides)
		result.role, result.model, selected = defaults.Role, defaults.BotModel, defaults.Skills
	}
	if len(selected) > 0 {
		result.skillIDs, err = selectedSessionSkills(scope, selected, data)
		if err != nil {
			return preparedBotSession{}, err
		}
	}
	if ref.BotID != "" {
		if data.references != nil {
			result.references = data.references(ref, scope)
		}
		serialized, err := json.Marshal(struct {
			Identity   botSessionRef
			Role       string
			Model      domain.BotModel
			Skills     []domain.ID
			Route      domain.ExecutionRoute
			Provider   domain.ProviderSelection
			Account    string
			References []botSessionReference `json:",omitempty"`
		}{ref, result.role, result.model, result.skillIDs, data.route, data.status.Selection(), data.status.Connection.AccountProvider, result.references})
		if err != nil {
			return preparedBotSession{}, err
		}
		result.botRevision = hash(string(serialized))
	}
	if data.route.Model == "" {
		result.inheritedModel = inheritedModel(data.status)
	}
	result.generation, result.progress = ref.Generation, data.progress
	result.resume, result.singleUse = data.status.Capabilities.Resume, data.singleUse
	return result, nil
}

func (s preparedBotSession) continuation(channelContext string) sessionContinuation {
	if s.inheritedModel != "" {
		channelContext = s.inheritedModel + "\n" + channelContext
	}
	revision := func(generation int64) string {
		if s.singleUse != "" {
			return s.toolPrefix + hash(string(s.singleUse))
		}
		if s.botRevision == "" {
			return s.toolPrefix + hash(channelContext)
		}
		return s.toolPrefix + hash(s.botRevision+"\n"+strconv.FormatInt(generation, 10)+"\n"+channelContext)
	}
	next := sessionContinuation{revision: revision(s.generation)}
	current := s.progress
	switch {
	case s.singleUse != "":
		next.reason = sessionSingleUse
	case current.nativeID == "" && current.revision == "":
		next.reason = sessionNew
	case current.revision == nativeConflictRevision:
		next.reason = nativeConflictRevision
	case !s.resume:
		next.reason = sessionResumeUnsupported
	case current.nativeID == "" && current.revision == next.revision:
		next.reason = sessionMissingNativeID
	case current.nativeID != "" && current.revision == next.revision:
		next.reason = sessionResumed
		next.nativeID, next.afterSequence = current.nativeID, current.delivered
	case current.nativeID != "" && current.revision == "compacted:"+next.revision:
		next.reason = sessionCompacted
		next.nativeID = current.nativeID
	default:
		next.reason = sessionRevisionChanged
	}
	if next.nativeID == "" && (current.nativeID != "" || current.revision != "" && current.revision != next.revision) {
		next.rotate = true
		next.revision = revision(s.generation + 1)
	}
	return next
}

func selectedSessionSkills(scope domain.Scope, selected []string, data botSessionData) ([]domain.ID, error) {
	type sourceKey struct {
		source domain.SkillSource
		uri    string
	}
	sources := make(map[sourceKey]domain.SkillSnapshot)
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := data.skills(q)
		if err != nil {
			return nil, err
		}
		for _, skill := range page.Items {
			if !skillAllowed(skill, data.ref.BotID) || skill.ProjectID != "" && skill.ProjectID != scope.ProjectID ||
				skill.ChannelID != "" && skill.ChannelID != scope.ChannelID ||
				skill.Source == domain.NativeSkill && data.ref.BotID != "" && data.ref.NodeID != data.nativeNode {
				continue
			}
			explicit := slices.Contains(selected, string(skill.ID))
			if !explicit && (skill.SourceMissing || skill.Conflict || !slices.Contains(selected, skill.Name)) {
				continue
			}
			key := sourceKey{skill.Source, skill.SourceURI}
			prev := sources[key]
			prevExplicit := prev.ID != "" && slices.Contains(selected, string(prev.ID))
			if prev.ID == "" || (explicit && !prevExplicit) || (explicit == prevExplicit && skillObservedAt(prev).Before(skillObservedAt(skill))) {
				sources[key] = skill
			}
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	var ids []domain.ID
	for _, skill := range sources {
		ids = append(ids, skill.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

func skillObservedAt(s domain.SkillSnapshot) time.Time {
	if !s.ObservedAt.IsZero() {
		return s.ObservedAt
	}
	return s.CreatedAt
}

func channelSessionRef(project domain.Project, botID domain.ID, session domain.Session, subarea domain.ID) botSessionRef {
	ref := botSessionRef{WorkspaceID: project.WorkspaceID, NodeID: project.NodeID, BotID: botID, Generation: session.Generation}
	if session.TaskID == "" && subarea != "" {
		ref.Conversation = subareaConversation{Scope: session.Scope, MemberID: session.MemberID, SubareaID: subarea}
	} else {
		ref.Conversation = channelConversation{Scope: session.Scope, MemberID: session.MemberID, TaskID: session.TaskID}
	}
	return ref
}

func (s *Service) readChannelSession(r domain.Reader, job run, subarea domain.ID, status domain.ProviderStatus, singleUse bool) (botSessionData, error) {
	var data botSessionData
	turn, err := r.Turn(job.turn.ID)
	if err != nil {
		return data, err
	}
	if turn.State != domain.RunStarting || turn.Process.PID != 0 || turn.AcceptedAt != nil || turn.ClaimToken != job.turn.ClaimToken ||
		turn.Scope != job.turn.Scope || turn.TaskID != job.turn.TaskID || turn.MemberID != job.member.ID || turn.SessionID != job.session.ID {
		return data, domain.PreconditionFailed
	}
	project, err := r.Project(turn.ProjectID)
	if err != nil {
		return data, err
	}
	channel, err := r.Channel(turn.Scope)
	if err != nil {
		return data, err
	}
	if project.NodeID != job.node.ID || project.ArchivedAt != nil || channel.ArchivedAt != nil {
		return data, domain.Forbidden
	}
	current, err := r.MemberSession(turn.Scope, turn.MemberID, turn.TaskID)
	if err != nil {
		return data, err
	}
	if current.ID != turn.SessionID || current.ArchivedAt != nil || !sessionMatchesRoute(current, job.route) ||
		current.ContextRevision != job.session.ContextRevision || current.NativeSessionID != job.session.NativeSessionID ||
		current.BotRosterJSON != job.session.BotRosterJSON {
		return data, domain.PreconditionFailed
	}
	member, err := r.Member(turn.Scope, turn.MemberID)
	if err != nil {
		return data, err
	}
	data.ref = channelSessionRef(project, member.BotID, current, subarea)
	data.member, data.status, data.route = &member, status, job.route
	data.progress = sessionProgress{revision: current.ContextRevision, nativeID: current.NativeSessionID, delivered: current.DeliveredThroughSequence}
	if singleUse {
		data.singleUse = turn.ID
	}
	if member.BotID != "" {
		data.bot, err = r.Bot(member.BotID)
		if err != nil {
			return botSessionData{}, err
		}
	}
	data.nativeNode = s.defaultNode
	data.skills = func(q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
		return r.Skills(turn.Scope, "", q)
	}
	return data, nil
}
