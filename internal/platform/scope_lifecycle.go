package platform

import (
	"context"
	"errors"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

var archivedScope = &domain.Problem{Code: domain.Conflict, Message: "项目或频道已归档，恢复后才能修改或安排执行"}

func requireActiveScope(r domain.Reader, scope domain.Scope) error {
	project, err := r.Project(scope.ProjectID)
	if err != nil {
		return err
	}
	var channel domain.Channel
	if scope.ChannelID != "" {
		channel, err = r.Channel(scope)
		if err != nil {
			return err
		}
	}
	if project.ArchivedAt != nil || channel.ArchivedAt != nil {
		return archivedScope
	}
	return nil
}

func mutateScope[T any](ctx context.Context, s *Service, op string, actor domain.ID, scope domain.Scope, m domain.Mutation, change command[T]) (T, error) {
	return mutate(ctx, s, op, actor, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (T, error) {
		if err := requireActiveScope(tx, scope); err != nil {
			var empty T
			return empty, err
		}
		return change(tx, events)
	})
}

type scopeMetadata struct {
	Name                string     `json:"name"`
	Description         string     `json:"description"`
	ArchivedAt          *time.Time `json:"archived_at"`
	DefaultChatMemberID domain.ID  `json:"default_chat_member_id,omitempty"`
}

func changeScopeMetadata(tx domain.Transaction, scope domain.Scope, before scopeMetadata, in domain.ScopeUpdate) (scopeMetadata, string, error) {
	after := before
	if in.Archived != nil {
		if in.Name != nil || in.Description != nil || in.DefaultChatMemberID != nil {
			return before, "", domain.Invalid
		}
		if *in.Archived == (before.ArchivedAt != nil) {
			return before, "", nil
		}
		if !*in.Archived {
			after.ArchivedAt = nil
			return after, "restored", nil
		}
		busy, err := tx.ScopeBusy(scope)
		if err != nil {
			return before, "", err
		}
		if busy {
			return before, "", domain.Problem{Code: domain.Conflict, Message: "仍有活跃运行或未完成的对账，处理后再归档"}
		}
		at := now()
		after.ArchivedAt = &at
		return after, "archived", nil
	}
	if in.Name == nil && in.Description == nil && in.DefaultChatMemberID == nil {
		return before, "", domain.Invalid
	}
	if before.ArchivedAt != nil {
		return before, "", archivedScope
	}
	if in.Name != nil {
		after.Name = strings.TrimSpace(*in.Name)
		if after.Name == "" {
			return before, "", domain.Invalid
		}
	}
	if in.Description != nil {
		after.Description = *in.Description
	}
	if in.DefaultChatMemberID != nil {
		if scope.ChannelID == "" {
			return before, "", domain.Invalid
		}
		after.DefaultChatMemberID = *in.DefaultChatMemberID
	}
	if after == before {
		return before, "", nil
	}
	return after, "edited", nil
}

func recordScopeChange(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, kind domain.EventType, id domain.ID, action string, before, after scopeMetadata) error {
	emit(events, kind, scope, id)
	return tx.InsertAudit(domain.AuditEvent{
		ID: newID(), Scope: scope, ActorID: domain.LocalUser, Type: string(kind) + "_" + action,
		EntityType: string(kind), EntityID: id, CreatedAt: now(),
		Payload: auditPayload(map[string]scopeMetadata{"before": before, "after": after}),
	})
}

func (s *Service) UpdateProject(ctx context.Context, id domain.ID, in domain.ScopeUpdate, m domain.Mutation) (domain.Project, error) {
	if in.Archived != nil {
		s.workspaceAdmission.Lock()
		defer s.workspaceAdmission.Unlock()
	}
	scope := domain.Scope{ProjectID: id}
	project, err := mutate(ctx, s, "update_project", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Project, error) {
		p, err := tx.Project(id)
		if err != nil {
			return p, err
		}
		before := scopeMetadata{Name: p.Name, Description: p.Description, ArchivedAt: p.ArchivedAt}
		after, action, err := changeScopeMetadata(tx, scope, before, in)
		if err != nil || action == "" {
			return p, err
		}
		p.Name, p.Description, p.ArchivedAt = after.Name, after.Description, after.ArchivedAt
		if err := tx.SaveProjectMetadata(p); err != nil {
			return p, err
		}
		if action == "restored" {
			if err := s.refreshBotMembers(tx, events, scope, domain.Bot{}); err != nil {
				return p, err
			}
		}
		return p, recordScopeChange(tx, events, scope, domain.EventProject, p.ID, action, before, after)
	})
	if err == nil && project.ArchivedAt != nil {
		s.events.ClearWorkspaceChanges(id)
	}
	return project, err
}

func (s *Service) UpdateChannel(ctx context.Context, scope domain.Scope, in domain.ScopeUpdate, m domain.Mutation) (domain.Channel, error) {
	if in.Archived != nil {
		s.workspaceAdmission.Lock()
		defer s.workspaceAdmission.Unlock()
	}
	return mutate(ctx, s, "update_channel", domain.LocalUser, scope.ChannelID, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Channel, error) {
		c, err := tx.Channel(scope)
		if err != nil {
			return c, err
		}
		if err := requireActiveScope(tx, domain.Scope{ProjectID: scope.ProjectID}); err != nil {
			return c, err
		}
		if in.DefaultChatMemberID != nil && in.Archived == nil && (!c.BotGroup || *in.DefaultChatMemberID != "") {
			p, err := policy(tx, scope)
			if err != nil {
				return c, err
			}
			if err := s.validateAdministrator(tx, scope, p, *in.DefaultChatMemberID); err != nil {
				return c, err
			}
		}
		before := scopeMetadata{Name: c.Name, Description: c.Description, ArchivedAt: c.ArchivedAt, DefaultChatMemberID: c.DefaultChatMemberID}
		after, action, err := changeScopeMetadata(tx, scope, before, in)
		if err != nil || action == "" {
			return c, err
		}
		if before.Name != after.Name {
			if err := tx.ClearChannelNaming(c.ID); err != nil {
				return c, err
			}
			c.LookupName = ""
		}
		c.Name, c.Description, c.ArchivedAt = after.Name, after.Description, after.ArchivedAt
		c.DefaultChatMemberID = after.DefaultChatMemberID
		if err := tx.SaveChannelMetadata(c); err != nil {
			return c, err
		}
		if before.DefaultChatMemberID != after.DefaultChatMemberID {
			emit(events, domain.EventPolicy, scope, c.ID)
		}
		if action == "restored" {
			if err := s.refreshBotMembers(tx, events, scope, domain.Bot{}); err != nil {
				return c, err
			}
			c.DefaultChatMemberID, err = s.refreshAdministrator(tx, events, scope)
			if err != nil {
				return c, err
			}
			after.DefaultChatMemberID = c.DefaultChatMemberID
		}
		return c, recordScopeChange(tx, events, scope, domain.EventChannel, c.ID, action, before, after)
	})
}

func (s *Service) validateAdministrator(r domain.Reader, scope domain.Scope, p domain.Policy, id domain.ID) error {
	member, err := r.Member(scope, id)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	node, err := s.projectExecutionNode(r, scope.ProjectID)
	if err != nil {
		return err
	}
	if !discussionMember(p, member) || s.providersKnown(node) && !s.eligibleChatMember(node, p, member) {
		return domain.Problem{Code: domain.Invalid, Message: "请选择可用的默认接话人，或先添加本频道有权发言的成员"}
	}
	return nil
}

func (s *Service) providersKnown(node *executionNode) bool {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if node.ID == s.defaultNode {
		return s.providers != nil
	}
	return node.statuses != nil
}

func (s *Service) refreshAdministrator(tx domain.Transaction, events *[]domain.Event, scope domain.Scope) (domain.ID, error) {
	setup, err := s.channelSetup(tx, scope)
	if err != nil {
		return "", err
	}
	c, p, node := setup.channel, setup.policy, setup.node
	if !s.providersKnown(node) {
		return c.DefaultChatMemberID, nil
	}
	if c.DefaultChatMemberID != "" {
		m, err := tx.Member(scope, c.DefaultChatMemberID)
		if err != nil {
			return "", err
		}
		if s.eligibleChatMember(node, p, m) {
			return m.ID, nil
		}
	}
	if c.BotGroup {
		return "", nil
	}
	var next domain.ID
	for q := (domain.PageQuery{Limit: 100}); ; {
		members, err := tx.Members(scope, q)
		if err != nil {
			return "", err
		}
		for _, m := range members.Items {
			if s.eligibleChatMember(node, p, m) {
				next = m.ID
				break
			}
		}
		if next != "" || members.NextCursor == "" {
			break
		}
		q.Before = members.NextCursor
	}
	if next != c.DefaultChatMemberID {
		c.DefaultChatMemberID = next
		if err := tx.SaveChannelMetadata(c); err != nil {
			return "", err
		}
		emit(events, domain.EventChannel, scope, c.ID)
	}
	return next, nil
}

func (s *Service) DeleteScope(ctx context.Context, scope domain.Scope, in domain.ScopeDeleteInput, m domain.Mutation) (domain.ScopeDeleteReceipt, error) {
	if scope.ProjectID == "" || in.ConfirmName == "" {
		return domain.ScopeDeleteReceipt{}, domain.Invalid
	}
	s.workspaceAdmission.Lock()
	defer s.workspaceAdmission.Unlock()
	entity := domain.EventProject
	if scope.ChannelID != "" {
		entity = domain.EventChannel
	}
	id := scopeID(scope)
	receipt, err := mutate(ctx, s, "hard_delete_scope:"+string(scope.ProjectID), domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ScopeDeleteReceipt, error) {
		receipt := domain.ScopeDeleteReceipt{Scope: scope, AuditID: newID()}
		err := tx.PurgeScope(domain.AuditEvent{
			ID: receipt.AuditID, Scope: scope, ActorID: domain.LocalUser, Type: "scope_hard_deleted",
			EntityType: string(entity), EntityID: id, CreatedAt: now(),
			Payload: auditPayload(map[string]string{"confirmed_name": in.ConfirmName}),
		}, in.ConfirmName)
		if err != nil {
			return domain.ScopeDeleteReceipt{}, err
		}
		emit(events, entity, scope, id)
		return receipt, nil
	})
	if err == nil && scope.ChannelID == "" {
		s.events.ClearWorkspaceChanges(scope.ProjectID)
	}
	return receipt, err
}
