package domain

type ExecutorSwitchAction string
type ExecutorSwitchStatus string

const (
	SwitchWait   ExecutorSwitchAction = "wait"
	SwitchForce  ExecutorSwitchAction = "force"
	SwitchCancel ExecutorSwitchAction = "cancel"

	SwitchWaiting   ExecutorSwitchStatus = "waiting"
	SwitchStopping  ExecutorSwitchStatus = "stopping"
	SwitchCancelled ExecutorSwitchStatus = "cancelled"
	SwitchReady     ExecutorSwitchStatus = "ready"
	SwitchApplied   ExecutorSwitchStatus = "applied"
	SwitchFailed    ExecutorSwitchStatus = "failed"
)

type ExecutorSwitchInput struct {
	TurnID   ID                   `json:"turn_id"`
	Action   ExecutorSwitchAction `json:"action"`
	Target   *BotModel            `json:"target,omitempty"`
	SwitchID ID                   `json:"switch_id,omitempty"`
}

type ExecutorSwitch struct {
	ID     ID                   `json:"id"`
	TurnID ID                   `json:"turn_id"`
	Status ExecutorSwitchStatus `json:"status"`
	Target BotModel             `json:"target"`
}

type TaskExecutorSwitch struct {
	ExecutorSwitch
	Scope
	TaskID              ID
	TaskRevision        int64
	AssignmentID        ID
	MandateID           ID
	AuthorityGeneration int64
	MemberID            ID
	AttemptID           ID
	Binding             ExecutorBinding
	DeliveryID          ID
	WakeupID            ID
}

type ExecutorBinding struct {
	NodeID          ExecutionNodeID
	Driver          ProviderSelection
	AccountID       ID
	AccountRevision int64
	Sandboxed       bool
	NativeScope     bool
	Workspace       bool
	Volume          bool
	Tools           bool
}

func (x TaskExecutorSwitch) Route() ExecutionRoute {
	return ExecutionRoute{ProviderID: x.Target.ProviderID, Model: x.Target.Model, ThinkingLevel: x.Target.ThinkingLevel,
		AccountID: x.Binding.AccountID, AccountRevision: x.Binding.AccountRevision}
}

func (x TaskExecutorSwitch) Pending() bool {
	return x.Status == SwitchWaiting || x.Status == SwitchStopping
}

func (x TaskExecutorSwitch) Matches(task TaskDetails) bool {
	return task.Assignment != nil && task.Mandate != nil && task.Status == TaskOpen && task.PauseState == "" &&
		x.ProjectID == task.ProjectID && x.ChannelID == task.ChannelID && x.TaskID == task.ID && x.TaskRevision == task.Revision &&
		x.MemberID == task.AssigneeMemberID && x.MemberID == task.Assignment.MemberID && x.AssignmentID == task.Assignment.ID &&
		x.MandateID == task.Mandate.ID && x.AuthorityGeneration == task.Mandate.AuthorityGeneration &&
		task.Mandate.AssigneeMemberID == x.MemberID && task.Assignment.MandateID == x.MandateID &&
		task.Mandate.Status == MandateActive && task.Assignment.Status == AssignmentActive
}
