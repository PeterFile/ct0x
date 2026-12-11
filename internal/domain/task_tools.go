package domain

type ToolConfirmWorkInputArgs struct {
	ToolWrite
	WorkInputID ID `json:"work_input_id"`
}

type ToolReadTaskProgressInput struct {
	TaskID ID `json:"task_id"`
}

type ToolReadTaskProgressResult struct {
	TaskID              ID         `json:"task_id"`
	Title               string     `json:"title"`
	Status              TaskStatus `json:"status"`
	AssigneeMemberID    ID         `json:"assignee_member_id,omitempty"`
	CurrentSubmissionID ID         `json:"current_submission_id,omitempty"`
	LatestReport        string     `json:"latest_report,omitempty"`
}
