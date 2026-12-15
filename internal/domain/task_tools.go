package domain

type ToolCoordinateTaskInput struct {
	ToolWrite
	Correction      string `json:"correction,omitempty"`
	TaskID          ID     `json:"task_id"`
	Action          string `json:"action"`
	SourceMessageID ID     `json:"source_message_id,omitempty"`
}

type ToolConfirmWorkInputArgs struct {
	ToolWrite
	WorkInputID ID `json:"work_input_id"`
}

type ToolReadTaskProgressInput struct {
	ReportID ID `json:"report_id,omitempty"`
	TaskID   ID `json:"task_id"`
}

type ToolReadTaskProgressResult struct {
	ReportID           ID         `json:"report_id,omitempty"`
	ReportMemberID     ID         `json:"report_member_id,omitempty"`
	ReportTurnID       ID         `json:"report_turn_id,omitempty"`
	ReportDelegationID ID         `json:"report_delegation_id,omitempty"`
	TaskID             ID         `json:"task_id"`
	Title              string     `json:"title"`
	Status             TaskStatus `json:"status"`
	AssigneeMemberID   ID         `json:"assignee_member_id,omitempty"`
	LatestReport       string     `json:"latest_report,omitempty"`
}
