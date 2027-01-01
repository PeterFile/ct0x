package provider

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiLargeRunEndWaitsForSettlement(t *testing.T) {
	dir := t.TempDir()
	fixture := filepath.Join(dir, "pi")
	frames := filepath.Join(dir, "frames")
	session := filepath.Join(dir, "native.jsonl")
	if err := os.WriteFile(fixture, []byte("#!/bin/sh\nread -r request || exit 1\nexec cat frames\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(session, []byte(`{"type":"session","id":"native-1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(frames)
	if err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		t.Helper()
		if _, err := io.WriteString(f, s); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"type":"response","command":"prompt","id":"prompt","success":true,"data":{"disposition":"started"}}
{"type":"agent_start"}
{"type":"message_end","message":{"role":"assistant","provider":"test","model":"m","stopReason":"stop","content":[{"type":"text","text":"summary"}]}}
{"type":"agent_end","messages":[`)
	block := `{"role":"toolResult","content":[{"type":"image","data":"` + strings.Repeat("A", 1<<20) + `"}]}`
	for i := 0; i < 18; i++ {
		if i > 0 {
			write(",")
		}
		write(block)
	}
	write(`],"willRetry":false}
{"type":"agent_settled","aborted":false}
`)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	driver := newPiDriver(nil, dir)
	req := domain.RunRequest{CWD: dir, SessionID: "large-turn", Prompt: "status"}
	run, err := driver.acquire(t.Context(), domain.ProviderSelection{Path: fixture}, nil, req, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	var receipt domain.ExecutionReceipt
	defer run.finish(&receipt, &err)
	if err := driver.startPi(run, req, piAccountBinding{}, &receipt); err != nil {
		t.Fatal(err)
	}
	state := piState{SessionFile: session, SessionID: "native-1"}
	state.Model.Provider, state.Model.ID = "test", "m"
	err = runPi(run.wire, req, state, &receipt, nil, false, nil)
	if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "summary" || receipt.AcceptedAt == nil {
		t.Fatalf("large turn settlement state=%s text=%q err=%v", receipt.State, receipt.Text, err)
	}
}

func TestPiAggregateFraming(t *testing.T) {
	msg := `{"content":"` + strings.Repeat("x", 90) + `","type":"agent_settled"}`
	items := strings.Repeat(msg+",", 8) + msg
	settled := `{"type":"agent_settled","aborted":false}`
	for _, tc := range []struct{ name, input, want string }{
		{"retry", `{"messages":[` + items + `],"willRetry":true,"type":"agent_end"}`, `{"type":"agent_end"}`},
		{"turn", `{"message":` + msg + `,"type":"turn_end","toolResults":[` + items + `]}`, `{"type":"turn_end"}`},
		{"truncated", `{"type":"agent_end","messages":[` + items, ""},
		{"trailing", `{"type":"agent_end","messages":[` + items + `]}` + settled, ""},
		{"malformed", `{"type":"agent_end","messages":[` + items + `,null]}`, ""},
		{"duplicate", `{"type":"agent_end","messages":[` + items + `],"type":"agent_settled"}`, ""},
		{"wrong event", `{"type":"message_end","messages":[` + items + `]}`, ""},
		{"mixed", `{"type":"agent_end","messages":[` + items + `],"toolResults":[]}`, ""},
		{"too large", `{"type":"agent_end","messages":[` + items + `,{"text":"` + strings.Repeat("x", 256) + `"}]}`, ""},
		{"too much padding", `{"type":"agent_end","messages":[` + items + `]}` + strings.Repeat(" ", 256) + settled, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bufio.NewReaderSize(strings.NewReader(tc.input+"\r\n"+settled+"\n"), 128)
			got, err := piAggregate(&piLineTail{reader: reader}, 256)
			if tc.want == "" {
				if !errors.Is(err, protocolError) {
					t.Fatalf("invalid aggregate accepted: %q %v", got, err)
				}
				return
			}
			if err != nil || string(got) != tc.want {
				t.Fatalf("aggregate: %q %v", got, err)
			}
			if next, err := reader.ReadString('\n'); err != nil || next != settled+"\n" {
				t.Fatalf("next event: %q %v", next, err)
			}
		})
	}
}

func TestPiAggregateDoesNotSettleRun(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	w := &wire{ctx: t.Context(), input: writer, incoming: make(chan json.RawMessage, 3)}
	w.incoming <- json.RawMessage(`{"type":"response","id":"prompt","command":"prompt","success":true,"data":{"disposition":"started"}}`)
	w.incoming <- json.RawMessage(`{"type":"message_end","message":{"role":"assistant","provider":"test","model":"m","stopReason":"stop","content":[{"type":"text","text":"ready"}]}}`)
	w.incoming <- json.RawMessage(`{"type":"agent_end"}`)
	close(w.incoming)
	state := piState{SessionID: "native-1"}
	state.Model.Provider, state.Model.ID = "test", "m"
	var receipt domain.ExecutionReceipt
	err = runPi(w, domain.RunRequest{Prompt: "check"}, state, &receipt, nil, false, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) || receipt.State != domain.RunUnknown || receipt.Text != "ready" {
		t.Fatalf("missing settlement state=%s text=%q err=%v", receipt.State, receipt.Text, err)
	}
}

func TestPiSteeringPreservesScanFailure(t *testing.T) {
	w := &wire{ctx: t.Context(), incoming: make(chan json.RawMessage), scanErr: protocolError}
	close(w.incoming)
	steering := &piSteering{turnSteering: &turnSteering{}}
	steering.target.Store(&domain.SteerTarget{NativeTurnID: "active"})
	if _, err := steering.next(w, nil); !errors.Is(err, protocolError) || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("scan failure reported as disconnect: %v", err)
	}
}
