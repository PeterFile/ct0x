package routeproposal_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
)

type frozenCase struct {
	ID       string               `json:"id"`
	Language string               `json:"language"`
	Family   string               `json:"family"`
	Message  string               `json:"message"`
	ReplyTo  *routeproposal.Quote `json:"reply_to"`
	Expected struct {
		Goal   string               `json:"goal"`
		Action routeproposal.Intent `json:"action"`
	} `json:"expected"`
}

func TestFrozenRoutingFixtures(t *testing.T) {
	for name, want := range map[string]string{
		"testdata/cases.jsonl":          "b0e5eda0081947306e939c54a0238d6b5858c8e1d8b66bea301bdd2142305b30",
		"testdata/task-candidates.json": "cef53a236181726743f7f83d971e5ba16466ac0f84e9011df66856e0ae074e47",
	} {
		got := fmt.Sprintf("%x", sha256.Sum256(readFile(t, name)))
		if got != want {
			t.Errorf("frozen fixture %s has digest %s, want %s", name, got, want)
		}
	}
}

func TestFrozenRoutingRequests(t *testing.T) {
	cases := make(map[string]string)
	for _, row := range readCases(t, "testdata/cases.jsonl") {
		if row.ID == "" || row.Message == "" || cases[row.ID] != "" {
			t.Fatalf("invalid or duplicate message fixture %q", row.ID)
		}
		cases[row.ID] = row.Message
		switch row.Expected.Action {
		case routeproposal.Discuss, routeproposal.NewWork, routeproposal.ContinueTask, routeproposal.Clarify:
		default:
			t.Fatalf("样本 %s 的分流动作无效", row.ID)
		}
		request, err := routeproposal.Build(routeproposal.Input{Message: row.Message, Quote: row.ReplyTo, Project: routeproposal.Project{Name: "回放"}})
		var prompt struct {
			Quote *routeproposal.Quote `json:"quoted_in_reply"`
		}
		if err != nil || json.Unmarshal([]byte(request.Prompt()), &prompt) != nil {
			t.Fatalf("请求 %s 未生成有效输入 %v", row.ID, err)
		}
		if row.ReplyTo != nil && (prompt.Quote == nil || prompt.Quote.Message != row.ReplyTo.Message) {
			t.Fatalf("样本 %s 未带入引用原话", row.ID)
		}
	}
	if len(cases) != 30 {
		t.Fatalf("loaded %d frozen cases, want 30", len(cases))
	}
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func readCases(t *testing.T, name string) []frozenCase {
	t.Helper()
	var rows []frozenCase
	lines := bufio.NewScanner(bytes.NewReader(readFile(t, name)))
	for lines.Scan() {
		var row frozenCase
		decoder := json.NewDecoder(bytes.NewReader(lines.Bytes()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestDispatchExamplesBindVisibleTasks(t *testing.T) {
	seen := make(map[routeproposal.Intent]bool)
	lines := bufio.NewScanner(bytes.NewReader(readFile(t, "testdata/dispatch-rubric.jsonl")))
	for lines.Scan() {
		var row struct {
			Case    string
			Message string
			Action  routeproposal.Intent
			TaskRef *string `json:"task_ref"`
		}
		if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		in := routeproposal.Input{Message: row.Message, Project: routeproposal.Project{Name: "回放"}, Tasks: []routeproposal.TaskCandidate{{ID: "export", Title: "修复 CSV 列顺序"}}}
		var question *string
		if row.Action == routeproposal.Clarify {
			question = &row.Message
		}
		data, err := json.Marshal(map[string]any{
			"action": row.Action, "task_ref": row.TaskRef, "reason": row.Message, "goal_summary": "核对导出",
			"speaker_ref": nil, "clarification": question, "objective_ref": nil, "supplemental_requirement": nil,
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := build(t, in).Decode(bytes.NewReader(data))
		if err != nil || result.Intent != row.Action || (row.TaskRef == nil && result.TaskID != "") || (row.TaskRef != nil && result.TaskID != "export") {
			t.Fatalf("%s 未按可见任务解析 %v %v", row.Case, result, err)
		}
		if row.TaskRef != nil {
			in.Tasks = nil
			reject(t, build(t, in), bytes.NewReader(data))
		}
		seen[row.Action] = true
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	for _, intent := range []routeproposal.Intent{routeproposal.Discuss, routeproposal.NewWork, routeproposal.ContinueTask, routeproposal.Clarify} {
		if !seen[intent] {
			t.Errorf("分派样本缺少 %s", intent)
		}
	}
}
