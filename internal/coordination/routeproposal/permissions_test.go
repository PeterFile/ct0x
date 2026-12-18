package routeproposal_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
)

func TestRouteNeedsNoPermissionProposal(t *testing.T) {
	req := build(t, input())
	for _, field := range []string{"workspace_need", "workspace_target", "directory_limit", "visible_root_candidates", "default_root_label"} {
		if strings.Contains(req.Prompt(), field) || strings.Contains(string(req.Schema()), field) || strings.Contains(routeproposal.Instructions(), field) {
			t.Errorf("路由仍要求旧字段 %s", field)
		}
	}
	const response = `{"action":"new_work","task_ref":null,"reason":"请负责人持续处理","goal_summary":"核对导出","objective_ref":null,"supplemental_requirement":null,"speaker_ref":"S1","clarification":null}`
	got, err := req.Decode(strings.NewReader(response))
	if err != nil || got.Intent != routeproposal.NewWork || len(got.Speakers) != 1 {
		t.Fatalf("无法直接分派 %+v %v", got, err)
	}
	reject(t, req, strings.NewReader(`{"workspace_need":"write",`+response[1:]))
}

func TestInstructionsGuideConciseGoalSummary(t *testing.T) {
	text := routeproposal.Instructions()
	for _, want := range []string{"goal_summary", "concise", "short task title", "verbatim"} {
		if !strings.Contains(text, want) {
			t.Errorf("分流指令缺少 %q: %s", want, text)
		}
	}
}
