package platform

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func (s *Service) CorrectThread(ctx context.Context, scope domain.Scope, in domain.ThreadCorrectionInput, m domain.Mutation) (domain.ThreadCorrection, error) {
	return mutate(ctx, s, "correct_thread", domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.ThreadCorrection, error) {
		target, err := tx.Message(scope, in.MessageID)
		if err != nil {
			return domain.ThreadCorrection{}, err
		}
		channel := domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}
		destination, err := threadScope(tx, channel, in.ThreadID)
		if err != nil || in.ThreadID == "" {
			if err == nil {
				err = domain.Invalid
			}
			return domain.ThreadCorrection{}, err
		}
		content := strings.TrimSpace(in.Reason)
		if content == "" {
			content = "修正话题归属"
		}
		command, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: destination, SenderID: domain.LocalUser, SourceKind: domain.SourcePolicy, Content: content, CreatedAt: now()})
		if err != nil {
			return domain.ThreadCorrection{}, err
		}
		c, err := tx.InsertCorrection(domain.ThreadCorrection{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, ThreadCorrectionInput: in, CreatedAt: command.CreatedAt}, command.ID)
		if err != nil {
			return c, err
		}
		affected := []domain.ID{destination.ThreadID}
		if target.EffectiveThreadID != destination.ThreadID {
			affected = append(affected, target.EffectiveThreadID)
		}
		for _, thread := range affected {
			ts := destination
			ts.ThreadID = thread
			for q := (domain.PageQuery{Limit: 100}); ; {
				page, err := tx.Sessions(ts, q)
				if err != nil {
					return c, err
				}
				for _, session := range page.Items {
					session.ContextRevision, session.UpdatedAt = "corrected:"+string(command.ID), now()
					if err := tx.SaveSession(session); err != nil {
						return c, err
					}
				}
				if page.NextCursor == "" {
					break
				}
				q.Before = page.NextCursor
			}
		}
		emit(events, domain.EventMessage, destination, command.ID)
		emit(events, domain.EventThread, destination, target.ID)
		if target.EffectiveThreadID != destination.ThreadID {
			previous := destination
			previous.ThreadID = target.EffectiveThreadID
			emit(events, domain.EventThread, previous, target.ID)
			if err := withdrawCorrectedAuthorizations(tx, events, previous, target.ID, c.CreatedAt); err != nil {
				return c, err
			}
		}
		return c, nil
	})
}

const maxChatMessageBytes = 256 << 10

func validMessageInput(in domain.MessageInput) bool {
	return len(in.Content) <= maxChatMessageBytes && utf8.ValidString(in.Content) && strings.TrimSpace(in.Content) != "" &&
		len(in.RecipientMemberIDs) <= 64 &&
		(in.Routing == "" || in.Routing == domain.RouteDefault || in.Routing == domain.RoutePublic || in.Routing == domain.RouteDirect)
}

func (s *Service) SendMessage(ctx context.Context, scope domain.Scope, in domain.MessageInput, m domain.Mutation) (domain.MessageResult, error) {
	if in.Routing != domain.RoutePublic && in.Routing != domain.RouteDirect {
		return s.sendRoutedMessage(ctx, scope, in, m)
	}
	release := s.lockMessageRoute(scope)
	defer release()
	return mutate(ctx, s, messageRouteOperation, domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.MessageResult, error) {
		return sendMessage(tx, events, scope, in, domain.LocalUser, domain.SourceUser)
	})
}

func sendMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.MessageInput, actor domain.ID, kind domain.SourceKind) (domain.MessageResult, error) {
	out := domain.MessageResult{Deliveries: []domain.Delivery{}}
	direct := in.Routing == domain.RouteDirect && kind == domain.SourceUser && actor == domain.LocalUser
	if !validMessageInput(in) || (in.Routing != domain.RoutePublic && !direct) {
		return out, domain.Invalid
	}
	if scope.ThreadID != "" && in.ThreadID != "" && scope.ThreadID != in.ThreadID {
		return out, domain.Forbidden
	}
	quote, err := loadRouteQuote(tx, scope, in.ReplyToMessageID)
	if err != nil {
		return out, err
	}
	if in.ThreadID != "" {
		scope.ThreadID = in.ThreadID
	}
	if kind == domain.SourceMember && quote.SourceKind == domain.SourceMember {
		sources := []domain.Message{quote}
		if _, err := sanitizePreparationMessages(tx, scope, sources); err != nil {
			return out, err
		}
		quote = sources[0]
	}
	if kind == domain.SourceUser && scope.ThreadID == "" {
		scope.ThreadID = quote.EffectiveThreadID
	}
	scope, err = threadScope(tx, scope, scope.ThreadID)
	if err != nil {
		return out, err
	}
	var recipients []domain.ID
	if direct {
		recipients, err = routeTrustedRecipients(tx, scope, in.RecipientMemberIDs, quote)
		if err != nil {
			return out, err
		}
		if len(recipients) == 0 {
			return out, domain.Invalid
		}
	}
	out.Message, err = insertChatMessage(tx, events, newID(), scope, actor, kind, in.Content, quote, false)
	if err != nil {
		return out, err
	}
	handled, err := beginUserDiscussion(tx, events, &out, recipients)
	if handled || err != nil {
		return out, err
	}
	for _, recipient := range recipients {
		delivery, err := enqueue(tx, events, out.Message, recipient, domain.Wakeup{Reason: "message"})
		if err != nil {
			return out, err
		}
		out.Deliveries = append(out.Deliveries, delivery)
	}
	return out, nil
}

func insertChatMessage(tx domain.Transaction, events *[]domain.Event, id domain.ID, scope domain.Scope, actor domain.ID, kind domain.SourceKind, content string,
	quote domain.Message, hold bool) (domain.Message, error) {
	excerpt := []rune(quote.Content)
	excerpt = excerpt[:min(len(excerpt), 240)]
	m, err := tx.InsertMessage(domain.Message{ID: id, Scope: scope, SenderID: actor, SourceKind: kind, Content: content,
		ReplyToMessageID: quote.ID, QuoteExcerpt: string(excerpt), QuotedSourceKind: quote.SourceKind, CreatedAt: now(), WorkHold: hold})
	if err == nil {
		emit(events, domain.EventMessage, scope, m.ID)
	}
	return m, err
}

func (s *Service) commitRoutedMessage(tx domain.Transaction, events *[]domain.Event, envelope messageRouteEnvelope, id domain.ID, result messageRouteEvaluation) (domain.MessageResult, error) {
	out := domain.MessageResult{Deliveries: []domain.Delivery{}}
	facts := messageRouteFacts{Proposal: result.Proposal, Route: domain.MessageRouteReceipt{Status: domain.MessageRouteResolved}}
	if result.Proposal == nil {
		facts.Route = domain.MessageRouteReceipt{Status: domain.MessageRouteUnavailable, Detail: result.Failure}
	} else if detail := routeClarification(*result.Proposal); detail != "" {
		facts.Route = domain.MessageRouteReceipt{Status: domain.MessageRouteClarification, Detail: detail}
	}
	channel := domain.Scope{ProjectID: envelope.Scope.ProjectID, ChannelID: envelope.Scope.ChannelID}
	scope, quote, err := resolveMessageRouteScope(tx, channel, envelope, facts)
	if err != nil {
		return out, err
	}
	var constraintTask domain.ID
	if facts.Route.Status == domain.MessageRouteResolved && result.Proposal.Intent == routeproposal.AddConstraint {
		tasks, err := tx.ThreadTasks(scope)
		if err != nil {
			return out, err
		}
		var eligible []domain.ID
		for _, t := range tasks {
			if (t.Status == domain.TaskOpen || t.Status == domain.TaskSubmitted) && t.AssigneeMemberID != "" &&
				(len(envelope.Snapshot.Recipients) == 0 || slices.Contains(envelope.Snapshot.Recipients, t.AssigneeMemberID)) {
				eligible = append(eligible, t.ID)
			}
		}
		switch {
		case len(envelope.Input.Content) > 1024:
			facts.Route = domain.MessageRouteReceipt{Status: domain.MessageRouteClarification, Detail: "请将补充约束控制在 1024 字节以内"}
		case len(eligible) == 1:
			constraintTask = eligible[0]
		case len(eligible) > 1:
			facts.Route.Detail = "约束已记在当前话题，请选择要更新的具体工作"
		}
	}
	hold := facts.Route.Status == domain.MessageRouteResolved && result.Proposal.Intent == routeproposal.HoldWork
	out.Message, err = insertChatMessage(tx, events, id, scope, domain.LocalUser, domain.SourceUser, envelope.Input.Content, quote, hold)
	if err != nil {
		return out, err
	}
	facts.Scope = scope
	out.Message.Route = &facts.Route
	if err := insertMessageRouteEvent(tx, scope, id, messageRouteReceipt, facts); err != nil {
		return out, err
	}
	if facts.Route.Status != domain.MessageRouteResolved {
		return out, nil
	}
	proposal := *result.Proposal
	if proposal.Intent == routeproposal.AddConstraint {
		if constraintTask != "" {
			_, err := addWorkInput(tx, events, scope, constraintTask, domain.WorkInput{Content: envelope.Input.Content, Constraint: envelope.Input.Content,
				ConstraintMode: domain.AppendWorkConstraint, DirectoryLimit: workDirectoryLimit(proposal.Workspace.Limit)}, out.Message)
			return out, err
		}
		if err := tx.InsertThreadFact(domain.ThreadFact{Scope: scope, Revision: 1, Kind: domain.ThreadConstraint,
			Content: envelope.Input.Content, SourceMessageID: id, SourceSequence: out.Message.Sequence, ConfirmedAt: out.Message.CreatedAt,
			Slot: constraintSlot(domain.AppendWorkConstraint)}); err != nil {
			return out, err
		}
		emit(events, domain.EventThread, scope, id)
		return out, nil
	}
	recipients, err := routeRecipients(tx, scope, envelope.Snapshot.Recipients, proposal.Speakers)
	if err != nil {
		return out, err
	}
	if routeRequestsWork(proposal) {
		out.Decision, out.Task, err = admitChat(tx, events, out.Message, recipients)
		if err != nil || out.Decision != nil || out.Task != nil {
			return out, err
		}
	}
	if proposal.Intent == routeproposal.HoldWork && len(recipients) == 0 {
		return out, nil
	}
	handled, err := beginUserDiscussion(tx, events, &out, recipients)
	if handled || err != nil {
		return out, err
	}
	for _, recipient := range recipients {
		d, err := enqueue(tx, events, out.Message, recipient, domain.Wakeup{Reason: "message"})
		if err != nil {
			return out, err
		}
		out.Deliveries = append(out.Deliveries, d)
	}
	if len(recipients) == 0 {
		err = tx.SaveDispatch(domain.DispatchIntent{Sequence: out.Message.Sequence, SourceID: id, MessageID: id,
			Scope: scope, State: "pending", CreatedAt: out.Message.CreatedAt})
	}
	return out, err
}

func routeRequestsWork(p routeproposal.Proposal) bool {
	return p.Intent == routeproposal.RequestWork || p.Intent == routeproposal.BeginWork ||
		p.Intent == routeproposal.Discuss && p.Workspace.Need == routeproposal.WorkspaceRead
}

func routeClarification(p routeproposal.Proposal) string {
	if p.Intent == routeproposal.Clarify && strings.TrimSpace(p.Clarification) != "" {
		return p.Clarification
	}
	if p.Workspace.Target == routeproposal.OutsideRoot || p.Workspace.Target == routeproposal.UnclearRoot || p.Workspace.Need == routeproposal.UnclearNeed {
		return "请确认这条消息涉及的目录与范围"
	}
	if p.Topic.Kind == routeproposal.UnclearTopic {
		return "请确认这条消息属于哪个话题"
	}
	if p.Workspace.Need != routeproposal.NoWorkspaceNeed && !routeRequestsWork(p) {
		return "请确认是否需要在获准的目录内执行工作"
	}
	return ""
}

func resolveMessageRouteScope(tx domain.Transaction, channel domain.Scope, envelope messageRouteEnvelope, facts messageRouteFacts) (domain.Scope, domain.Message, error) {
	threadID := envelope.Snapshot.ExplicitThread
	quote, err := loadRouteQuote(tx, envelope.Scope, envelope.Input.ReplyToMessageID)
	if err != nil && !(facts.Route.Status == domain.MessageRouteUnavailable && errors.Is(err, domain.NotFound)) {
		return channel, quote, err
	}
	if threadID == "" {
		threadID = quote.EffectiveThreadID
	}
	if threadID == "" && facts.Route.Status == domain.MessageRouteResolved {
		switch proposal := facts.Proposal.Topic; proposal.Kind {
		case routeproposal.ExistingTopic:
			threadID = proposal.ThreadID
		case routeproposal.NewTopic:
			title := strings.TrimSpace(proposal.NewTitle)
			topicKey := "route-" + hash(strings.ToLower(title))
			t, err := tx.ThreadByKey(channel, topicKey)
			if errors.Is(err, domain.NotFound) {
				t = domain.Thread{ID: newID(), Scope: channel, TopicKey: topicKey, Title: title, Status: domain.ThreadOpen, CreatedAt: now()}
				err = tx.SaveThread(t)
			}
			if err != nil {
				return channel, quote, err
			}
			if t.Status != domain.ThreadOpen {
				return channel, quote, domain.PreconditionFailed
			}
			threadID = t.ID
		}
	}
	scope, err := threadScope(tx, channel, threadID)
	return scope, quote, err
}

func routeRecipients(r domain.Reader, scope domain.Scope, trusted []domain.ID, proposed []routeproposal.Speaker) ([]domain.ID, error) {
	if len(trusted) != 0 {
		return routeTrustedRecipients(r, scope, trusted, domain.Message{})
	}
	policy, err := policy(r, scope)
	if err != nil {
		return nil, err
	}
	out := []domain.ID{}
	for _, c := range proposed {
		if c.Kind != routeproposal.MemberSpeaker {
			continue
		}
		if len(policy.AllowedWorkerIDs) != 0 && c.ID != policy.CoordinatorMemberID && !slices.Contains(policy.AllowedWorkerIDs, c.ID) {
			continue
		}
		member, err := r.Member(scope, c.ID)
		if errors.Is(err, domain.NotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if member.Status == domain.MemberActive && member.TaskID == "" {
			out = append(out, c.ID)
		}
	}
	return out, nil
}

func enqueue(tx domain.Transaction, events *[]domain.Event, m domain.Message, member domain.ID, w domain.Wakeup) (domain.Delivery, error) {
	d := domain.Delivery{ID: newID(), Scope: m.Scope, MessageID: m.ID, RecipientMemberID: member, State: domain.DeliveryQueued, CreatedAt: now()}
	if err := tx.InsertDelivery(d); err != nil {
		return d, err
	}
	w.ID, w.Scope, w.DeliveryID, w.MemberID, w.State, w.CreatedAt, w.UpdatedAt = newID(), m.Scope, d.ID, member, domain.WakeupPending, d.CreatedAt, d.CreatedAt
	if err := tx.SaveWakeup(w); err != nil {
		return d, err
	}
	emit(events, domain.EventDelivery, m.Scope, d.ID)
	return d, nil
}

func constraintSlot(mode domain.WorkConstraintMode) int {
	if mode == domain.AppendWorkConstraint {
		return 4
	}
	return 1
}
