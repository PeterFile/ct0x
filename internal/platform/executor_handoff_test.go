package platform

import (
	"fmt"
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

type handoffTurns struct {
	domain.Reader
	current, previous domain.Turn
}

func (r handoffTurns) Turn(id domain.ID) (domain.Turn, error) {
	if id != r.current.ID {
		return domain.Turn{}, domain.NotFound
	}
	return r.current, nil
}

func (r handoffTurns) PreviousExecutorTurns(domain.TaskExecutorSwitch) ([]domain.Turn, error) {
	return []domain.Turn{r.previous}, nil
}

func TestExecutorHandoffRetainsNewestToolResults(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	source := domain.Turn{ID: "current", Scope: scope, TaskID: "task", MemberID: "member", ClaimToken: "current-claim", State: domain.RunAborted}
	events := coordination.NewEvents()
	record := func(id string, kind domain.LiveToolKind, state domain.LiveToolState, details domain.LiveToolDetails) {
		tool := domain.ProviderToolActivity{Key: id, Kind: kind, State: state, LiveToolDetails: details}
		events.PublishLiveActivity(scope, source.ID, source.MemberID, domain.ProviderActivity{Tool: &tool})
	}
	for i := range 16 {
		record(fmt.Sprint(i), domain.LiveCommand, domain.LiveToolPending, domain.LiveToolDetails{Name: "commandExecution"})
	}
	record("last", domain.LiveRead, domain.LiveToolSucceeded, domain.LiveToolDetails{Name: "read", Detail: "draft.txt"})
	for i := 15; i >= 0; i-- {
		record(fmt.Sprint(i), domain.LiveCommand, domain.LiveToolFailed, domain.LiveToolDetails{Error: "退出码 71"})
	}
	record("last", domain.LiveRead, domain.LiveToolFailed, domain.LiveToolDetails{Error: "过时的失败"})
	source.Receipt = &domain.ExecutionReceipt{State: source.State, Text: "未确认的原回复", Tools: events.ActivityReceipt(scope, source.ID, source.MemberID, "", nil).Tools}
	previous := source
	previous.ID, previous.State = "previous", domain.RunSucceeded
	previous.Receipt = &domain.ExecutionReceipt{State: previous.State, Text: "已确认的进展", Tools: []domain.LiveToolActivity{{Kind: domain.LiveEdit, State: domain.LiveToolSucceeded}}}
	x := &domain.TaskExecutorSwitch{Scope: scope, MemberID: source.MemberID, TaskID: source.TaskID, AttemptID: "attempt"}
	x.TurnID, x.WakeupID = source.ID, "wake"
	packet, err := executorHandoff(handoffTurns{current: source, previous: previous}, run{executor: x, wakeup: domain.Wakeup{ID: x.WakeupID}})
	if err != nil || packet == nil || !packet.Cropped || len(packet.Tools) != 16 || packet.Result != "" {
		t.Fatal("交接未按最近 16 条工具记录截取，或带入了中断回复", err)
	}
	for i, tool := range packet.Tools[:15] {
		if tool.Index != i+2 || tool.State != domain.LiveToolFailed || tool.Error != "退出码 71" || tool.Uncertain {
			t.Fatalf("较早命令的回执错位，序号 %d", i)
		}
	}
	last := packet.Tools[15]
	if last.Index != 17 || last.State != domain.LiveToolSucceeded || last.Detail != "draft.txt" || last.Error != "" {
		t.Fatal("迟到的回执覆盖了最新的成功读取")
	}
	if len(packet.Earlier) != 1 || !packet.Earlier[0].Cropped || len(packet.Earlier[0].Tools) != 0 || packet.Earlier[0].Result != previous.Receipt.Text {
		t.Fatal("早先的工具记录挤占了本轮额度或已确认的进展丢失")
	}
}
