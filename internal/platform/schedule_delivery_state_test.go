package platform

import (
	"testing"

	"agentworkspace/internal/domain"
)

type scheduledTurns struct {
	domain.Reader
	linked domain.ID
	turns  map[domain.ID]domain.Turn
}

func (r scheduledTurns) Turn(id domain.ID) (domain.Turn, error) {
	if t, ok := r.turns[id]; ok {
		return t, nil
	}
	return domain.Turn{}, domain.NotFound
}

func (r scheduledTurns) LastDeliveryTurn(domain.Scope, domain.ID) (domain.Turn, error) {
	return r.Turn(r.linked)
}

func TestScheduledDeliveryKeepsOriginalTurn(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	r := scheduledTurns{linked: "original", turns: map[domain.ID]domain.Turn{
		"original": {ID: "original", Scope: scope, State: domain.RunUnknown},
		"later":    {ID: "later", Scope: scope, State: domain.RunSucceeded},
	}}
	d := domain.ScheduledDelivery{Scope: scope, DeliveryID: "a", WakeupState: domain.WakeupClaimed, ConsumedTurnID: "later"}
	assert := func(want domain.ScheduleRunState, wantTurn domain.ID) {
		t.Helper()
		state, turn, err := scheduledDeliveryStatus(r, d)
		if err != nil || state != want || turn != wantTurn {
			t.Fatalf("投递结果为 %s %s %v，期望 %s %s", state, turn, err, want, wantTurn)
		}
	}
	assert(domain.ScheduleUnknown, "original")
	d.BoundTurnID = "original"
	d.RunState = domain.ScheduleUnknown
	d.WakeupState = domain.WakeupSettled
	r.linked = "later"
	r.turns["original"] = domain.Turn{ID: "original", Scope: scope, State: domain.RunFailedReconciled}
	assert(domain.ScheduleFailed, "original")
	d.BoundTurnID, d.RunState, r.linked = "", domain.ScheduleRunning, ""
	assert(domain.ScheduleSucceeded, "later")
	d.ConsumedTurnID = ""
	assert(domain.ScheduleFailed, "")
	d.WakeupState = domain.WakeupPending
	assert("", "")
}
