package httpapi

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

const remotePath = "/api/v1/remote"

func remoteSettings(manager http.Handler, authority, defaultAuthority string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		settings := r.Header.Values("X-CT0X-Settings")
		sites := r.Header.Values("Sec-Fetch-Site")
		modes := r.Header.Values("Sec-Fetch-Mode")
		dest := r.Header.Values("Sec-Fetch-Dest")
		if err != nil || !addr.Addr().IsLoopback() || !localUserRequest(r) || forwardedOrAuthorized(r) ||
			len(settings) != 1 || settings[0] != "1" || len(sites) > 1 || len(sites) == 1 && sites[0] != "same-origin" ||
			len(modes) > 1 || len(modes) == 1 && modes[0] != "same-origin" && modes[0] != "cors" ||
			len(dest) > 1 || len(dest) == 1 && dest[0] != "empty" || len(r.Header.Values("Sec-Fetch-User")) != 0 ||
			r.Method == http.MethodPost && r.Header.Get("Origin") == "" ||
			len(r.Header.Values("Origin")) != 0 && !sameOrigin(r, authority, defaultAuthority, "") {
			writeProblem(w, domain.Forbidden)
			return
		}
		if refs := r.Header.Values("Referer"); len(refs) != 0 {
			ref, err := url.Parse(refs[0])
			if len(refs) != 1 || err != nil || ref.Scheme != "http" || ref.User != nil || ref.Host != authority && ref.Host != defaultAuthority {
				writeProblem(w, domain.Forbidden)
				return
			}
		}
		manager.ServeHTTP(w, r)
	}
}

type pairedHandler struct {
	http.Handler
	remote.TerminalControl
}

type remoteTeamKey struct{}

func remoteTeamHost(ctx context.Context) domain.ExecutionNodeID {
	id, _ := ctx.Value(remoteTeamKey{}).(domain.ExecutionNodeID)
	return id
}

type remoteAccess struct {
	TeamGroupAuthors bool                   `json:"team_group_authors,omitempty"`
	TeamGroups       bool                   `json:"team_groups,omitempty"`
	TeamName         string                 `json:"team_name,omitempty"`
	Workspace        bool                   `json:"workspace"`
	TeamWorkspace    bool                   `json:"team_workspace,omitempty"`
	TeamHostID       domain.ExecutionNodeID `json:"team_host_id,omitempty"`
}

func NewRemoteHandler(service domain.Service) (http.Handler, error) {
	workspace, err := service.Workspace(context.Background())
	if err != nil {
		return nil, err
	}
	access := read("/api/v1/remote-access", "", func(q request) (remoteAccess, error) {
		grant := remoteAccess{Workspace: remote.WorkspaceAccess(q.ctx), TeamWorkspace: workspace.TeamHostID != "", TeamHostID: remoteTeamHost(q.ctx)}
		if grant.TeamHostID != "" {
			grant.TeamGroups = true
			grant.TeamGroupAuthors = true
			grant.TeamName = workspace.Name
		}
		return grant, nil
	})
	reader, err := routeHandler(append(remoteReadRoutes(service), access))
	if err != nil {
		return nil, err
	}
	routes := remoteRoutes(service)
	if workspace.TeamHostID != "" {
		routes = append(routes, remoteTeamGroups(service)...)
	}
	dispatch, err := routeHandler(append(routes, access))
	if err != nil {
		return nil, err
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if remote.DeviceID(r.Context()) == "" || r.Host != "ct0x.internal" || forwardedOrAuthorized(r) ||
			len(r.Header.Values("Origin")) != 0 || hasFetchMetadata(r.Header) {
			writeProblem(w, domain.Forbidden)
			return
		}
		if r.URL.IsAbs() || r.URL.RawPath != "" || !strings.HasPrefix(r.URL.Path, "/api/v1/") ||
			path.Clean(r.URL.Path) != r.URL.Path || strings.ContainsAny(r.URL.Path, "\\\x00") {
			writeProblem(w, domain.NotFound)
			return
		}
		if !remote.WorkspaceAccess(r.Context()) {
			reader.ServeHTTP(w, r)
			return
		}
		if workspace.TeamHostID != "" {
			r = r.WithContext(context.WithValue(r.Context(), remoteTeamKey{}, workspace.TeamHostID))
		}
		dispatch.ServeHTTP(w, r)
	})
	if terminals, ok := service.(domain.TerminalService); ok {
		return pairedHandler{handler, terminals}, nil
	}
	return handler, nil
}

type remoteProject struct {
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	ID         domain.ID  `json:"id"`
	Name       string     `json:"name"`
}

type remoteChannel struct {
	BotGroup   bool       `json:"bot_group,omitempty"`
	ID         domain.ID  `json:"id"`
	ProjectID  domain.ID  `json:"project_id"`
	Name       string     `json:"name"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
}

type remoteConversation struct {
	Channel       *remoteChannel `json:"channel,omitempty"`
	DirectChatID  domain.ID      `json:"direct_chat_id,omitempty"`
	Pinned        bool           `json:"pinned"`
	LastMessageAt *time.Time     `json:"last_message_at,omitempty"`
}

type remotePrimaryBot struct {
	PublicRole         string                 `json:"public_role,omitempty"`
	Avatar             *domain.BotAvatar      `json:"avatar,omitempty"`
	TeamHostID         domain.ExecutionNodeID `json:"team_host_id,omitempty"`
	ID                 domain.ID              `json:"id"`
	Name               string                 `json:"name"`
	PrimaryChatID      domain.ID              `json:"primary_chat_id,omitempty"`
	PrimaryUnavailable bool                   `json:"primary_unavailable,omitempty"`
}

type remoteConversations struct {
	TeamHostID domain.ExecutionNodeID `json:"team_host_id,omitempty"`
	Bots       []remotePrimaryBot     `json:"bots,omitempty"`
	Items      []remoteConversation   `json:"items"`
}

type remoteBranch struct {
	Source          domain.BranchSource `json:"source,omitzero"`
	MessageCount    int                 `json:"message_count,omitempty"`
	SourceTitle     string              `json:"source_title"`
	AnchorMessageID domain.ID           `json:"anchor_message_id"`
}

type remoteChat struct {
	TeamHostID           domain.ExecutionNodeID `json:"team_host_id,omitempty"`
	Unread               *int                   `json:"unread,omitempty"`
	ThroughMessageID     domain.ID              `json:"through_message_id,omitempty"`
	LastMessageID        domain.ID              `json:"last_message_id,omitempty"`
	FirstUnreadMessageID domain.ID              `json:"first_unread_message_id,omitempty"`
	ID                   domain.ID              `json:"id"`
	Title                string                 `json:"title"`
	BotID                domain.ID              `json:"bot_id"`
	BotName              string                 `json:"bot_name"`
	ProjectID            domain.ID              `json:"project_id,omitempty"`
	ProjectName          string                 `json:"project_name,omitempty"`
	ReadOnly             bool                   `json:"read_only,omitempty"`
	Handoff              bool                   `json:"handoff,omitempty"`
	Branch               *remoteBranch          `json:"branch,omitempty"`
}

type remoteMessage struct {
	SubareaID          domain.ID                   `json:"subarea_id,omitempty"`
	TaskID             domain.ID                   `json:"task_id,omitempty"`
	ReplyToMessageID   domain.ID                   `json:"reply_to_message_id,omitempty"`
	RecipientMemberIDs []domain.ID                 `json:"recipient_member_ids,omitempty"`
	Route              *domain.MessageRouteReceipt `json:"route,omitempty"`
	ID                 domain.ID                   `json:"id"`
	ProjectID          *domain.ID                  `json:"project_id,omitempty"`
	ChannelID          domain.ID                   `json:"channel_id,omitempty"`
	DirectChatID       domain.ID                   `json:"direct_chat_id,omitempty"`
	SenderID           domain.ID                   `json:"sender_id"`
	InheritedAuthor    string                      `json:"inherited_author,omitempty"`
	SourceKind         domain.SourceKind           `json:"source_kind"`
	Content            string                      `json:"content"`
	Sequence           int64                       `json:"sequence"`
	CreatedAt          time.Time                   `json:"created_at"`
}

type remoteActivity struct {
	MessageID domain.ID       `json:"message_id,omitempty"`
	TurnID    domain.ID       `json:"turn_id,omitempty"`
	State     domain.RunState `json:"state,omitempty"`
	Text      string          `json:"text,omitempty"`
}

type remoteRun struct {
	TeamHostID domain.ExecutionNodeID `json:"team_host_id,omitempty"`
	MemberID   domain.ID              `json:"member_id,omitempty"`
	ID         domain.ID              `json:"id"`
	State      domain.RunState        `json:"state"`
	MemberName string                 `json:"member_name,omitempty"`
}

func remotePage[T, V any](page domain.Page[T], project func(T) V) domain.Page[V] {
	items := make([]V, len(page.Items))
	for i, item := range page.Items {
		items[i] = project(item)
	}
	return domain.Page[V]{Items: items, NextCursor: page.NextCursor}
}

func chatSummary(c domain.DirectChat) remoteChat {
	chat := remoteChat{ID: c.ID, Title: c.Title, BotID: c.BotID, BotName: c.BotName,
		ProjectID: c.ProjectID, ProjectName: c.ProjectName, ReadOnly: c.ReadOnly || c.Handoff, Handoff: c.Handoff && !c.ReadOnly}
	if b := c.Branch; b != nil {
		chat.Branch = &remoteBranch{SourceTitle: b.SourceTitle, AnchorMessageID: b.AnchorMessageID}
	}
	return chat
}

func visibleChat(c domain.DirectChat) remoteChat {
	chat := chatSummary(c)
	chat.Unread, chat.ThroughMessageID = &c.Unread, c.ThroughMessageID
	chat.LastMessageID, chat.FirstUnreadMessageID = c.LastMessageID, c.FirstUnreadMessageID
	if c.Branch != nil {
		chat.Branch.Source, chat.Branch.MessageCount = c.Branch.Source, c.Branch.MessageCount
	}
	return chat
}

func visibleBotChat(q request, c domain.DirectChat) remoteChat {
	chat := visibleChat(c)
	chat.TeamHostID = remoteTeamHost(q.ctx)
	return chat
}

func visibleOutcomes(outcomes []domain.RecipientDeliveryOutcome) []domain.RecipientDeliveryOutcome {
	out := slices.Clone(outcomes)
	for i := range out {
		out[i].Reason = ""
	}
	return out
}

func messageSummary(m domain.Message) remoteMessage {
	message := remoteMessage{
		ID: m.ID, ChannelID: m.ChannelID, DirectChatID: m.DirectChatID,
		SenderID: m.SenderID, InheritedAuthor: m.InheritedAuthor, SourceKind: m.SourceKind,
		Content: m.Content, Sequence: m.Sequence, CreatedAt: m.CreatedAt,
	}
	if m.ProjectID != "" {
		message.ProjectID = &m.ProjectID
	}
	return message
}

func visibleMessage(m domain.Message) remoteMessage {
	message := messageSummary(m)
	message.ProjectID, message.SubareaID, message.TaskID = &m.ProjectID, m.SubareaID, m.TaskID
	message.ReplyToMessageID, message.RecipientMemberIDs = m.ReplyToMessageID, m.RecipientMemberIDs
	if r := m.Route; r != nil && r.Status != "" {
		message.Route = &domain.MessageRouteReceipt{Status: r.Status, Archived: r.Archived,
			WorkInputState: r.WorkInputState, RecipientMemberIDs: r.RecipientMemberIDs,
			DeliveryOutcomes: visibleOutcomes(r.DeliveryOutcomes), SteerState: r.SteerState, QueueState: r.QueueState}
	}
	return message
}

func remoteRead[R any](pattern, fields string, call func(request) (R, error)) Route {
	return read(pattern, fields, func(q request) (R, error) {
		result, err := call(q)
		if err != nil {
			return result, resolveProblem(err).Code
		}
		return result, nil
	})
}

func remoteReadRoutes(s domain.Service) []Route {
	return remoteChatRoutes(s, false)
}

func remoteRoutes(s domain.Service) []Route {
	routes := remoteChatRoutes(s, true)
	if terminals, ok := s.(domain.TerminalService); ok {
		routes = append(routes, terminalRoutes(terminals, s, true)...)
	}
	routes = append(routes, remoteOperations(s)...)
	routes = append(routes, remoteWrites(s)...)
	return append(routes, remoteReceiptRoutes(s)...)
}

func remoteChatRoutes(s domain.Service, workspace bool) []Route {
	chat, message := chatSummary, messageSummary
	historyFields := pageFields
	if workspace {
		chat, message = visibleChat, visibleMessage
		historyFields += " after_sequence message_id"
	}
	history := func(q request) (domain.Page[remoteMessage], error) {
		page, err := s.History(q.ctx, q.scope, q.history)
		return remotePage(page, message), err
	}
	routes := []Route{
		remoteRead("/api/v1/projects", pageFields, func(q request) (domain.Page[remoteProject], error) {
			page, err := s.Projects(q.ctx, q.page)
			return remotePage(page, func(p domain.Project) remoteProject {
				project := remoteProject{ID: p.ID, Name: p.Name}
				if workspace {
					project.ArchivedAt = p.ArchivedAt
				}
				return project
			}), err
		}),
		remoteRead("/api/v1/conversations", "", func(q request) (remoteConversations, error) {
			index, err := s.Conversations(q.ctx)
			items := make([]remoteConversation, len(index.Items))
			for i, item := range index.Items {
				items[i] = remoteConversation{DirectChatID: item.DirectChatID, Pinned: item.Pinned, LastMessageAt: item.LastMessageAt}
				if c := item.Channel; c != nil {
					items[i].Channel = &remoteChannel{BotGroup: remoteTeamHost(q.ctx) != "" && c.BotGroup, ID: c.ID, ProjectID: c.ProjectID, Name: c.Name, ArchivedAt: c.ArchivedAt}
				}
			}
			if !workspace {
				return remoteConversations{Items: items}, err
			}
			host := remoteTeamHost(q.ctx)
			bots := make([]remotePrimaryBot, len(index.Bots))
			for i, b := range index.Bots {
				bots[i] = remotePrimaryBot{TeamHostID: host, ID: b.ID, Name: b.Name, PrimaryChatID: b.PrimaryChatID, PrimaryUnavailable: b.PrimaryUnavailable}
				if host != "" {
					bots[i].Avatar = &b.Avatar
					bots[i].Name = domain.PublicBotText(b.Name)
					bots[i].PublicRole = domain.PublicBotText(b.PublicRole)
				}
			}
			return remoteConversations{TeamHostID: host, Items: items, Bots: bots}, err
		}),
		remoteRead(directChatsPath, pageFields, func(q request) (domain.Page[remoteChat], error) {
			page, err := s.DirectChats(q.ctx, q.page)
			return remotePage(page, chat), err
		}),
		remoteRead(messagesPath, historyFields+" subarea_id", history),
		remoteRead(directChatPath+"/messages", historyFields, func(q request) (domain.Page[remoteMessage], error) {
			page, err := s.DirectHistory(q.ctx, q.id("chat"), q.history)
			return remotePage(page, message), err
		}),
		remoteRead(directChatPath+"/activity", "", func(q request) (remoteActivity, error) {
			a, err := s.DirectActivity(q.ctx, q.id("chat"))
			return remoteActivity{MessageID: a.MessageID, TurnID: a.TurnID, State: a.State, Text: a.Text}, err
		}),
		remoteRead("/api/v1/me/agent-runs", pageFields+" "+scopeFields, func(q request) (domain.Page[remoteRun], error) {
			if q.scope.ProjectID == "" || q.scope.ChannelID == "" {
				return domain.Page[remoteRun]{}, domain.Invalid
			}
			page, err := s.AgentRuns(q.ctx, q.scope, "", q.page)
			var host domain.ExecutionNodeID
			if remoteTeamHost(q.ctx) != "" && len(page.Items) > 0 {
				host, _ = teamGroupHost(s, q)
			}
			return remotePage(page, func(run domain.AgentRun) remoteRun {
				result := remoteRun{ID: run.ID, State: run.State, MemberName: domain.PublicBotText(run.MemberName)}
				if host != "" && run.Scope == q.scope {
					result.TeamHostID = host
					result.MemberID = run.MemberID
				}
				return result
			}), err
		}),
	}
	if workspace {
		routes = append(routes, remoteRead(channelPath+"/history", historyFields+" subarea_id", history))
	}
	return routes
}
