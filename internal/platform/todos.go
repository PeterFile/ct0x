package platform

import (
	"agentworkspace/internal/domain"
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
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
			return nil, domain.Problem{Code: domain.Invalid, Message: "参数 action=list 仅用于分页查看待办，不能同时传入 todo_id、title、task_id 或 done"}
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return r.ChannelTodos(a.turn.Scope, toolPage(in.ToolPage))
		})
	}
	if in.Action != "add" && in.Action != "update" {
		return nil, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 action=%q 无效，允许值为：list、add、update", in.Action)}
	}
	if in.IdempotencyKey == "" {
		return nil, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("action=%s 为写操作，必须提供参数 idempotency_key", in.Action)}
	}
	if in.Limit != 0 || in.Before != "" {
		return nil, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("action=%s 不能传入分页参数 limit 或 before，分页参数仅用于 action=list", in.Action)}
	}
	if len(in.Title) > 1024 {
		return nil, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 title 超过 1024 UTF-8 字节上限（当前 %d 字节，%d 字符），请精简待办标题", len(in.Title), utf8.RuneCountInString(in.Title))}
	}
	in.Title = strings.TrimSpace(in.Title)
	switch in.Action {
	case "add":
		if in.TodoID != "" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "action=add 新增待办时不能传入 todo_id，如需修改请改用 action=update"}
		}
		if in.Title == "" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "action=add 新增待办时参数 title 不能为空"}
		}
	case "update":
		if in.TodoID == "" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "action=update 更新待办时必须提供参数 todo_id"}
		}
		if in.Title == "" && in.TaskID == "" && in.Done == nil {
			return nil, domain.Problem{Code: domain.Invalid, Message: "action=update 至少需要提供 title、task_id 或 done 中的一项"}
		}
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
