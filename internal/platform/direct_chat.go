package platform

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

type directTarget struct {
	bot     domain.Bot
	project domain.Project
	node    *executionNode
}

func (s *Service) directTarget(r domain.Reader, in domain.DirectChatInput) (target directTarget, err error) {
	target.bot, err = r.Bot(in.BotID)
	if err != nil {
		return target, err
	}
	workspace, err := r.Workspace()
	if err != nil {
		return target, err
	}
	node, err := r.DefaultExecutionNode()
	if err != nil {
		return target, err
	}
	if node != s.defaultNode || target.bot.WorkspaceID != workspace.ID {
		return target, domain.Forbidden
	}
	target.node, err = s.executionNode(node)
	if err != nil || in.ProjectID == "" {
		return target, err
	}
	project, err := r.Project(in.ProjectID)
	if err != nil {
		return target, err
	}
	if project.WorkspaceID != workspace.ID || project.NodeID != node {
		return target, domain.Problem{Code: domain.Forbidden, Message: "私聊只支持当前工作区的本机项目"}
	}
	if project.ArchivedAt != nil {
		return target, archivedScope
	}
	if project.RootPath != "" {
		if _, err := checkedNodeRoot(target.node.ResolveRoot, project.RootPath, project.RootResourceKey); err != nil {
			return target, err
		}
		if err := s.validateProjectRoot(node, project.RootPath); err != nil {
			return target, err
		}
	}
	target.project = project
	return target, nil
}

func (s *Service) newDirectTarget(r domain.Reader, in domain.DirectChatInput) (directTarget, error) {
	target, err := s.directTarget(r, in)
	if err == nil && target.project.Unassigned {
		return directTarget{}, unassignedProject
	}
	return target, err
}

func (s *Service) DirectChats(ctx context.Context, q domain.PageQuery) (domain.Page[domain.DirectChat], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.DirectChat], error) { return r.DirectChats(q) })
}

func validDirectTitle(title string) bool {
	return utf8.ValidString(title) && utf8.RuneCountInString(title) <= 120 && strings.IndexFunc(title, unicode.IsControl) < 0
}

func newDirectChat(in domain.DirectChatInput, target directTarget) domain.DirectChat {
	at := now()
	return domain.DirectChat{DirectChatInput: in, ID: newID(), BotName: target.bot.Name, BotAvatar: target.bot.Avatar,
		ProjectName: target.project.Name, OwnerID: domain.LocalUser, WorkspaceID: target.bot.WorkspaceID, NodeID: target.node.ID,
		CreatedAt: at, UpdatedAt: at, Session: domain.DirectSession{ID: newID(), Generation: 1}}
}

func (s *Service) CreateDirectChat(ctx context.Context, in domain.DirectChatInput, m domain.Mutation) (domain.DirectChat, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.BotID == "" || !validDirectTitle(in.Title) {
		return domain.DirectChat{}, domain.Invalid
	}
	var target directTarget
	return guardedMutation(ctx, s, "create_direct_chat", domain.LocalUser, "workspace", m, func(tx domain.Transaction) error {
		var err error
		target, err = s.newDirectTarget(tx, in)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.DirectChat, error) {
		if in.Title == "" {
			in.Title = target.bot.Name
		}
		chat := newDirectChat(in, target)
		emit(events, domain.EventDirectChat, domain.Scope{}, chat.ID)
		return chat, tx.InsertDirectChat(chat)
	})
}

func (s *Service) readableDirectChat(r domain.Reader, id domain.ID) (domain.DirectChat, error) {
	c, err := r.DirectChat(id)
	if err != nil {
		return c, err
	}
	if c.NodeID != s.defaultNode || c.OwnerID != domain.LocalUser || c.WorkspaceID == "" || c.ID != id ||
		!c.ReadOnly && (c.Session.Generation < 1 || c.Session.ID == "") {
		return domain.DirectChat{}, domain.Forbidden
	}
	return c, nil
}

func (s *Service) directChat(r domain.Reader, id domain.ID) (domain.DirectChat, error) {
	c, err := s.activeDirectChat(r, id)
	if err == nil && c.Handoff {
		return domain.DirectChat{}, domain.Problem{Code: domain.Forbidden, Message: "交接会话仅供核对，请在原私聊继续"}
	}
	return c, err
}

func (s *Service) activeDirectChat(r domain.Reader, id domain.ID) (domain.DirectChat, error) {
	c, err := s.readableDirectChat(r, id)
	if err == nil && c.ReadOnly {
		return domain.DirectChat{}, domain.Problem{Code: domain.Forbidden, Message: "关联项目已永久删除，此私聊仅能查看历史消息，不能发送或访问附件"}
	}
	return c, err
}

func mutateDirect[T any](ctx context.Context, s *Service, id domain.ID, op string, m domain.Mutation, change func(domain.Transaction, *[]domain.Event, domain.DirectChat) (T, error)) (T, error) {
	var c domain.DirectChat
	return guardedMutation(ctx, s, op, domain.LocalUser, id, m, func(tx domain.Transaction) error {
		var err error
		c, err = s.activeDirectChat(tx, id)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (T, error) {
		return change(tx, events, c)
	})
}

func (s *Service) DirectHistory(ctx context.Context, id domain.ID, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Message], error) {
		c, err := s.readableDirectChat(r, id)
		if err != nil {
			return domain.Page[domain.Message]{}, err
		}
		if q.AfterSequence < 0 || q.MessageID != "" && (q.AfterSequence > 0 || q.Before != "") ||
			q.SubareaID != nil && *q.SubareaID != "" || q.Text != "" || q.Fuzzy || q.ThroughSequence != 0 || len(q.SourceKinds) > 0 {
			return domain.Page[domain.Message]{}, domain.Invalid
		}
		page, err := r.DirectHistory(id, q)
		if err == nil && remote.DeviceID(ctx) == "" && !c.ReadOnly && c.Branch == nil {
			err = r.DirectBotParts(id, page.Items)
		}
		if remote.DeviceID(ctx) != "" || c.ReadOnly || c.Branch != nil {
			for i := range page.Items {
				page.Items[i].RelayID = ""
				page.Items[i].RelayRequest = false
			}
		}
		return page, err
	})
}

func (s *Service) ReadDirectChat(ctx context.Context, id domain.ID, in domain.DirectReadInput, m domain.Mutation) (domain.DirectChat, error) {
	if in.ThroughMessageID == "" {
		return domain.DirectChat{}, domain.Invalid
	}
	var c domain.DirectChat
	return guardedMutation(ctx, s, "read_direct_chat", domain.LocalUser, id, m, func(tx domain.Transaction) error {
		var err error
		c, err = s.readableDirectChat(tx, id)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.DirectChat, error) {
		msg, err := tx.DirectMessage(id, in.ThroughMessageID)
		if err != nil {
			return domain.DirectChat{}, err
		}
		if err := tx.MarkDirectRead(id, msg.Sequence); err != nil {
			return domain.DirectChat{}, err
		}
		updated, err := tx.DirectChat(id)
		if err == nil && c.ThroughMessageID != updated.ThroughMessageID {
			emit(events, domain.EventDirectChat, domain.Scope{}, id)
		}
		return updated, err
	})
}

func (s *Service) UploadDirectAttachment(ctx context.Context, id domain.ID, name string, body io.Reader, key string) (domain.Attachment, error) {
	if _, err := view(ctx, s, func(r domain.Reader) (domain.DirectChat, error) { return s.directChat(r, id) }); err != nil {
		return domain.Attachment{}, err
	}
	file, m, err := s.storeUpload(ctx, name, body, key)
	if err != nil {
		return domain.Attachment{}, err
	}
	return mutateDirect(ctx, s, id, "upload_direct_attachment", m, func(tx domain.Transaction, _ *[]domain.Event, c domain.DirectChat) (domain.Attachment, error) {
		file.DirectChatID, file.ProjectID = id, c.ProjectID
		return file, tx.InsertDirectAttachment(file)
	})
}

func (s *Service) DirectAttachmentContent(ctx context.Context, id, fileID domain.ID) (domain.AttachmentContent, error) {
	s.workspaceAdmission.RLock()
	defer s.workspaceAdmission.RUnlock()
	file, err := view(ctx, s, func(r domain.Reader) (domain.Attachment, error) {
		if _, err := s.directChat(r, id); err != nil {
			return domain.Attachment{}, err
		}
		return r.DirectAttachment(id, fileID)
	})
	if err != nil {
		return domain.AttachmentContent{}, err
	}
	return s.attachmentPage(ctx, file, 0, max(1, int(file.Size)))
}

var chatFileLink = regexp.MustCompile(`/api/v1/(?:direct-chats/[^/\s]+|projects/[^/\s]+/channels/[^/\s]+)/attachments/[^/\s]+/content`)

func bindDirectFiles(tx domain.Transaction, msg domain.Message, ids []domain.ID) error {
	links := map[string]bool{}
	for _, id := range ids {
		path := "/api/v1/direct-chats/" + string(msg.DirectChatID) + "/attachments/" + string(id) + "/content"
		if links[path] || !strings.Contains(msg.Content, path) {
			return domain.Invalid
		}
		links[path] = true
		if err := tx.BindDirectAttachment(msg.DirectChatID, id, msg.ID); err != nil {
			return err
		}
	}
	for _, path := range chatFileLink.FindAllString(msg.Content, -1) {
		if !links[path] {
			return domain.Forbidden
		}
	}
	return nil
}

func (s *Service) admitDirectMessage(ctx context.Context, r domain.Reader, c domain.DirectChat, turn domain.ID, files bool) (*directAdmission, error) {
	a, err := s.directAdmission(ctx, r, c, turn, files)
	if err != nil {
		return nil, err
	}
	_, err = directBudget(r, c.ProjectID, a.route, now())
	return &a, err
}

func (s *Service) SendDirectMessage(ctx context.Context, id domain.ID, in domain.DirectMessageInput, m domain.Mutation) (domain.MessageResult, error) {
	var c domain.DirectChat
	var admission *directAdmission
	turn := newID()
	return guardedMutation(ctx, s, "send_direct_message", domain.LocalUser, id, m, func(tx domain.Transaction) error {
		var err error
		c, err = s.directChat(tx, id)
		if err == nil && c.Branch != nil && c.Branch.Worktree != nil {
			admission, err = s.admitDirectMessage(ctx, tx, c, turn, len(in.AttachmentIDs) > 0)
		}
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.MessageResult, error) {
		return s.enqueueDirectMessage(ctx, tx, events, c, in, turn, admission, directInputOrigin(ctx, in))
	})
}

func checkDirectOutcome(r domain.Reader, chat domain.ID) error {
	current, err := r.DirectActivity(chat)
	if err == nil && current.State == domain.RunUnknown {
		return domain.Problem{Code: domain.Conflict, Message: "上一轮的执行结果尚未确认，暂时无法继续此私聊"}
	}
	return err
}

func (s *Service) enqueueDirectMessage(ctx context.Context, tx domain.Transaction, events *[]domain.Event, c domain.DirectChat, in domain.DirectMessageInput, turn domain.ID, admission *directAdmission, origin domain.DirectInputOrigin) (domain.MessageResult, error) {
	id := c.ID
	out := domain.MessageResult{Deliveries: []domain.Delivery{}}
	if err := validateMessageInput(domain.MessageInput{Content: in.Content, AttachmentIDs: in.AttachmentIDs}); err != nil {
		return out, err
	}
	var quote domain.Message
	var err error
	if in.ReplyToMessageID != "" {
		quote, err = tx.DirectMessage(id, in.ReplyToMessageID)
		if err != nil {
			return out, err
		}
	}
	if err := checkDirectOutcome(tx, id); err != nil {
		return out, err
	}
	msg := quotedMessage(domain.Scope{ProjectID: c.ProjectID}, domain.LocalUser, domain.SourceUser, in.Content, quote)
	msg.DirectChatID = id
	msg, err = tx.InsertDirectMessage(msg)
	if err != nil {
		return out, err
	}
	if err := bindDirectFiles(tx, msg, in.AttachmentIDs); err != nil {
		return out, err
	}
	if admission == nil || !admission.browserQuestion {
		if handled, err := s.recordDirectLookup(tx, c, msg, origin, in); err != nil {
			return out, err
		} else if handled {
			msg.HasBotLookup = true
			out.Message = msg
			emit(events, domain.EventDirectChat, domain.Scope{}, id)
			return out, nil
		}
		if handled, err := s.directHandoffCommand(ctx, tx, events, c, origin, in, msg); handled {
			if err == nil {
				out.Message, err = tx.DirectMessage(id, msg.ID)
			}
			return out, err
		}
	}
	if admission == nil {
		admission, err = s.admitDirectMessage(ctx, tx, c, turn, len(in.AttachmentIDs) > 0)
		if err != nil {
			return out, err
		}
	}
	files, err := tx.DirectMessageFiles(id, msg.ID)
	if err != nil {
		return out, err
	}
	routine, handled, err := s.routineRequest(ctx, tx, c, admission, msg, in, origin)
	if err != nil {
		return out, err
	}
	if handled {
		emit(events, domain.EventDirectChat, domain.Scope{}, id)
		out.Message = msg
		return out, nil
	}
	packet := directInput(admission.bot, admission.project, msg, files)
	if _, err := packet.base(tx, c, 0); err != nil {
		return out, err
	}
	if err := tx.EnqueueDirectTurn(turn, msg); err != nil {
		return out, err
	}
	taskKey := directTaskKey(c, origin, in)
	if routine.Action != "" {
		taskKey = ""
	} else if taskKey != "" && routineCadence.MatchString(routineTrim(in.Content)) && validRoutineZone(in.Timezone) {
		routine.Timezone = in.Timezone
	}
	if routine.Timezone != "" {
		if err := tx.RecordDirectRoutineInput(turn, routine); err != nil {
			return out, err
		}
	}
	if err := tx.RecordDirectInput(turn, origin, taskKey); err != nil {
		return out, err
	}
	emit(events, domain.EventDirectChat, domain.Scope{}, id)
	out.Message = msg
	return out, nil
}

func (s *Service) DirectActivity(ctx context.Context, id domain.ID) (domain.DirectActivity, error) {
	a, err := view(ctx, s, func(r domain.Reader) (domain.DirectActivity, error) {
		c, err := s.readableDirectChat(r, id)
		if err != nil || c.ReadOnly {
			return domain.DirectActivity{}, err
		}
		a, err := r.DirectActivity(id)
		if err == nil && !c.Handoff {
			a.Handoffs, err = r.PendingHandoffs(id)
			for i, item := range a.Handoffs {
				if privateHandoff(item) {
					a.Handoffs[i].Blocked = true
					a.Handoffs[i].Content = ""
					a.Handoffs[i].RecipientName = publicHandoffText(item.RecipientName)
					continue
				}
				h, err := r.BotHandoff(id, item.ID)
				if err != nil {
					return domain.DirectActivity{}, err
				}
				if _, err := s.pendingHandoffTarget(ctx, r, c, h); err != nil {
					var code domain.Code
					if !errors.As(err, &code) || code == domain.Internal {
						return domain.DirectActivity{}, err
					}
					a.Handoffs[i] = domain.HandoffPreview{ID: item.ID, Blocked: true, RecipientChanged: true}
				}
			}
		}
		return a, err
	})
	if err == nil && (a.State == domain.RunStarting || a.State == domain.RunRunning) {
		if stream, ok := s.directStreams.Load(a.TurnID); ok {
			a = stream.(*directStream).snapshot(a)
		}
	}
	return a, err
}
