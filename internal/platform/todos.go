package platform

import (
	"context"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) ChannelTodos(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.ChannelTodo], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ChannelTodo], error) {
		if err := requireActiveScope(r, scope); err != nil {
			return domain.Page[domain.ChannelTodo]{}, err
		}
		return r.ChannelTodos(scope, q)
	})
}

func (s *Service) channelTodoTool(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
	in, ok := call.Input.(domain.ToolChannelTodoInput)
	if !ok {
		return nil, domain.Invalid
	}
	if in.Action == "list" {
		if in.TodoID != "" || in.Title != "" || in.TaskID != "" || in.Done != nil {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return r.ChannelTodos(a.turn.Scope, toolPage(in.ToolPage))
		})
	}
	if in.IdempotencyKey == "" || len(in.Title) > 1024 || in.Limit != 0 || in.Before != "" {
		return nil, domain.Invalid
	}
	in.Title = strings.TrimSpace(in.Title)
	switch in.Action {
	case "add":
		if in.TodoID != "" || in.Title == "" {
			return nil, domain.Invalid
		}
	case "update":
		if in.TodoID == "" || in.Title == "" && in.TaskID == "" && in.Done == nil {
			return nil, domain.Invalid
		}
	default:
		return nil, domain.Invalid
	}
	return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.ChannelTodo, error) {
		scope := a.turn.Scope
		item := domain.ChannelTodo{ID: newID(), CreatedAt: now()}
		if in.TodoID != "" {
			var err error
			item, err = tx.ChannelTodo(scope, in.TodoID)
			if err != nil {
				return item, err
			}
		}
		if in.Title != "" {
			item.Title = in.Title
		}
		if in.TaskID != "" {
			if _, err := tx.Task(scope, in.TaskID); err != nil {
				return item, err
			}
			item.TaskID = in.TaskID
		}
		if in.Done != nil {
			if item.TaskID != "" {
				return item, domain.Problem{Code: domain.Conflict, Message: "关联子区的待办自动跟随执行状态"}
			}
			item.Done = *in.Done
		}
		if err := tx.SaveChannelTodo(scope, item); err != nil {
			return item, err
		}
		emit(events, domain.EventTask, scope, item.TaskID)
		return tx.ChannelTodo(scope, item.ID)
	})
}
