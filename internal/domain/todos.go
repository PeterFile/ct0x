package domain

import "time"

type ChannelTodo struct {
	ID        ID         `json:"id"`
	Title     string     `json:"title"`
	TaskID    ID         `json:"task_id,omitempty"`
	Status    TaskStatus `json:"status,omitempty"`
	Done      bool       `json:"done"`
	CreatedAt time.Time  `json:"created_at"`
}

type ToolChannelTodoInput struct {
	ToolPage
	Action         string `json:"action"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	TodoID         ID     `json:"todo_id,omitempty"`
	Title          string `json:"title,omitempty"`
	TaskID         ID     `json:"task_id,omitempty"`
	Done           *bool  `json:"done,omitempty"`
}
