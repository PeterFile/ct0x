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
	for id, reason := range map[domain.ID]string{"ordinary": "chat", "delegation": delegationPrefix + "work", "report": delegationReportPrefix + "check"} {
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

func TestProviderToolReceiptsPreserveOnlyScopedDetails(t *testing.T) {
	s := Service{events: coordination.NewEvents()}
	scope := domain.Scope{ProjectID: "p", ChannelID: "source"}
	other := domain.Scope{ProjectID: "p", ChannelID: "other"}
	for id, reason := range map[domain.ID]string{"owner": "chat", "child": delegationPrefix + "restricted", "report": delegationReportPrefix + "restricted"} {
		job := run{turn: domain.Turn{ID: id, Scope: scope}, member: domain.Member{ID: "m"}, wakeup: domain.Wakeup{Reason: reason}, attempt: domain.Attempt{ID: "a"}}
		s.publishProviderActivity(job, domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "restricted", Phase: domain.LiveResponding,
			Tool: &domain.ProviderToolActivity{Key: "private", State: domain.LiveToolFailed, Kind: domain.LiveRead, LiveToolDetails: domain.LiveToolDetails{Name: "read", Summary: "file.md"}}}})
		tools := s.events.ActivityReceipt(scope, id, "m", "a", nil).Tools
		if len(tools) != 1 || tools[0].Kind != domain.LiveRead || tools[0].State != domain.LiveToolFailed || (tools[0].Summary != "") != (id == "owner") {
			t.Fatalf("receipt %s: %+v", id, tools)
		}
		if wrong := s.events.ActivityReceipt(other, id, "m", "a", nil); len(wrong.Tools) != 0 || len(wrong.Phases) != 0 {
			t.Fatal("cross-channel disclosure")
		}
		s.events.FinishLiveActivity(id, domain.RunSucceeded, "")
	}
	if len(s.events.LiveActivityFrames(other, nil)) != 0 {
		t.Fatal("replayed hidden calls")
	}
	for _, f := range s.events.LiveActivityFrames(scope, nil) {
		if f.TurnID != "owner" && (f.Text != "" || f.Tools[0].Name != "" || f.Tools[0].Summary != "") {
			t.Fatalf("restricted call leaked on reconnect: %+v", f)
		}
	}
}

func TestTaskLocalVisibilityStripsThinkingSummaryToolDetailAndError(t *testing.T) {
	s := Service{events: coordination.NewEvents()}
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	for id, reason := range map[domain.ID]string{
		"ordinary":   "chat",
		"delegation": delegationPrefix + "subtask",
		"report":     delegationReportPrefix + "subtask",
	} {
		job := run{
			turn:    domain.Turn{ID: id, Scope: scope},
			member:  domain.Member{ID: "m"},
			wakeup:  domain.Wakeup{Reason: reason},
			attempt: domain.Attempt{ID: "a"},
		}
		s.publishProviderActivity(job, domain.ProviderEvent{Activity: &domain.ProviderActivity{
			Phase:        domain.LiveThinking,
			PhaseSummary: "内部推理摘要",
		}})
		s.publishProviderActivity(job, domain.ProviderEvent{Activity: &domain.ProviderActivity{
			Phase: domain.LiveWorking,
			Tool: &domain.ProviderToolActivity{
				Key: "cmd", Kind: domain.LiveCommand, State: domain.LiveToolFailed,
				LiveToolDetails: domain.LiveToolDetails{
					Name:    "bash",
					Summary: "go test",
					Detail:  "go test ./internal/...",
					Error:   "exit status 1",
				},
			},
		}})
		receipt := s.events.ActivityReceipt(scope, id, "m", "a", nil)
		if len(receipt.Phases) != 2 || len(receipt.Tools) != 1 {
			t.Fatalf("%s receipt = %+v", id, receipt)
		}
		if id == "ordinary" {
			if receipt.Phases[0].Summary != "内部推理摘要" || receipt.Tools[0].Detail != "go test ./internal/..." || receipt.Tools[0].Error != "exit status 1" {
				t.Fatalf("ordinary receipt lost trace details: %+v", receipt)
			}
		} else {
			if receipt.Phases[0].Summary != "" || receipt.Tools[0].Name != "" || receipt.Tools[0].Summary != "" || receipt.Tools[0].Detail != "" || receipt.Tools[0].Error != "" {
				t.Fatalf("task-local %s leaked trace details: %+v", id, receipt)
			}
		}
	}
}
