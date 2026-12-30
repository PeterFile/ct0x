package httpapi

import (
	"context"
	"io/fs"
	"net/http"
	"strings"

	"agentworkspace/internal/domain"
)

type remoteBot struct {
	PublicRole string                 `json:"public_role,omitempty"`
	TeamHostID domain.ExecutionNodeID `json:"team_host_id,omitempty"`
	ID         domain.ID              `json:"id"`
	Name       string                 `json:"name"`
	domain.BotModel
}

type remoteMember struct {
	domain.Scope
	ID     domain.ID           `json:"id"`
	BotID  domain.ID           `json:"bot_id,omitempty"`
	TaskID domain.ID           `json:"task_id,omitempty"`
	Name   string              `json:"name"`
	Status domain.MemberStatus `json:"status"`
}

type remoteInboxMessage struct {
	remoteMessage
	SenderName string `json:"sender_name"`
}

type remoteTaskDetails struct {
	domain.Task
	Startable       bool `json:"startable"`
	HandoverPending bool `json:"handover_pending,omitempty"`
}

func visibleTask(t domain.Task) domain.Task {
	t.RepositoryIDs = nil
	t.Preview = nil
	return t
}

func visibleDecision(d domain.Decision) domain.Decision {
	d.MandateID, d.AssignmentID, d.AuthorityGeneration = "", "", 0
	d.Question.PolicyRevision, d.Question.RequestedTask = 0, nil
	if d.Question.Permission {
		if before, rest, ok := strings.Cut(d.Question.Facts, "\n工作目录 "); ok {
			_, command, found := strings.Cut(rest, "\n命令 ")
			d.Question.Facts = ""
			if found {
				d.Question.Facts = before + "\n工作目录已隐藏\n命令 " + command
			}
		}
	}
	return d
}

type remoteWorkspace struct{ domain.Service }

func (s remoteWorkspace) WorkspaceChanges(ctx context.Context, project domain.ID) (domain.WorkspaceChanges, error) {
	snap, err := s.Service.WorkspaceChanges(ctx, project)
	if err != nil {
		return domain.WorkspaceChanges{}, resolveProblem(err).Code
	}
	files := make([]domain.WorkspaceFileChange, 0, len(snap.Files))
	for _, f := range snap.Files {
		if !remoteFileName(f.Path) || f.OldPath != "" && !remoteFileName(f.OldPath) {
			snap.Partial = true
			continue
		}
		f.Preview = nil
		files = append(files, f)
	}
	snap.Files = files
	return snap, nil
}

func remoteFileName(name string) bool {
	return fs.ValidPath(name) && bounded(name, 4096) && name != "." && !strings.ContainsAny(name, "\\:")
}

func remoteOperations(s domain.Service) []Route {
	workspace := remoteWorkspace{s}
	return []Route{
		{http.MethodGet, eventsPath, eventStream(s, true)},
		{http.MethodGet, workspaceChangesStreamPath, workspaceChangesStream(workspace)},
		remoteRead(workspaceChangesPath, "", func(q request) (domain.WorkspaceChanges, error) {
			return workspace.WorkspaceChanges(q.ctx, q.id("project"))
		}),
		remoteRead("/api/v1/bots", pageFields, func(q request) (domain.Page[remoteBot], error) {
			page, err := s.Bots(q.ctx, q.page)
			return remotePage(page, func(b domain.Bot) remoteBot {
				bot := remoteBot{TeamHostID: remoteTeamHost(q.ctx), ID: b.ID, Name: b.Name, BotModel: b.BotModel}
				if bot.TeamHostID != "" {
					bot.Name = domain.PublicBotText(b.Name)
					bot.PublicRole = domain.PublicBotText(b.PublicRole)
				}
				return bot
			}), err
		}),
		remoteRead(channelPath+"/members", pageFields, func(q request) (domain.Page[remoteMember], error) {
			page, err := s.Members(q.ctx, q.scope, q.page)
			return remotePage(page, func(m domain.Member) remoteMember {
				if remoteTeamHost(q.ctx) != "" && m.BotID != "" {
					m.Name = domain.PublicBotText(m.Name)
				}
				return remoteMember{Scope: q.scope, ID: m.ID, BotID: m.BotID, TaskID: m.TaskID, Name: m.Name, Status: m.Status}
			}), err
		}),
		remoteRead(channelPath+"/tasks", pageFields, func(q request) (domain.Page[domain.Task], error) {
			page, err := s.Tasks(q.ctx, q.scope, q.page)
			return remotePage(page, visibleTask), err
		}),
		remoteRead(taskPath, "", func(q request) (remoteTaskDetails, error) {
			d, err := s.Task(q.ctx, q.scope, q.id("task"))
			return remoteTaskDetails{Task: visibleTask(d.Task), Startable: d.Startable, HandoverPending: d.HandoverPending}, err
		}),
		remoteRead("/api/v1/me/inbox", "", func(q request) ([]domain.InboxChannel, error) {
			return s.Inbox(q.ctx)
		}),
		remoteRead(channelPath+"/inbox", pageFields+" mentions subarea_id", func(q request) (domain.Page[remoteInboxMessage], error) {
			mentions := q.query.Get("mentions")
			if mentions != "" && mentions != "false" && mentions != "true" {
				return domain.Page[remoteInboxMessage]{}, domain.Invalid
			}
			page, err := s.InboxMessages(q.ctx, q.scope, domain.ID(q.query.Get("subarea_id")), mentions == "true", q.page)
			return remotePage(page, func(m domain.InboxMessage) remoteInboxMessage {
				return remoteInboxMessage{remoteMessage: visibleMessage(m.Message), SenderName: domain.PublicBotText(m.SenderName)}
			}), err
		}),
		remoteRead("/api/v1/me/pending-decisions", pageFields+" "+scopeFields+" status", func(q request) (domain.Page[domain.Decision], error) {
			get := s.PendingDecisions
			switch q.query.Get("status") {
			case "", string(domain.DecisionOpen):
			case string(domain.DecisionAnswered):
				get = s.DecisionReceipts
			default:
				return domain.Page[domain.Decision]{}, domain.Invalid
			}
			page, err := get(q.ctx, q.scope, q.page)
			return remotePage(page, visibleDecision), err
		}),
		remoteRead(directChatPath+"/decisions", pageFields, func(q request) (domain.Page[domain.Decision], error) {
			page, err := s.DirectDecisions(q.ctx, q.id("chat"), q.page)
			return remotePage(page, visibleDecision), err
		}),
		remoteRead(directChatPath+"/attachments/{attachment}/content", "", func(q request) (domain.AttachmentContent, error) {
			return s.DirectAttachmentContent(q.ctx, q.id("chat"), q.id("attachment"))
		}),
		remoteRead(channelPath+"/attachments/{attachment}/content", "", func(q request) (domain.AttachmentContent, error) {
			return s.AttachmentContent(q.ctx, q.scope, q.id("attachment"))
		}),
	}
}

func remoteEvent(t domain.EventType) bool {
	switch t {
	case domain.EventProject, domain.EventChannel, domain.EventMessage, domain.EventDelivery,
		domain.EventMember, domain.EventTurn, domain.EventTask, domain.EventInbox, domain.EventDecision,
		domain.EventBot, domain.EventDirectChat, domain.EventReset, "terminal":
		return true
	}
	return false
}
