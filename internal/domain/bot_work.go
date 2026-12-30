package domain

import "time"

type BotWorkQuery struct {
	PageQuery
	Day time.Time
}

type BotWorkEntry struct {
	ID          ID           `json:"id"`
	CreatedAt   time.Time    `json:"created_at"`
	State       RunState     `json:"state"`
	Title       string       `json:"title"`
	ProjectName string       `json:"project_name,omitempty"`
	TaskTitle   string       `json:"task_title,omitempty"`
	Source      BranchSource `json:"source"`
}
