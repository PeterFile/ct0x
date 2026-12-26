package domain

import "time"

type TaskGraph struct {
	Nodes []TaskGraphNode `json:"nodes"`
}

type TaskGraphNode struct {
	ID               ID                      `json:"id"`
	Title            string                  `json:"title"`
	Status           TaskStatus              `json:"status"`
	AssigneeMemberID ID                      `json:"assignee_member_id,omitempty"`
	PauseState       TaskPauseState          `json:"pause_state,omitempty"`
	DependsOn        []ID                    `json:"depends_on"`
	Editable         bool                    `json:"editable"`
	ActiveAttemptID  ID                      `json:"active_attempt_id,omitempty"`
	CancelledAt      *time.Time              `json:"cancelled_at,omitempty"`
	Warnings         []TaskDependencyWarning `json:"warnings,omitempty"`
}

type TaskDependencyWarning struct {
	TaskID    ID     `json:"task_id"`
	Title     string `json:"title"`
	AttemptID ID     `json:"attempt_id"`
}

type TaskDependencyResult struct {
	TaskID          ID     `json:"task_id"`
	Title           string `json:"title"`
	AttemptID       ID     `json:"attempt_id"`
	SourceMessageID ID     `json:"source_message_id,omitempty"`
	Summary         string `json:"summary"`
}

type TaskDependencyInput struct {
	Expected  []ID `json:"expected"`
	DependsOn []ID `json:"depends_on"`
}

type RestoreTaskInput struct {
	ActiveAttemptID ID         `json:"active_attempt_id,omitempty"`
	CancelledAt     *time.Time `json:"cancelled_at,omitempty"`
}
