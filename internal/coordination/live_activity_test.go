package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func activitySignal(t *testing.T, notices <-chan struct{}) {
	t.Helper()
	select {
	case _, open := <-notices:
		if !open {
			t.Fatal("activity subscription closed")
		}
	case <-time.After(time.Second):
		t.Fatal("activity subscription timed out")
	}
}

func singleActivity(t *testing.T, bus *coordination.Events, scope domain.Scope, after map[domain.ID]uint64) domain.LiveActivityFrame {
	t.Helper()
	frames := bus.LiveActivityFrames(scope, after)
	if len(frames) != 1 {
		t.Fatalf("received %d activity frames, want one", len(frames))
	}
	return frames[0]
}

func TestCompletedActivityRetainsFirstReplyTextForSlowSubscriber(t *testing.T) {
	bus := coordination.NewEvents()
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	turn, member := domain.ID("turn"), domain.ID("member")
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{State: domain.RunRunning, Phase: domain.LiveThinking})
	thinking := singleActivity(t, bus, scope, nil)
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{Text: "修复完成", Phase: domain.LiveResponding})
	reply := singleActivity(t, bus, scope, nil)
	bus.FinishLiveActivity(turn, domain.RunSucceeded, "")

	finished := singleActivity(t, bus, scope, map[domain.ID]uint64{turn: thinking.Sequence})
	if !finished.Closed || finished.Text != "修" || finished.Phase != domain.LiveResponding {
		t.Fatalf("closing frame lost first reply text: %+v", finished)
	}
	seen := singleActivity(t, bus, scope, map[domain.ID]uint64{turn: reply.Sequence})
	if seen.Text != "" {
		t.Fatalf("closing frame repeated text already sent: %+v", seen)
	}
}

func TestActivityCoalescesAndKeepsFactReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := coordination.NewEvents()
	a := domain.Scope{ProjectID: "workspace", ChannelID: "first"}
	z := domain.Scope{ProjectID: "workspace", ChannelID: "other"}
	facts, err := bus.Subscribe(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	aNotices, err := bus.SubscribeLiveActivity(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	zNotices, err := bus.SubscribeLiveActivity(ctx, z)
	if err != nil {
		t.Fatal(err)
	}
	activitySignal(t, aNotices)
	activitySignal(t, zNotices)
	bus.Publish(domain.Event{Scope: a, Type: domain.EventTurn, EntityID: "run"})
	original := receive(t, facts)
	bus.PublishLiveActivity(a, "run", "member", domain.ProviderActivity{Text: "测"})
	first := singleActivity(t, bus, a, nil)
	if !first.Replace || first.Text != "测" {
		t.Fatalf("initial frame %+v", first)
	}
	bus.PublishLiveActivity(a, "run", "member", domain.ProviderActivity{Text: "试"})
	bus.PublishLiveActivity(a, "run", "member", domain.ProviderActivity{Text: "结果"})
	after := map[domain.ID]uint64{"run": first.Sequence}
	diff := singleActivity(t, bus, a, after)
	if diff.Replace || diff.Text != "试结果" || diff.BaseSequence != first.Sequence || after["run"] != first.Sequence {
		t.Fatalf("coalesced delta %+v with source cursor %v", diff, after)
	}
	bus.PublishLiveActivity(a, "run", "member", domain.ProviderActivity{Text: "更正", ReplaceText: true})
	reset := singleActivity(t, bus, a, map[domain.ID]uint64{"run": diff.Sequence})
	if !reset.Replace || reset.Text != "更正" || reset.BaseSequence != 0 {
		t.Fatalf("text replacement %+v", reset)
	}
	chunk := "<\x01早"
	for range 4096 {
		bus.PublishLiveActivity(a, "run", "member", domain.ProviderActivity{Text: chunk})
	}
	if len(aNotices) != 1 || len(zNotices) != 0 || len(bus.LiveActivityFrames(z, nil)) != 0 {
		t.Fatal("activity burst overflowed notifications or crossed channel scope")
	}
	latest := singleActivity(t, bus, a, map[domain.ID]uint64{"run": reset.Sequence})
	body, err := json.Marshal(latest)
	if err != nil || len(body) > 4096 || !latest.Replace || !latest.Cropped ||
		latest.Text == "" || !utf8.ValidString(latest.Text) || !strings.HasSuffix(strings.Repeat(chunk, 4096), latest.Text) {
		t.Fatalf("cropped frame has %d encoded bytes, flags replace=%v cropped=%v, error %v", len(body), latest.Replace, latest.Cropped, err)
	}
	bus.Publish(domain.Event{Scope: a, Type: domain.EventMessage, EntityID: "final"})
	replayed, err := bus.Subscribe(ctx, a, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final := receive(t, replayed); final.Type != domain.EventMessage || final.EntityID != "final" {
		t.Fatalf("durable replay %+v", final)
	}
}

func TestActivityTransitionsAndReconciledTerminal(t *testing.T) {
	bus := coordination.NewEvents()
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	const turn, member, nativeKey = "turn", "member", "native-opaque-tool-key"
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{State: domain.RunStarting})
	first := singleActivity(t, bus, scope, nil)
	if first.State != domain.RunStarting || first.AttemptID != "" {
		t.Fatalf("starting frame %+v", first)
	}
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{
		State: domain.RunRunning, AttemptID: "attempt",
		Tool: &domain.ProviderToolActivity{Key: nativeKey, Kind: domain.LiveCommand, State: domain.LiveToolPending},
	})
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{
		State: domain.RunCancelRequested, Tool: &domain.ProviderToolActivity{Key: nativeKey, State: domain.LiveToolRunning},
	})
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{
		State: domain.RunRunning, Tool: &domain.ProviderToolActivity{Key: nativeKey, State: domain.LiveToolFailed},
	})
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{
		Tool: &domain.ProviderToolActivity{Key: nativeKey, State: domain.LiveToolPending},
	})
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{AttemptID: "different", Text: "invalid update"})
	active := singleActivity(t, bus, scope, nil)
	if active.State != domain.RunCancelRequested || active.AttemptID != "attempt" || active.Text != "" || len(active.Tools) != 1 ||
		active.Tools[0].Kind != domain.LiveCommand || active.Tools[0].State != domain.LiveToolFailed {
		t.Fatalf("activity transition %+v", active)
	}
	body, err := json.Marshal(active)
	if err != nil || strings.Contains(string(body), nativeKey) {
		t.Fatalf("provider tool key present in browser frame: %v", err)
	}
	bus.FinishLiveActivity(turn, domain.RunUnknown, "待核对执行结果")
	closed := singleActivity(t, bus, scope, nil)
	if !closed.Closed || closed.State != domain.RunUnknown || closed.AttemptID != "attempt" || closed.Reason != "待核对执行结果" || closed.Sequence <= active.Sequence {
		t.Fatalf("unknown activity on reconnect %+v", closed)
	}
	bus.PublishLiveActivity(scope, turn, member, domain.ProviderActivity{Text: "late"})
	bus.FinishLiveActivity(turn, domain.RunFailedReconciled, "已核对进程与文件证据")
	if frames := bus.LiveActivityFrames(scope, nil); len(frames) != 0 {
		t.Fatalf("reconciled state was restored in new connection %+v", frames)
	}
	reconciled := singleActivity(t, bus, scope, map[domain.ID]uint64{turn: closed.Sequence})
	if !reconciled.Closed || reconciled.State != domain.RunFailedReconciled || reconciled.Reason != "已核对进程与文件证据" || reconciled.Sequence <= closed.Sequence {
		t.Fatalf("reconciled transition %+v", reconciled)
	}
	bus.FinishLiveActivity(turn, domain.RunUnknown, "旧运行回执")
	if frames := bus.LiveActivityFrames(scope, map[domain.ID]uint64{turn: reconciled.Sequence}); len(frames) != 0 {
		t.Fatalf("late receipt displaced the reconciled terminal: %+v", frames)
	}
}

func TestFailedOperationsSurviveSuccessfulTurnAndReplay(t *testing.T) {
	bus := coordination.NewEvents()
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	for _, turn := range []domain.ID{"b", "a"} {
		send := func(key string, state domain.LiveToolState) {
			bus.PublishLiveActivity(scope, turn, turn, domain.ProviderActivity{AttemptID: "attempt", Phase: domain.LiveWorking, Tool: &domain.ProviderToolActivity{Key: key, Kind: domain.LiveConnector, Operation: domain.ToolSendMessage, State: state}})
		}
		send("private-1", domain.LiveToolRunning)
		send("private-2", domain.LiveToolRunning)
		send("private-2", domain.LiveToolSucceeded)
		send("private-1", domain.LiveToolFailed)
		for i := 0; i < 16; i++ {
			send(fmt.Sprint(i), domain.LiveToolSucceeded)
		}
		bus.PublishLiveActivity(scope, turn, turn, domain.ProviderActivity{AttemptID: "attempt", Phase: domain.LiveResponding, Text: "答复"})
		send("private-1", domain.LiveToolRunning)
		send("private-1", domain.LiveToolSucceeded)
		rows, truncated := bus.ToolReceipts(scope, turn, turn, "attempt")
		if truncated || len(rows) != 18 || rows[0].Index != 1 || rows[0].Source != domain.LivePlatform || rows[0].Operation != domain.ToolSendMessage || rows[0].State != domain.LiveToolFailed || rows[1].State != domain.LiveToolSucceeded {
			t.Fatalf("lost or duplicated results: %+v", rows)
		}
		if other, _ := bus.ToolReceipts(scope, turn, turn, "other"); len(other) != 0 {
			t.Fatal("results leaked to another attempt")
		}
	}
	for _, frame := range bus.LiveActivityFrames(scope, nil) {
		if frame.Phase != domain.LiveResponding || len(frame.Tools) != 12 || frame.Tools[0].Index != 1 {
			t.Fatalf("stale frame displaced failure: %+v", frame)
		}
		bus.FinishLiveActivity(frame.TurnID, domain.RunSucceeded, "")
	}
	frames := bus.LiveActivityFrames(scope, nil)
	if len(frames) != 2 {
		t.Fatalf("closed frame count %d", len(frames))
	}
	for _, frame := range frames {
		raw, err := json.Marshal(frame)
		if err != nil || strings.Contains(string(raw), "private-") || frame.MemberID != frame.TurnID || !frame.Closed || frame.State != domain.RunSucceeded || len(frame.Tools) != 1 || frame.Tools[0].State != domain.LiveToolFailed {
			t.Fatalf("closed projection: %s", raw)
		}
	}
}

func TestActivityBoundedSnapshotAndUnknownToolReceipt(t *testing.T) {
	bus := coordination.NewEvents()
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	for i := range 12 {
		bus.PublishLiveActivity(scope, "turn", "member", domain.ProviderActivity{State: domain.RunRunning, Tool: &domain.ProviderToolActivity{
			Key: fmt.Sprint(i), Kind: domain.LiveRead, State: domain.LiveToolRunning, LiveToolDetails: domain.LiveToolDetails{Name: strings.Repeat("a", 40), Summary: strings.Repeat("b", 96)},
		}})
	}
	bus.PublishLiveActivity(scope, "turn", "member", domain.ProviderActivity{State: domain.RunCancelRequested, Text: strings.Repeat("中文", 3000)})
	frame := singleActivity(t, bus, scope, nil)
	raw, err := json.Marshal(frame)
	if err != nil || len(raw) > 4096 || len(frame.Tools) != 12 || frame.State != domain.RunCancelRequested || frame.Text == "" {
		t.Fatalf("invalid snapshot %d", len(raw))
	}
	rows, _ := bus.ToolReceipts(scope, "turn", "member", "")
	if len(rows) != 12 || !rows[0].Uncertain || rows[0].State != domain.LiveToolRunning {
		t.Fatalf("unexpected inferred completion: %+v", rows)
	}
	bus.FinishLiveActivity("turn", domain.RunUnknown, "")
	closed := singleActivity(t, bus, scope, nil)
	if len(closed.Tools) != len(rows) || !closed.Tools[0].Uncertain || closed.Tools[0].State != domain.LiveToolRunning {
		t.Fatalf("lost uncertain operations on reconnect: %+v", closed)
	}
}
