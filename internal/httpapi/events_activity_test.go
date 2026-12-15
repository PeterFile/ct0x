package httpapi

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

type liveSSEFrame struct {
	kind  string
	id    string
	hasID bool
	data  string
}

func readLiveSSEFrame(t *testing.T, scanner *bufio.Scanner) liveSSEFrame {
	t.Helper()
	var frame liveSSEFrame
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" && frame.kind != "" {
			return frame
		}
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch key {
		case "event":
			frame.kind = value
		case "id":
			frame.id, frame.hasID = value, true
		case "data":
			frame.data = value
		}
	}
	t.Fatalf("live SSE stream ended before the next frame: %v", scanner.Err())
	return frame
}

func readLiveActivity(t *testing.T, frame liveSSEFrame) domain.LiveActivityFrame {
	t.Helper()
	if frame.kind != "activity" || frame.hasID || len(frame.data) > 4096 {
		t.Fatalf("invalid activity frame: event=%q id=%q bytes=%d", frame.kind, frame.id, len(frame.data))
	}
	var activity domain.LiveActivityFrame
	if err := json.Unmarshal([]byte(frame.data), &activity); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	return activity
}

func TestLiveActivitySSESharesFactsAndResumesSelectedChannel(t *testing.T) {
	selected := domain.Scope{ProjectID: "p", ChannelID: "c"}
	otherProject := domain.Scope{ProjectID: "foreign", ChannelID: "c"}
	otherChannel := domain.Scope{ProjectID: "p", ChannelID: "foreign"}
	bus := coordination.NewEvents()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := serverFor(t, apiStub{bus: bus}, listener.Addr().String())
	go server.Serve(listener)
	t.Cleanup(func() { _ = server.Close() })
	client := &http.Client{Timeout: 4 * time.Second}
	open := func(after string) (*http.Response, *bufio.Scanner) {
		t.Helper()
		url := "http://" + server.Addr + eventsPath + "?activity_project_id=p&activity_channel_id=c&activity_subarea_id=work"
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if after != "" {
			req.Header.Set("Last-Event-ID", after)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = res.Body.Close() })
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("response: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
		}
		return res, bufio.NewScanner(res.Body)
	}

	bus.PublishLiveActivity(otherProject, "foreign-run", "another-member", domain.ProviderActivity{State: domain.RunRunning, Text: "项目外草稿"})
	bus.PublishLiveActivity(otherChannel, "foreign-channel-run", "another-member", domain.ProviderActivity{State: domain.RunRunning, Text: "频道外草稿"})
	bus.PublishLiveActivity(selected, "main", "member", domain.ProviderActivity{State: domain.RunRunning, Text: "主频道"})
	const toolKey = "provider-private-tool-key"
	bus.PublishLiveActivity(selected, "run", "member", domain.ProviderActivity{
		SubareaID: "work", State: domain.RunRunning, Phase: domain.LiveWorking, Text: "执行中",
		Tool: &domain.ProviderToolActivity{Key: toolKey, Kind: domain.LiveCommand, State: domain.LiveToolRunning},
	})
	res, scanner := open("")
	frame := readLiveSSEFrame(t, scanner)
	view := readLiveActivity(t, frame)
	if view.SubareaID != "work" || view.TurnID != "run" || view.Scope != selected || view.MemberID != "member" || view.State != domain.RunRunning ||
		view.Phase != domain.LiveWorking || view.Text != "执行中" || !view.Replace || view.Sequence == 0 ||
		len(view.Tools) != 1 || view.Tools[0].Kind != domain.LiveCommand || view.Tools[0].State != domain.LiveToolRunning ||
		strings.Contains(frame.data, toolKey) {
		t.Fatalf("initial selected activity = %+v", view)
	}

	bus.Publish(domain.Event{Type: domain.EventMessage, Scope: otherProject, EntityID: "global-fact"})
	fact := readLiveSSEFrame(t, scanner)
	if fact.kind != string(domain.EventMessage) || fact.id == "" || !strings.Contains(fact.data, `"entity_id":"global-fact"`) {
		t.Fatalf("global fact: %+v", fact)
	}

	bus.PublishLiveActivity(selected, "run", "member", domain.ProviderActivity{
		Text: "，输出结果", Phase: domain.LiveResponding,
		Tool: &domain.ProviderToolActivity{Key: toolKey, Kind: domain.LiveCommand, State: domain.LiveToolSucceeded},
	})
	delta := readLiveActivity(t, readLiveSSEFrame(t, scanner))
	if delta.TurnID != "run" || delta.Scope != selected || delta.State != domain.RunRunning || delta.Phase != domain.LiveResponding ||
		delta.Text != "，输出结果" || delta.Replace || delta.BaseSequence != view.Sequence || delta.Sequence <= view.Sequence ||
		len(delta.Tools) != 1 || delta.Tools[0].Index != view.Tools[0].Index || delta.Tools[0].State != domain.LiveToolSucceeded {
		t.Fatalf("live delta = %+v", delta)
	}

	oversized := strings.Repeat("汉\\\x01", 3000) + "终点🚀"
	bus.PublishLiveActivity(selected, "run", "member", domain.ProviderActivity{Text: oversized})
	tail := readLiveActivity(t, readLiveSSEFrame(t, scanner))
	if tail.TurnID != "run" || !tail.Replace || !tail.Cropped || tail.BaseSequence != 0 || tail.Sequence <= delta.Sequence ||
		!strings.HasSuffix(oversized, tail.Text) || !strings.HasSuffix(tail.Text, "终点🚀") {
		t.Fatalf("bounded replacement: turn=%s replace=%t cropped=%t sequence=%d tail-bytes=%d",
			tail.TurnID, tail.Replace, tail.Cropped, tail.Sequence, len(tail.Text))
	}

	bus.FinishLiveActivity("run", domain.RunSucceeded, "")
	closed := readLiveActivity(t, readLiveSSEFrame(t, scanner))
	if closed.TurnID != "run" || !closed.Closed || closed.State != domain.RunSucceeded || closed.Sequence <= tail.Sequence {
		t.Fatalf("completed run did not clear: %+v", closed)
	}
	_ = res.Body.Close()

	bus.PublishLiveActivity(selected, "failed-run", "member", domain.ProviderActivity{SubareaID: "work", State: domain.RunRunning})
	bus.FinishLiveActivity("failed-run", domain.RunFailed, "本频道执行失败")
	bus.PublishLiveActivity(otherChannel, "foreign-channel-run", "another-member", domain.ProviderActivity{State: domain.RunRunning})
	bus.FinishLiveActivity("foreign-channel-run", domain.RunFailed, "其它频道执行失败")
	bus.Publish(domain.Event{Type: domain.EventMessage, Scope: otherProject, EntityID: "missed-fact"})
	_, scanner = open(fact.id)
	gotFailure, gotReplay := false, false
	for range 2 {
		frame = readLiveSSEFrame(t, scanner)
		switch frame.kind {
		case "activity":
			activity := readLiveActivity(t, frame)
			if gotFailure || activity.TurnID != "failed-run" || activity.Scope != selected || !activity.Closed || activity.State != domain.RunFailed || activity.Reason != "本频道执行失败" {
				t.Fatalf("reconnected activity: %+v", activity)
			}
			gotFailure = true
		case string(domain.EventMessage):
			if gotReplay || frame.id == "" || frame.id == fact.id || !strings.Contains(frame.data, `"entity_id":"missed-fact"`) {
				t.Fatalf("replayed fact: %+v", frame)
			}
			gotReplay = true
		default:
			t.Fatalf("unexpected reconnect frame: %+v", frame)
		}
	}
	if !gotFailure || !gotReplay {
		t.Fatal("reconnected stream did not deliver both the selected terminal activity and the missed fact")
	}
	bus.PublishLiveActivity(selected, "new-run", "member", domain.ProviderActivity{SubareaID: "work", State: domain.RunRunning})
	next := readLiveActivity(t, readLiveSSEFrame(t, scanner))
	if next.TurnID != "new-run" || next.Scope != selected || next.Closed {
		t.Fatalf("unexpected activity after reconnect: %+v", next)
	}
	_ = res.Body.Close()
	bus.PublishLiveActivity(selected, "failed-tool", "member", domain.ProviderActivity{SubareaID: "work", Tool: &domain.ProviderToolActivity{
		Key: "internal-call-key", Kind: domain.LiveConnector, Operation: domain.ToolSendMessage, State: domain.LiveToolFailed,
	}})
	bus.FinishLiveActivity("failed-tool", domain.RunSucceeded, "")
	_, scanner = open("")
	seen := 0
	for range 3 {
		frame := readLiveSSEFrame(t, scanner)
		if frame.kind != "activity" {
			continue
		}
		update := readLiveActivity(t, frame)
		if update.TurnID != "failed-tool" {
			continue
		}
		if !update.Closed || update.State != domain.RunSucceeded || len(update.Tools) != 1 || update.Tools[0].Operation != domain.ToolSendMessage ||
			update.Tools[0].State != domain.LiveToolFailed || strings.Contains(frame.data, "internal-call-key") {
			t.Fatalf("wrong tool failure after reconnect: %+v", update)
		}
		seen++
	}
	if seen != 1 {
		t.Fatalf("received %d completed-turn tool failures, want one", seen)
	}
}

func TestLiveActivitySSERejectsInvalidScope(t *testing.T) {
	server := serverFor(t, apiStub{bus: coordination.NewEvents()}, DefaultAddress)
	for _, query := range []string{
		"activity_subarea_id=missing",
		"activity_project_id=p",
		"activity_channel_id=c",
		"activity_project_id=&activity_channel_id=c",
		"activity_project_id=p&activity_channel_id=",
		"activity_project_id=p&activity_project_id=q&activity_channel_id=c",
		"project_id=q&activity_project_id=p&activity_channel_id=c",
		"project_id=p&channel_id=other&activity_project_id=p&activity_channel_id=c",
	} {
		res := callHTTP(t, server, http.MethodGet, eventsPath+"?"+query, "", nil)
		if res.Code != http.StatusBadRequest {
			t.Errorf("%s: got status %d, want %d", query, res.Code, http.StatusBadRequest)
		}
	}
}
