package provider

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func rawCodexCommand(call string) codexFrame {
	return codexFrame{Method: "rawResponseItem/completed", Params: json.RawMessage(fmt.Sprintf(`{"threadId":"thread","turnId":"turn","item":{"type":"function_call","id":"fc_%s","call_id":"%s","name":"exec_command","arguments":"{\"cmd\":\"cat private.txt\"}"}}`, call, call))}
}

func rawCodexResult(call, code string) codexFrame {
	result := fmt.Sprintf("Chunk ID: a3f8b0\nWall time: 0.0000 seconds\nProcess exited with code %s\nOriginal token count: 14\nOutput:\nprivate content\nProcess exited with code 12\n", code)
	return codexFrame{Method: "rawResponseItem/completed", Params: json.RawMessage(fmt.Sprintf(`{"threadId":"thread","turnId":"turn","item":{"type":"function_call_output","id":"output_%s","call_id":"%s","output":%q}}`, call, call, result))}
}

func finishCodexCommands(items string) codexFrame {
	return codexFrame{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"turn","status":"interrupted","items":[` + items + `]}}`)}
}

func codexCommandEvents(t *testing.T, frames ...codexFrame) []domain.ProviderActivity {
	t.Helper()
	var events []domain.ProviderActivity
	turn := codexTurnEvents{thread: "thread", turn: "turn", items: make(map[string]string)}
	turn.activity.event = func(e domain.ProviderEvent) error {
		if e.Activity != nil && e.Activity.Tool != nil {
			events = append(events, *e.Activity)
		}
		return nil
	}
	for _, frame := range frames {
		if !json.Valid(frame.Params) {
			t.Fatal("测试帧无效")
		}
		if err := turn.consume(frame); err != nil {
			t.Fatal(err)
		}
	}
	if len(turn.commands) != 0 || len(turn.approvalIDs) != 0 || turn.permissionFailure != "" {
		t.Fatal("工具记录改变了权限状态")
	}
	return events
}

func TestCodexRawCommandFailureReceipt(t *testing.T) {
	first, second := rawCodexCommand("first"), rawCodexCommand("second")
	result := rawCodexResult("first", "71")
	if got := codexCommandEvents(t, first, result); len(got) != 0 {
		t.Fatal("原始事件抢先覆盖了结构化结果")
	}
	events := codexCommandEvents(t, first, first, rawCodexResult("second", "1"), second, result, result, finishCodexCommands(""), rawCodexResult("first", "22"))
	if len(events) != 2 {
		t.Fatalf("期望两项工具回执，实际 %d", len(events))
	}
	for i, want := range []string{"退出码 71", "退出码 1"} {
		a := events[i]
		if a.Phase != "" || a.Tool.Kind != domain.LiveCommand || a.Tool.State != domain.LiveToolFailed || a.Tool.Name != "commandExecution" || a.Tool.Error != want ||
			a.Tool.Summary != "" || a.Tool.Detail != "" || a.Tool.Operation != "" {
			t.Errorf("未按请求顺序仅保留本轮未重复的命令失败，序号 %d", i)
		}
	}
}

func TestCodexRawCommandKeepsStructuredReceipt(t *testing.T) {
	call, out := rawCodexCommand("a"), rawCodexResult("a", "71")
	const item = `{"type":"commandExecution","id":"a","status":"completed","command":"git diff","exitCode":0}`
	structured := codexFrame{Method: "item/completed", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","item":` + item + `}`)}
	for _, frames := range [][]codexFrame{
		{call, out, structured, finishCodexCommands("")},
		{structured, call, out, finishCodexCommands("")},
		{call, out, finishCodexCommands(item)},
	} {
		events := codexCommandEvents(t, frames...)
		if len(events) != 1 || events[0].Tool.State != domain.LiveToolSucceeded || events[0].Tool.Detail != "git diff" {
			t.Fatalf("结构化工具记录被覆盖或重复，条数 %d", len(events))
		}
	}
}

func TestCodexRawCommandCannotInventTerminalState(t *testing.T) {
	change := func(frame codexFrame, from, to string) codexFrame {
		frame.Params = json.RawMessage(strings.Replace(string(frame.Params), from, to, 1))
		return frame
	}
	call, output := rawCodexCommand("call"), rawCodexResult("call", "71")
	for name, frames := range map[string][]codexFrame{
		"no-output":            {call},
		"no-call":              {output},
		"other-thread":         {call, change(output, "thread\"", "else\"")},
		"other-turn":           {change(output, "\"turn\"", "\"else\""), call},
		"other-call":           {call, rawCodexResult("foreign", "71")},
		"other-tool":           {change(call, "exec_command", "other"), output},
		"duplicate-field":      {call, change(output, "\"turnId\":", "\"turnId\":\"old\",\"turnId\":")},
		"duplicate-id":         {call, change(output, "\"call_id\":", "\"call_id\":\"other\",\"call_id\":")},
		"conflict":             {call, output, rawCodexResult("call", "1")},
		"old-output":           {call, finishCodexCommands(""), output},
		"only-body":            {call, change(output, "Chunk ID:", "Output: Chunk ID:")},
		"spoofed":              {call, change(output, "Wall time:", "untrusted:")},
		"no-success-inference": {call, rawCodexResult("call", "0")},
		"invalid-status":       {call, rawCodexResult("call", "71000")},
		"malformed":            {call, change(output, "\"output\":", "\"output\":null,\"other\":")},
	} {
		t.Run(name, func(t *testing.T) {
			if name != "old-output" {
				frames = append(frames, finishCodexCommands(""))
			}
			got := codexCommandEvents(t, frames...)
			for _, a := range got {
				if a.Tool.State != domain.LiveToolPending || a.Tool.Name != "commandExecution" || a.Tool.Error != "" || a.Tool.Detail != "" {
					t.Fatal("把未确认的命令解释为已完成")
				}
			}
			if name == "no-call" || name == "other-tool" {
				if len(got) != 0 {
					t.Fatal("未请求的操作产生了回执")
				}
			} else if len(got) != 1 {
				t.Fatalf("期望保留一条未确认的请求，实际 %d", len(got))
			}
		})
	}
}

func TestCodexRawCommandPreservesStartedAndBounds(t *testing.T) {
	call, result := rawCodexCommand("a"), rawCodexResult("a", "71")
	started := codexFrame{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"commandExecution","id":"a","status":"inProgress","command":"git status"}}`)}
	for _, tc := range []struct {
		frames []codexFrame
		want   int
	}{
		{[]codexFrame{call, started}, 1},
		{[]codexFrame{call, started, result}, 2},
	} {
		var seen []domain.ProviderToolActivity
		turn := codexTurnEvents{thread: "thread", turn: "turn"}
		turn.activity.event = func(e domain.ProviderEvent) error {
			if e.Activity.Tool != nil {
				seen = append(seen, *e.Activity.Tool)
			}
			return nil
		}
		for _, frame := range append(tc.frames, finishCodexCommands("")) {
			if err := turn.consume(frame); err != nil {
				t.Fatal(err)
			}
		}
		if len(seen) != tc.want || seen[0].State != domain.LiveToolRunning || tc.want == 2 && (seen[1].State != domain.LiveToolFailed || seen[0].Key != seen[1].Key || seen[1].Error != "退出码 71") {
			t.Fatal("已有执行活动的命令未在原调用下核对")
		}
	}
	oversized := result
	oversized.Params = append(oversized.Params, strings.Repeat(" ", 64<<10)...)
	if got := codexCommandEvents(t, call, oversized, finishCodexCommands("")); len(got) != 1 || got[0].Tool.State != domain.LiveToolPending {
		t.Fatal("超大输出被用作执行凭据")
	}
	frames := []codexFrame{call, result}
	for i := range 300 {
		frames = append(frames, rawCodexCommand(fmt.Sprintf("c%d", i)))
	}
	events := codexCommandEvents(t, append(frames, finishCodexCommands(""))...)
	if len(events) != 256 || events[0].Tool.Error != "退出码 71" {
		t.Fatal("超量调用挤掉已确认结果或突破限制")
	}
}
