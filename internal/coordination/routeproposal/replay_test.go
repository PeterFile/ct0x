package routeproposal_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type frozenCase struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

type workspaceRubric struct {
	ID    string                       `json:"id"`
	Need  routeproposal.WorkspaceNeed  `json:"workspace_need"`
	Kind  routeproposal.TargetKind     `json:"target_kind"`
	Limit routeproposal.DirectoryLimit `json:"directory_limit"`
}

type measuredOutput struct {
	CaseID string          `json:"case"`
	Output json.RawMessage `json:"output"`
}

func TestFrozenRoutingFixtures(t *testing.T) {
	for name, want := range map[string]string{
		"testdata/cases.jsonl":          "2a4a8467fe4de101f9c23a8e7ddee6d6daeb2b3bbed44779288d670d2cc70110",
		"testdata/task-candidates.json": "cef53a236181726743f7f83d971e5ba16466ac0f84e9011df66856e0ae074e47",
	} {
		got := fmt.Sprintf("%x", sha256.Sum256(readFile(t, name)))
		if got != want {
			t.Errorf("frozen fixture %s has digest %s, want %s", name, got, want)
		}
	}
}

func TestReplayHistoricalWorkspaceFields(t *testing.T) {
	cases := make(map[string]string)
	for _, row := range readRows[frozenCase](t, "testdata/cases.jsonl") {
		if row.ID == "" || row.Message == "" || cases[row.ID] != "" {
			t.Fatalf("invalid or duplicate message fixture %q", row.ID)
		}
		cases[row.ID] = row.Message
	}
	if len(cases) != 30 {
		t.Fatalf("loaded %d frozen cases, want 30", len(cases))
	}

	want := make(map[string]workspaceRubric)
	for _, row := range readRows[workspaceRubric](t, "testdata/workspace-target-rubric.jsonl") {
		if cases[row.ID] == "" || want[row.ID].ID != "" {
			t.Fatalf("workspace rubric has unknown or duplicate case %q", row.ID)
		}
		want[row.ID] = row
	}
	if len(want) != 8 {
		t.Fatalf("loaded %d workspace cases, want 8", len(want))
	}

	var labels map[string]struct{ Title, Goal string }
	if err := json.Unmarshal(readFile(t, "testdata/task-candidates.json"), &labels); err != nil {
		t.Fatal(err)
	}
	in := input()
	in.Quote = nil
	in.Tasks = nil
	for _, key := range []string{"exports", "alerts", "billing", "release"} {
		topic := labels[key]
		in.Tasks = append(in.Tasks, routeproposal.TaskCandidate{
			ID: domain.ID("task-" + key), Title: topic.Title, Goal: topic.Goal,
		})
	}
	in.Speakers = []routeproposal.SpeakerCandidate{
		{ID: "m1", Kind: routeproposal.MemberSpeaker, Name: "Alex", Role: "Release coordinator, changelogs and discussion"},
		{ID: "m2", Kind: routeproposal.MemberSpeaker, Name: "林晓", Role: "导出与回归测试"},
		{ID: "m3", Kind: routeproposal.MemberSpeaker, Name: "Sam", Role: "Alert investigation and monitoring"},
		{ID: "m4", Kind: routeproposal.MemberSpeaker, Name: "陈思", Role: "发票与对账"},
	}
	in.Roots = []routeproposal.RootCandidate{
		{ID: "root1", Label: "本项目告警采样资料 / alert samples"},
		{ID: "root2", Label: "本项目导出回归夹具 / export regression fixtures"},
	}
	in.Project = routeproposal.Project{Name: "工作台应用 / Workspace App", DefaultRootLabel: "本项目源码仓库 / application repository"}

	replayed := make(map[string]bool)
	for _, row := range readRows[measuredOutput](t, "testdata/workspace-outputs.jsonl") {
		id, ok := strings.CutPrefix(row.CaseID, "workspace-")
		gold := want[id]
		if !ok || gold.ID == "" || replayed[id] {
			t.Fatalf("unmatched or duplicate measured output %q", row.CaseID)
		}
		replayed[id] = true
		t.Run(id, func(t *testing.T) {
			in.Message = cases[id]
			var previous map[string]json.RawMessage
			if err := json.Unmarshal(row.Output, &previous); err != nil {
				t.Fatal(err)
			}
			var speakers []string
			if err := json.Unmarshal(previous["speaker_refs"], &speakers); err != nil {
				t.Fatal(err)
			}
			var speaker any
			if len(speakers) != 0 {
				speaker = speakers[0]
			}
			wire := map[string]any{"action": "new_work", "task_ref": nil, "speaker_ref": speaker, "reason": "历史样本的目录字段",
				"objective_ref": nil, "supplemental_requirement": nil}
			for _, field := range []string{"goal_summary", "workspace_need", "clarification", "workspace_target", "directory_limit"} {
				wire[field] = previous[field]
			}
			if string(previous["intent"]) == `"clarify"` {
				wire["action"] = "clarify"
			}
			replay, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}
			p, err := build(t, in).Decode(bytes.NewReader(replay))
			if err != nil {
				t.Fatalf("normalized workspace fixture rejected: %v", err)
			}
			if p.Workspace != (routeproposal.Workspace{
				Need: gold.Need, Target: gold.Kind, Limit: gold.Limit,
			}) {
				t.Errorf("got workspace proposal %+v, want %+v", p.Workspace, gold)
			}
		})
	}
	if len(replayed) != len(want) {
		t.Fatalf("replayed %d measured outputs, want %d", len(replayed), len(want))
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

func readRows[T any](t *testing.T, name string) []T {
	t.Helper()
	var rows []T
	lines := bufio.NewScanner(bytes.NewReader(readFile(t, name)))
	for lines.Scan() {
		var row T
		if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}
