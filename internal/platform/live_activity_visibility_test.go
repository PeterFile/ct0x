package platform

import (
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestProviderActivityStaysWithinChatVisibility(t *testing.T) {
	s := Service{events: coordination.NewEvents()}
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	event := domain.ProviderEvent{
		Activity: &domain.ProviderActivity{
			Text: "provider text", ReplaceText: true, State: domain.RunSucceeded, AttemptID: "untrusted",
			Phase: domain.LiveResponding, Tool: &domain.ProviderToolActivity{
				Key: "private key", Kind: domain.LiveRead, State: domain.LiveToolRunning,
				LiveToolDetails: domain.LiveToolDetails{Name: "read", Summary: "private-doc.md"},
			},
		},
	}
	for id, reason := range map[domain.ID]string{"ordinary": "chat", "delegation": delegationPrefix + "work", "verifier": verifierPrefix + "check"} {
		job := run{turn: domain.Turn{ID: id, Scope: scope}, member: domain.Member{ID: "member"},
			wakeup: domain.Wakeup{Reason: reason}, attempt: domain.Attempt{ID: "bound"}}
		s.publishProviderActivity(job, event)
	}
	frames := s.events.LiveActivityFrames(scope, nil)
	if len(frames) != 3 {
		t.Fatalf("activity count: %d", len(frames))
	}
	for _, frame := range frames {
		wantText := ""
		var wantDetails domain.LiveToolDetails
		if frame.TurnID == "ordinary" {
			wantText, wantDetails = event.Activity.Text, event.Activity.Tool.LiveToolDetails
		}
		if frame.Text != wantText || frame.State != "" || frame.AttemptID != "bound" || len(frame.Tools) != 1 {
			t.Fatalf("unexpected activity projection: %+v", frame)
		}
		if frame.Tools[0].LiveToolDetails != wantDetails {
			t.Fatalf("unexpected details for %s: %+v", frame.TurnID, frame.Tools)
		}
	}
}
